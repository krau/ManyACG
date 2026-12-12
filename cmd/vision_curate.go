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
	"strings"
	"syscall"
	"time"

	"github.com/krau/ManyACG/internal/infra/vision"
	"github.com/spf13/cobra"
)

const visionCurateSchemaVersion = "manyacg-vision-distill-labels-v1"

type visionCurateOptions struct {
	inputPath        string
	rulesPath        string
	outputDir        string
	thresholds       []float64
	progressInterval time.Duration
}

type visionCurateRules struct {
	SchemaVersion      string                    `json:"schema_version"`
	ReferenceThreshold float64                   `json:"reference_threshold"`
	MinimumBoxes       int                       `json:"minimum_boxes"`
	Classes            []visionCurateClassRule   `json:"classes"`
	Exclude            []visionCurateExcludeRule `json:"exclude"`
}

type visionCurateClassRule struct {
	ID      int      `json:"id"`
	Name    string   `json:"name"`
	Sources []string `json:"sources"`
}

type visionCurateExcludeRule struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
	Detail string `json:"detail"`
}

type visionCurateClass struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
}

type visionCurateInputRecord struct {
	RecordKey  string `json:"record_key"`
	File       string `json:"file"`
	FileSHA256 string `json:"file_sha256"`
	Width      int    `json:"image_width"`
	Height     int    `json:"image_height"`
	Inference  struct {
		Models []visionExportModelMetadata `json:"models"`
	} `json:"inference"`
	Detections []visionCurateInputDetection `json:"detections"`
}

type visionCurateInputDetection struct {
	Detector   string      `json:"detector"`
	Model      string      `json:"model"`
	Label      string      `json:"label"`
	Kind       string      `json:"kind"`
	Confidence float64     `json:"confidence"`
	BBox       vision.Rect `json:"bbox"`
}

type visionCurateLabel struct {
	ClassID        int                   `json:"class_id"`
	Label          string                `json:"label"`
	SourceDetector string                `json:"source_detector"`
	SourceLabel    string                `json:"source_label"`
	SourceModel    string                `json:"source_model"`
	Confidence     float64               `json:"confidence"`
	BBox           vision.Rect           `json:"bbox"`
	BBoxPixels     visionExportPixelRect `json:"bbox_pixels"`
	AreaRatio      float64               `json:"area_ratio"`
}

type visionCurateCompactRecord struct {
	SchemaVersion string              `json:"schema_version"`
	Threshold     float64             `json:"threshold"`
	RecordKey     string              `json:"record_key"`
	File          string              `json:"file"`
	FileSHA256    string              `json:"file_sha256"`
	Width         int                 `json:"image_width"`
	Height        int                 `json:"image_height"`
	Labels        []visionCurateLabel `json:"labels"`
}

type visionCurateThresholdStat struct {
	Boxes   int
	Images  map[uint32]struct{}
	ConfSum float64
}

type visionCurateClassStats struct {
	Class visionCurateClass
	Stats []visionCurateThresholdStat
}

type visionCurateThresholdSummary struct {
	Threshold  float64 `json:"threshold"`
	Records    int     `json:"records"`
	Negative   int     `json:"negative_records"`
	Boxes      int     `json:"boxes"`
	Classes    int     `json:"classes_with_boxes"`
	OutputFile string  `json:"output_file"`
}

type visionCurateSummary struct {
	SchemaVersion      string                         `json:"schema_version"`
	RulesSchema        string                         `json:"rules_schema"`
	Input              string                         `json:"input"`
	InputRecords       int                            `json:"input_records"`
	ReferenceThreshold float64                        `json:"reference_threshold"`
	MinimumBoxes       int                            `json:"minimum_boxes"`
	Classes            []visionCurateClass            `json:"classes"`
	Excluded           []visionCurateExcludeRule      `json:"excluded"`
	Thresholds         []visionCurateThresholdSummary `json:"thresholds"`
}

