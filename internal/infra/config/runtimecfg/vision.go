package runtimecfg

import (
	"fmt"
	"slices"
)

const (
	VisionEngineLegacy    = "legacy"
	VisionEngineTeacher16 = "teacher16"
	VisionEngineDistill   = "distill"
)

var defaultVisionDetectors = []string{
	"head",
	"eye",
	"face",
	"hand",
	"halfbody",
	"person",
	"censor",
	"nudenet",
	"booru",
}

var knownVisionDetectors = []string{
	"head",
	"eye",
	"face",
	"hand",
	"halfbody",
	"person",
	"censor",
	"nudenet",
	"booru",
}

type VisionModelOverride struct {
	ModelPath        string  `toml:"model_path" mapstructure:"model_path" json:"model_path" yaml:"model_path"`
	Threshold        float64 `toml:"threshold" mapstructure:"threshold" json:"threshold" yaml:"threshold"`
	IoUThreshold     float64 `toml:"iou_threshold" mapstructure:"iou_threshold" json:"iou_threshold" yaml:"iou_threshold"`
	MaxInferenceSize int     `toml:"max_inference_size" mapstructure:"max_inference_size" json:"max_inference_size" yaml:"max_inference_size"`
}

type VisionDistillConfig struct {
	ModelPath string `toml:"model_path" mapstructure:"model_path" json:"model_path" yaml:"model_path"`
	SHA256    string `toml:"sha256" mapstructure:"sha256" json:"sha256" yaml:"sha256"`

	Threshold    float64 `toml:"threshold" mapstructure:"threshold" json:"threshold" yaml:"threshold"`
	IoUThreshold float64 `toml:"iou_threshold" mapstructure:"iou_threshold" json:"iou_threshold" yaml:"iou_threshold"`
	MaxDet       int     `toml:"max_det" mapstructure:"max_det" json:"max_det" yaml:"max_det"`
}

type VisionConfig struct {
	Enable            bool   `toml:"enable" mapstructure:"enable" json:"enable" yaml:"enable"`
	Engine            string `toml:"engine" mapstructure:"engine" json:"engine" yaml:"engine"`
	RuntimePath       string `toml:"runtime_path" mapstructure:"runtime_path" json:"runtime_path" yaml:"runtime_path"`
	ExecutionProvider string `toml:"execution_provider" mapstructure:"execution_provider" json:"execution_provider" yaml:"execution_provider"`
	DeviceID          int    `toml:"device_id" mapstructure:"device_id" json:"device_id" yaml:"device_id"`
	ModelDir          string `toml:"model_dir" mapstructure:"model_dir" json:"model_dir" yaml:"model_dir"`
	PipelineVersion   string `toml:"pipeline_version" mapstructure:"pipeline_version" json:"pipeline_version" yaml:"pipeline_version"`

	Detectors []string `toml:"detectors" mapstructure:"detectors" json:"detectors" yaml:"detectors"`

	Workers          int    `toml:"workers" mapstructure:"workers" json:"workers" yaml:"workers"`
	RescanInterval   uint   `toml:"rescan_interval" mapstructure:"rescan_interval" json:"rescan_interval" yaml:"rescan_interval"`
	MaxAttempts      uint   `toml:"max_attempts" mapstructure:"max_attempts" json:"max_attempts" yaml:"max_attempts"`
	TimeoutSeconds   uint   `toml:"timeout_seconds" mapstructure:"timeout_seconds" json:"timeout_seconds" yaml:"timeout_seconds"`
	MaxSourcePixels  uint64 `toml:"max_source_pixels" mapstructure:"max_source_pixels" json:"max_source_pixels" yaml:"max_source_pixels"`
	IntraOpThreads   int    `toml:"intra_op_threads" mapstructure:"intra_op_threads" json:"intra_op_threads" yaml:"intra_op_threads"`
	AutoDownload     bool   `toml:"auto_download" mapstructure:"auto_download" json:"auto_download" yaml:"auto_download"`
	EnqueueBatchSize int    `toml:"enqueue_batch_size" mapstructure:"enqueue_batch_size" json:"enqueue_batch_size" yaml:"enqueue_batch_size"`

	Overrides map[string]VisionModelOverride `toml:"overrides" mapstructure:"overrides" json:"overrides" yaml:"overrides"`

	Distill         VisionDistillConfig    `toml:"distill" mapstructure:"distill" json:"distill" yaml:"distill"`
	ClassThresholds map[string]float64     `toml:"class_thresholds" mapstructure:"class_thresholds" json:"class_thresholds" yaml:"class_thresholds"`
}

// NormalizedEngine returns the configured engine name, defaulting to legacy.
func (c VisionConfig) NormalizedEngine() string {
	if c.Engine == "" {
		return VisionEngineLegacy
	}
	return c.Engine
}

