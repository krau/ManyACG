package cmd

import (
	"context"
	"fmt"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/vision"
	"github.com/spf13/cobra"
)

var visionCmd = &cobra.Command{
	Use:   "vision",
	Short: "Inspect the object detection runtime",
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

func init() {
	rootCmd.AddCommand(visionCmd)
	visionCmd.AddCommand(visionCheckCmd)
}
