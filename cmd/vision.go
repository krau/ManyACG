package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/gen2brain/avif"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/vision"
	"github.com/krau/ManyACG/internal/service"
	"github.com/spf13/cobra"
	_ "golang.org/x/image/webp"
)

var (
	visionInferOut       string
	visionInferJSONOut   string
	visionInferThreshold float64
)

var visionCmd = &cobra.Command{
	Use:   "vision",
	Short: "Inspect and test the object detection runtime",
}

var visionCheckCmd = &cobra.Command{
	Use:         "check",
	Short:       "Load the configured object detection model",
	Annotations: map[string]string{mainCommandAnnotation: "true"},
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := runtimecfg.Get()
		engine, err := vision.Init(cmd.Context(), cfg.Vision)
		if err != nil {
			return err
		}
		defer engine.Close()
		if !engine.Enabled() {
			fmt.Println("object detection is disabled")
			return nil
		}
		if warmer, ok := engine.(interface{ Warmup(context.Context) error }); ok {
			if err := warmer.Warmup(cmd.Context()); err != nil {
				return err
			}
		}
		detectors := []string(nil)
		if source, ok := engine.(interface{ LoadedDetectors() []string }); ok {
			detectors = source.LoadedDetectors()
		}
		providers := []string(nil)
		if source, ok := engine.(interface{ AvailableProviders() []string }); ok {
			providers = source.AvailableProviders()
		}
		fmt.Printf("pipeline: %s\n", engine.PipelineVersion())
		fmt.Printf("detectors: %v\n", detectors)
		fmt.Printf("providers: %v\n", providers)
		return nil
	},
}

var visionInferCmd = &cobra.Command{
	Use:         "infer <image-path>",
	Short:       "Run object detection on an image and output structured JSON and visualization",
	Args:        cobra.ExactArgs(1),
	Annotations: map[string]string{mainCommandAnnotation: "true"},
	RunE: func(cmd *cobra.Command, args []string) error {
		imagePath := args[0]
		cfg := runtimecfg.Get().Vision
		cfg.Enable = true
		cfg.IdleUnloadSeconds = 0
		if visionInferThreshold > 0 {
			cfg.ManyACG.Threshold = visionInferThreshold
		}
		engine, err := vision.Init(cmd.Context(), cfg)
		if err != nil {
			return err
		}
		defer engine.Close()

		f, err := os.Open(imagePath)
		if err != nil {
			return fmt.Errorf("open image %s: %w", imagePath, err)
		}
		img, _, err := image.Decode(f)
		f.Close()
		if err != nil {
			return fmt.Errorf("decode image %s: %w", imagePath, err)
		}

		res, err := service.InspectVisionImage(cmd.Context(), engine, img)
		if err != nil {
			return err
		}

		outPath := visionInferOut
		if !cmd.Flags().Changed("out") {
			ext := filepath.Ext(imagePath)
			outPath = strings.TrimSuffix(imagePath, ext) + "_vision.jpg"
		}
		if outPath != "" {
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return fmt.Errorf("create output directory: %w", err)
			}
			if err := os.WriteFile(outPath, res.VisualJPEG, 0o644); err != nil {
				return fmt.Errorf("write visualization image: %w", err)
			}
			fmt.Fprintf(os.Stderr, "saved visualization to %s (objects=%d subjects=%d duration=%dms)\n",
				outPath, res.Total, res.Subjects, res.DurationMS)
		}

		encoded, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return err
		}
		if visionInferJSONOut != "" {
			if err := os.MkdirAll(filepath.Dir(visionInferJSONOut), 0o755); err != nil {
				return fmt.Errorf("create json output directory: %w", err)
			}
			if err := os.WriteFile(visionInferJSONOut, append(encoded, '\n'), 0o644); err != nil {
				return fmt.Errorf("write json output: %w", err)
			}
			fmt.Fprintf(os.Stderr, "saved json to %s\n", visionInferJSONOut)
			return nil
		}
		fmt.Println(string(encoded))
		return nil
	},
}

func init() {
	visionInferCmd.Flags().StringVarP(&visionInferOut, "out", "o", "", "output path for visualization JPEG (default: <input>_vision.jpg; pass \"\" to skip)")
	visionInferCmd.Flags().StringVar(&visionInferJSONOut, "json", "", "optional file path to write JSON output instead of stdout")
	visionInferCmd.Flags().Float64Var(&visionInferThreshold, "threshold", 0, "override confidence threshold for this run")

	rootCmd.AddCommand(visionCmd)
	visionCmd.AddCommand(visionCheckCmd)
	visionCmd.AddCommand(visionInferCmd)
}
