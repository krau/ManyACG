package cmd

import (
	"fmt"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/vision"
	"github.com/spf13/cobra"
)

var visionCmd = &cobra.Command{
	Use:   "vision",
	Short: "Manage object detection models and analyses",
}

var visionModelsCmd = &cobra.Command{
	Use:   "models",
	Short: "Inspect or download object detection models",
}

var visionModelsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List configured object detection models",
	RunE: func(cmd *cobra.Command, args []string) error {
		models, err := vision.Models(runtimecfg.Get().Vision)
		if err != nil {
			return err
		}
		for _, model := range models {
			status := "missing"
			if model.Downloaded {
				status = "ready"
			}
			fmt.Printf("%-10s %-24s %-8s %-11s %s\n",
				model.Detector, model.Version, status, model.License, model.Path)
		}
		return nil
	},
}

var visionModelsPullCmd = &cobra.Command{
	Use:   "pull",
	Short: "Download and verify configured object detection models",
	RunE: func(cmd *cobra.Command, args []string) error {
		models, err := vision.PullModels(cmd.Context(), runtimecfg.Get().Vision)
		if err != nil {
			return err
		}
		for _, model := range models {
			fmt.Printf("%-10s %-24s %-11s %s\n",
				model.Detector, model.Version, model.License, model.Path)
		}
		return nil
	},
}

var visionCheckCmd = &cobra.Command{
	Use:         "check",
	Short:       "Load every configured object detection model",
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
	visionCmd.AddCommand(visionModelsCmd)
	visionModelsCmd.AddCommand(visionModelsListCmd)
	visionModelsCmd.AddCommand(visionModelsPullCmd)
	visionCmd.AddCommand(visionCheckCmd)
}
