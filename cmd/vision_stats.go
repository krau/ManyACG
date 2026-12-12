package cmd

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

type visionLabelStatsOptions struct {
	inputPath  string
	outputPath string
	thresholds []float64
}

type visionLabelStatsKey struct {
	Model string
	Label string
}

type visionLabelStatsThreshold struct {
	Boxes  int
	Images map[uint32]struct{}
	Sum    float64
	Min    float64
	Max    float64
}

type visionLabelStatsAggregate struct {
	Kind      string
	AllBoxes  int
	AllImages map[uint32]struct{}
	Threshold []visionLabelStatsThreshold
}

var visionLabelStatsCmdOptions visionLabelStatsOptions

var visionLabelStatsCmd = &cobra.Command{
	Use:   "label-stats",
	Short: "Count raw model+label boxes and image coverage at confidence thresholds",
	RunE:  runVisionLabelStats,
}

func init() {
	visionCmd.AddCommand(visionLabelStatsCmd)
	flags := visionLabelStatsCmd.Flags()
	flags.StringVar(&visionLabelStatsCmdOptions.inputPath, "input", "", "raw predictions.jsonl")
	flags.StringVar(&visionLabelStatsCmdOptions.outputPath, "output", "", "output CSV path")
	flags.Float64SliceVar(&visionLabelStatsCmdOptions.thresholds, "thresholds", []float64{0.3, 0.4, 0.5, 0.6},
		"confidence thresholds")
}

func runVisionLabelStats(cmd *cobra.Command, _ []string) error {
	opts := visionLabelStatsCmdOptions
	if opts.inputPath == "" || opts.outputPath == "" {
		return fmt.Errorf("--input and --output are required")
	}
	sort.Float64s(opts.thresholds)
	if len(opts.thresholds) == 0 {
		return fmt.Errorf("at least one threshold is required")
	}
	for _, threshold := range opts.thresholds {
		if threshold <= 0 || threshold > 1 {
			return fmt.Errorf("thresholds must be in (0, 1], got %v", threshold)
		}
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	input, err := os.Open(opts.inputPath)
	if err != nil {
		return err
	}
	defer input.Close()
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	aggregates := make(map[visionLabelStatsKey]*visionLabelStatsAggregate)
	lineNumber := 0
	startedAt := time.Now()
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lineNumber++
		var record visionCurateInputRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return fmt.Errorf("input line %d: %w", lineNumber, err)
		}
		imageIndex := uint32(lineNumber - 1)
		for _, detection := range record.Detections {
			key := visionLabelStatsKey{Model: detection.Detector, Label: detection.Label}
			aggregate := aggregates[key]
			if aggregate == nil {
				aggregate = &visionLabelStatsAggregate{
					Kind:      detection.Kind,
					AllImages: make(map[uint32]struct{}),
					Threshold: make([]visionLabelStatsThreshold, len(opts.thresholds)),
				}
				for index := range aggregate.Threshold {
					aggregate.Threshold[index].Images = make(map[uint32]struct{})
					aggregate.Threshold[index].Min = 1
				}
				aggregates[key] = aggregate
			}
			aggregate.AllBoxes++
			aggregate.AllImages[imageIndex] = struct{}{}
			for index, threshold := range opts.thresholds {
				if detection.Confidence < threshold {
					continue
				}
				stat := &aggregate.Threshold[index]
				stat.Boxes++
				stat.Images[imageIndex] = struct{}{}
				stat.Sum += detection.Confidence
				if detection.Confidence < stat.Min {
					stat.Min = detection.Confidence
				}
				if detection.Confidence > stat.Max {
					stat.Max = detection.Confidence
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(opts.outputPath), 0o755); err != nil {
		return err
	}
	tempPath := opts.outputPath + ".tmp"
	output, err := os.Create(tempPath)
	if err != nil {
		return err
	}
	defer func() {
		output.Close()
		_ = os.Remove(tempPath)
	}()
	writer := csv.NewWriter(output)
	if err := writer.Write([]string{
		"model", "label", "kind", "threshold", "boxes", "images", "avg_confidence",
		"min_confidence", "max_confidence", "all_boxes_at_0.25", "all_images_at_0.25",
	}); err != nil {
		return err
	}
	keys := make([]visionLabelStatsKey, 0, len(aggregates))
	for key := range aggregates {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Model != keys[j].Model {
			return keys[i].Model < keys[j].Model
		}
		return keys[i].Label < keys[j].Label
	})
	for _, key := range keys {
		aggregate := aggregates[key]
		for index, threshold := range opts.thresholds {
			stat := aggregate.Threshold[index]
			average, minConfidence, maxConfidence := 0.0, 0.0, 0.0
			if stat.Boxes > 0 {
				average = stat.Sum / float64(stat.Boxes)
				minConfidence = stat.Min
				maxConfidence = stat.Max
			}
			if err := writer.Write([]string{
				key.Model,
				key.Label,
				aggregate.Kind,
				fmt.Sprintf("%.1f", threshold),
				strconv.Itoa(stat.Boxes),
				strconv.Itoa(len(stat.Images)),
				fmt.Sprintf("%.6f", average),
				fmt.Sprintf("%.6f", minConfidence),
				fmt.Sprintf("%.6f", maxConfidence),
				strconv.Itoa(aggregate.AllBoxes),
				strconv.Itoa(len(aggregate.AllImages)),
			}); err != nil {
				return err
			}
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}
	if err := output.Sync(); err != nil {
		return err
	}
	if err := output.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, opts.outputPath); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "wrote %s labels=%d records=%d elapsed=%s\n",
		opts.outputPath, len(keys), lineNumber, time.Since(startedAt).Round(time.Millisecond))
	return nil
}