var visionCurateCmdOptions visionCurateOptions

var visionCurateCmd = &cobra.Command{
	Use:   "curate",
	Short: "Prune and remap raw detections into a stable distillation taxonomy",
	RunE:  runVisionCurate,
}

func init() {
	visionCmd.AddCommand(visionCurateCmd)
	flags := visionCurateCmd.Flags()
	flags.StringVar(&visionCurateCmdOptions.inputPath, "input", "", "raw predictions.jsonl")
	flags.StringVar(&visionCurateCmdOptions.rulesPath, "rules", "", "curation rules JSON")
	flags.StringVar(&visionCurateCmdOptions.outputDir, "output-dir", "", "curated dataset output directory")
	flags.Float64SliceVar(&visionCurateCmdOptions.thresholds, "thresholds", []float64{0.3, 0.4, 0.5, 0.6},
		"confidence thresholds")
	flags.DurationVar(&visionCurateCmdOptions.progressInterval, "progress-interval", 10*time.Second,
		"progress report interval")
}

func runVisionCurate(cmd *cobra.Command, _ []string) error {
	opts := visionCurateCmdOptions
	if opts.inputPath == "" || opts.rulesPath == "" || opts.outputDir == "" {
		return fmt.Errorf("--input, --rules, and --output-dir are required")
	}
	if len(opts.thresholds) == 0 {
		return fmt.Errorf("at least one threshold is required")
	}
	sort.Float64s(opts.thresholds)
	for _, threshold := range opts.thresholds {
		if threshold <= 0 || threshold > 1 {
			return fmt.Errorf("thresholds must be in (0, 1], got %v", threshold)
		}
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rules, classes, ruleSources, err := loadVisionCurateRules(opts.rulesPath)
	if err != nil {
		return err
	}
	referenceIndex := findVisionCurateThreshold(opts.thresholds, rules.ReferenceThreshold)
	if referenceIndex < 0 {
		return fmt.Errorf("reference threshold %.2f is not in --thresholds", rules.ReferenceThreshold)
	}
	if err := os.MkdirAll(opts.outputDir, 0o755); err != nil {
		return err
	}

	input, err := os.Open(opts.inputPath)
	if err != nil {
		return err
	}
	defer input.Close()

	outputs := make([]*os.File, len(opts.thresholds))
	tempPaths := make([]string, len(opts.thresholds))
	finalPaths := make([]string, len(opts.thresholds))
	writers := make([]*bufio.Writer, len(opts.thresholds))
	for index, threshold := range opts.thresholds {
		finalPath := filepath.Join(opts.outputDir, fmt.Sprintf("labels-%.2f.jsonl", threshold))
		tempPath := finalPath + ".tmp"
		file, err := os.Create(tempPath)
		if err != nil {
			closeVisionCurateFiles(outputs)
			return err
		}
		outputs[index] = file
		tempPaths[index] = tempPath
		finalPaths[index] = finalPath
		writers[index] = bufio.NewWriterSize(file, 1<<20)
	}
	defer func() {
		closeVisionCurateFiles(outputs)
		for _, path := range tempPaths {
			_ = os.Remove(path)
		}
	}()

	stats := make([]visionCurateClassStats, len(classes))
	for index, class := range classes {
		stats[index] = visionCurateClassStats{
			Class: class,
			Stats: make([]visionCurateThresholdStat, len(opts.thresholds)),
		}
		for thresholdIndex := range stats[index].Stats {
			stats[index].Stats[thresholdIndex].Images = make(map[uint32]struct{})
		}
	}
	summaries := make([]visionCurateThresholdSummary, len(opts.thresholds))
	for index, threshold := range opts.thresholds {
		summaries[index] = visionCurateThresholdSummary{
			Threshold:  threshold,
			OutputFile: filepath.Base(finalPaths[index]),
		}
	}

	seenSources := make(map[string]struct{})
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	lineNumber := 0
	startedAt := time.Now()
	progressTicker := time.NewTicker(opts.progressInterval)
	defer progressTicker.Stop()
	progressDone := make(chan struct{})
	defer close(progressDone)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-progressDone:
				return
			case <-progressTicker.C:
				fmt.Fprintf(cmd.OutOrStdout(), "curate progress records=%d elapsed=%s\n",
					lineNumber, time.Since(startedAt).Round(time.Second))
			}
		}
	}()

	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lineNumber++
		var record visionCurateInputRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return fmt.Errorf("input line %d: %w", lineNumber, err)
		}
		if record.File == "" || record.FileSHA256 == "" || record.Width <= 0 || record.Height <= 0 {
			return fmt.Errorf("input line %d has invalid image identity", lineNumber)
		}
		for _, model := range record.Inference.Models {
			for _, label := range model.Labels {
				seenSources[visionCurateSource(model.Detector, label)] = struct{}{}
			}
		}
		for thresholdIndex, threshold := range opts.thresholds {
			labels := make([]visionCurateLabel, 0, len(record.Detections))
			for _, detection := range record.Detections {
				if detection.Confidence < threshold {
					continue
				}
				source := visionCurateSource(detection.Detector, detection.Label)
				class, ok := ruleSources[source]
				if !ok {
					continue
				}
				item := visionCurateLabel{
					ClassID:        class.ID,
					Label:          class.Name,
					SourceDetector: detection.Detector,
					SourceLabel:    detection.Label,
					SourceModel:    detection.Model,
					Confidence:     detection.Confidence,
					BBox:           detection.BBox,
					BBoxPixels: visionExportPixelRect{
						X1: roundCoordinate(detection.BBox.X1 * float64(record.Width)),
						Y1: roundCoordinate(detection.BBox.Y1 * float64(record.Height)),
						X2: roundCoordinate(detection.BBox.X2 * float64(record.Width)),
						Y2: roundCoordinate(detection.BBox.Y2 * float64(record.Height)),
					},
					AreaRatio: (detection.BBox.X2 - detection.BBox.X1) *
						(detection.BBox.Y2 - detection.BBox.Y1),
				}
				labels = append(labels, item)
				stat := &stats[class.ID].Stats[thresholdIndex]
				stat.Boxes++
				stat.ConfSum += detection.Confidence
				stat.Images[uint32(lineNumber-1)] = struct{}{}
			}
			compact := visionCurateCompactRecord{
				SchemaVersion: visionCurateSchemaVersion,
				Threshold:     threshold,
				RecordKey:     record.RecordKey,
				File:          record.File,
				FileSHA256:    record.FileSHA256,
				Width:         record.Width,
				Height:        record.Height,
				Labels:        labels,
			}
			data, err := json.Marshal(&compact)
			if err != nil {
				return fmt.Errorf("marshal curated line %d: %w", lineNumber, err)
			}
			data = append(data, '\n')
			if err := writeAll(writers[thresholdIndex], data); err != nil {
				return fmt.Errorf("write curated line %d: %w", lineNumber, err)
			}
			summaries[thresholdIndex].Records++
			summaries[thresholdIndex].Boxes += len(labels)
			if len(labels) == 0 {
				summaries[thresholdIndex].Negative++
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if lineNumber == 0 {
		return fmt.Errorf("input contains no records")
	}
	if err := validateVisionCurateCoverage(seenSources, rules); err != nil {
		return err
	}
	for index, class := range classes {
		reference := stats[index].Stats[referenceIndex]
		if reference.Boxes < rules.MinimumBoxes {
			return fmt.Errorf("class %s from %s has %d boxes at %.2f, below minimum %d",
				class.Name, class.Source, reference.Boxes, rules.ReferenceThreshold, rules.MinimumBoxes)
		}
	}
	for index := range summaries {
		for _, classStats := range stats {
			if classStats.Stats[index].Boxes > 0 {
				summaries[index].Classes++
			}
		}
	}

	for _, writer := range writers {
		if err := writer.Flush(); err != nil {
			return err
		}
	}
	for index, file := range outputs {
		if err := file.Sync(); err != nil {
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		outputs[index] = nil
		if err := os.Rename(tempPaths[index], finalPaths[index]); err != nil {
			return err
		}
	}

	if err := writeVisionCurateClassMap(filepath.Join(opts.outputDir, "class-map.json"), classes); err != nil {
		return err
	}
	if err := writeVisionCurateStats(filepath.Join(opts.outputDir, "class-stats.csv"),
		stats, opts.thresholds); err != nil {
		return err
	}
	summary := visionCurateSummary{
		SchemaVersion:      visionCurateSchemaVersion,
		RulesSchema:        rules.SchemaVersion,
		Input:              filepath.Base(opts.inputPath),
		InputRecords:       lineNumber,
		ReferenceThreshold: rules.ReferenceThreshold,
		MinimumBoxes:       rules.MinimumBoxes,
		Classes:            classes,
		Excluded:           rules.Exclude,
		Thresholds:         summaries,
	}
	if err := writeJSONFile(filepath.Join(opts.outputDir, "summary.json"), &summary); err != nil {
		return err
	}
	if err := writeAllSummaryLog(filepath.Join(opts.outputDir, "run.log"), startedAt, summaries); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(),
		"curated records=%d classes=%d elapsed=%s\n",
		lineNumber, len(classes), time.Since(startedAt).Round(time.Millisecond))
	for _, item := range summaries {
		fmt.Fprintf(cmd.OutOrStdout(), "threshold=%.2f boxes=%d negatives=%d classes=%d file=%s\n",
			item.Threshold, item.Boxes, item.Negative, item.Classes, item.OutputFile)
	}
	return nil
}

func loadVisionCurateRules(path string) (visionCurateRules, []visionCurateClass,
	map[string]visionCurateClass, error,
) {
	var rules visionCurateRules
	file, err := os.Open(path)
	if err != nil {
		return rules, nil, nil, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&rules); err != nil {
		return rules, nil, nil, fmt.Errorf("decode curation rules: %w", err)
	}
	if rules.SchemaVersion != "manyacg-vision-curation-v1" {
		return rules, nil, nil, fmt.Errorf("unsupported rules schema %q", rules.SchemaVersion)
	}
	if rules.ReferenceThreshold <= 0 || rules.ReferenceThreshold > 1 {
		return rules, nil, nil, fmt.Errorf("invalid reference threshold %.3f", rules.ReferenceThreshold)
	}
	if rules.MinimumBoxes <= 0 {
		return rules, nil, nil, fmt.Errorf("minimum_boxes must be positive")
	}
	classes := make([]visionCurateClass, len(rules.Classes))
	sources := make(map[string]visionCurateClass, len(rules.Classes))
	ids := make(map[int]struct{}, len(rules.Classes))
	names := make(map[string]struct{}, len(rules.Classes))
	for _, rule := range rules.Classes {
		if rule.ID < 0 || rule.ID >= len(rules.Classes) {
			return rules, nil, nil, fmt.Errorf("class %q has invalid id %d", rule.Name, rule.ID)
		}
		if _, ok := ids[rule.ID]; ok {
			return rules, nil, nil, fmt.Errorf("duplicate class id %d", rule.ID)
		}
		if _, ok := names[rule.Name]; ok {
			return rules, nil, nil, fmt.Errorf("duplicate class name %q", rule.Name)
		}
		if len(rule.Sources) != 1 {
			return rules, nil, nil, fmt.Errorf("class %s must have exactly one teacher source", rule.Name)
		}
		source := strings.TrimSpace(rule.Sources[0])
		if source == "" {
			return rules, nil, nil, fmt.Errorf("class %s has an empty source", rule.Name)
		}
		if _, ok := sources[source]; ok {
			return rules, nil, nil, fmt.Errorf("source %s is included more than once", source)
		}
		class := visionCurateClass{ID: rule.ID, Name: rule.Name, Source: source}
		classes[rule.ID] = class
		sources[source] = class
		ids[rule.ID] = struct{}{}
		names[rule.Name] = struct{}{}
	}
	excluded := make(map[string]struct{}, len(rules.Exclude))
	for _, rule := range rules.Exclude {
		if rule.Source == "" || rule.Reason == "" {
			return rules, nil, nil, fmt.Errorf("exclude rules need source and reason")
		}
		if _, ok := sources[rule.Source]; ok {
			return rules, nil, nil, fmt.Errorf("source %s is both included and excluded", rule.Source)
		}
		if _, ok := excluded[rule.Source]; ok {
			return rules, nil, nil, fmt.Errorf("source %s is excluded more than once", rule.Source)
		}
		excluded[rule.Source] = struct{}{}
	}
	return rules, classes, sources, nil
}

func validateVisionCurateCoverage(seen map[string]struct{}, rules visionCurateRules) error {
	covered := make(map[string]struct{}, len(rules.Classes)+len(rules.Exclude))
	for _, class := range rules.Classes {
		covered[class.Sources[0]] = struct{}{}
	}
	for _, rule := range rules.Exclude {
		covered[rule.Source] = struct{}{}
	}
	for source := range seen {
		if _, ok := covered[source]; !ok {
			return fmt.Errorf("model label %s has no curation include/exclude rule", source)
		}
	}
	for source := range covered {
		if _, ok := seen[source]; !ok {
			return fmt.Errorf("curation rule references unknown model label %s", source)
		}
	}
	return nil
}

func writeVisionCurateClassMap(path string, classes []visionCurateClass) error {
	type classDocument struct {
		Classes []visionCurateClass `json:"classes"`
	}
	return writeJSONFile(path, &classDocument{Classes: classes})
}

func writeVisionCurateStats(path string, stats []visionCurateClassStats,
	thresholds []float64,
) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write([]string{
		"class_id", "label", "source", "threshold", "boxes", "images", "avg_confidence",
	}); err != nil {
		return err
	}
	for _, classStats := range stats {
		for index, threshold := range thresholds {
			stat := classStats.Stats[index]
			average := 0.0
			if stat.Boxes > 0 {
				average = stat.ConfSum / float64(stat.Boxes)
			}
			if err := writer.Write([]string{
				strconv.Itoa(classStats.Class.ID),
				classStats.Class.Name,
				classStats.Class.Source,
				fmt.Sprintf("%.2f", threshold),
				strconv.Itoa(stat.Boxes),
				strconv.Itoa(len(stat.Images)),
				fmt.Sprintf("%.6f", average),
			}); err != nil {
				return err
			}
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}
	return file.Sync()
}

func writeJSONFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func writeAllSummaryLog(path string, startedAt time.Time,
	summaries []visionCurateThresholdSummary,
) error {
	var builder strings.Builder
	fmt.Fprintf(&builder, "started=%s\n", startedAt.Format(time.RFC3339))
	for _, summary := range summaries {
		fmt.Fprintf(&builder, "threshold=%.2f records=%d boxes=%d negatives=%d classes=%d output=%s\n",
			summary.Threshold, summary.Records, summary.Boxes, summary.Negative,
			summary.Classes, summary.OutputFile)
	}
	fmt.Fprintf(&builder, "finished=%s\n", time.Now().Format(time.RFC3339))
	return os.WriteFile(path, []byte(builder.String()), 0o644)
}

func closeVisionCurateFiles(files []*os.File) {
	for _, file := range files {
		if file != nil {
			_ = file.Close()
		}
	}
}

func visionCurateSource(detector, label string) string {
	return detector + "/" + label
}

func findVisionCurateThreshold(thresholds []float64, target float64) int {
	for index, threshold := range thresholds {
		if threshold == target {
			return index
		}
	}
	return -1
}