func (c VisionConfig) DistillThreshold() float64 {
	if c.Distill.Threshold > 0 {
		return c.Distill.Threshold
	}
	return 0.25
}

func (c VisionConfig) DistillIoUThreshold() float64 {
	if c.Distill.IoUThreshold > 0 {
		return c.Distill.IoUThreshold
	}
	return 0.7
}

func (c VisionConfig) DistillMaxDet() int {
	if c.Distill.MaxDet > 0 {
		return c.Distill.MaxDet
	}
	return 300
}

func (c VisionConfig) EnabledDetectorSet() map[string]struct{} {
	enabled := c.Detectors
	if len(enabled) == 0 {
		enabled = defaultVisionDetectors
	}
	result := make(map[string]struct{}, len(enabled)+1)
	for _, detector := range enabled {
		result[detector] = struct{}{}
	}
	return result
}

func VisionDetectorNames() []string {
	return append([]string(nil), knownVisionDetectors...)
}

func sameDetectorSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]struct{}, len(a))
	for _, detector := range a {
		if _, duplicate := set[detector]; duplicate {
			return false
		}
		set[detector] = struct{}{}
	}
	for _, detector := range b {
		if _, ok := set[detector]; !ok {
			return false
		}
	}
	return true
}

func (c VisionConfig) Validate() error {
	if !c.Enable {
		return nil
	}
	engine := c.NormalizedEngine()
	switch engine {
	case VisionEngineLegacy, VisionEngineTeacher16, VisionEngineDistill:
	default:
		return fmt.Errorf("vision.engine must be legacy, teacher16 or distill")
	}
	if c.Workers <= 0 || c.Workers > 8 {
		return fmt.Errorf("vision.workers must be between 1 and 8")
	}
	switch c.ExecutionProvider {
	case "", "cpu", "cuda":
	default:
		return fmt.Errorf("vision.execution_provider must be cpu or cuda")
	}
	if c.DeviceID < 0 {
		return fmt.Errorf("vision.device_id must not be negative")
	}
	if c.RescanInterval == 0 {
		return fmt.Errorf("vision.rescan_interval must be greater than 0")
	}
	if c.TimeoutSeconds == 0 {
		return fmt.Errorf("vision.timeout_seconds must be greater than 0")
	}
	if c.MaxAttempts == 0 {
		return fmt.Errorf("vision.max_attempts must be greater than 0")
	}
	if c.MaxSourcePixels > 0 && c.MaxSourcePixels < 640*640 {
		return fmt.Errorf("vision.max_source_pixels must be at least 640*640")
	}
	if c.IntraOpThreads <= 0 {
		return fmt.Errorf("vision.intra_op_threads must be greater than 0")
	}
	if c.EnqueueBatchSize <= 0 {
		return fmt.Errorf("vision.enqueue_batch_size must be greater than 0")
	}
	if c.Distill.Threshold < 0 || c.Distill.Threshold >= 1 {
		return fmt.Errorf("vision.distill.threshold must be in [0, 1)")
	}
	if c.Distill.IoUThreshold < 0 || c.Distill.IoUThreshold >= 1 {
		return fmt.Errorf("vision.distill.iou_threshold must be in [0, 1)")
	}
	if c.Distill.MaxDet < 0 {
		return fmt.Errorf("vision.distill.max_det must not be negative")
	}
	for label, threshold := range c.ClassThresholds {
		if threshold <= 0 || threshold > 1 {
			return fmt.Errorf("vision.class_thresholds[%q] must be in (0, 1]", label)
		}
	}
	if engine == VisionEngineDistill && len(c.Detectors) > 0 {
		return fmt.Errorf("vision.detectors must be empty when vision.engine is distill")
	}
	if engine == VisionEngineTeacher16 && len(c.Detectors) > 0 && !sameDetectorSet(c.Detectors, knownVisionDetectors) {
		return fmt.Errorf("vision.engine teacher16 loads all nine detectors; leave vision.detectors empty or list all of them")
	}
	detectors := c.Detectors
	if engine == VisionEngineLegacy && len(detectors) == 0 {
		detectors = defaultVisionDetectors
	}
	for i, detector := range detectors {
		if !slices.Contains(knownVisionDetectors, detector) {
			return fmt.Errorf("vision.detectors contains unknown detector %q", detector)
		}
		if slices.Contains(detectors[:i], detector) {
			return fmt.Errorf("vision.detectors contains duplicate detector %q", detector)
		}
	}
	for detector := range c.Overrides {
		if !slices.Contains(knownVisionDetectors, detector) {
			return fmt.Errorf("vision.overrides contains unknown detector %q", detector)
		}
	}
	return nil
}
