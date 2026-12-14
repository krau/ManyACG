package runtimecfg

import "fmt"

const (
	VisionEngineManyACG    = "manyacg"
	DefaultVisionModelPath = "./models/vision/manyacg/model.onnx"
)

type VisionManyACGConfig struct {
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
	PipelineVersion   string `toml:"pipeline_version" mapstructure:"pipeline_version" json:"pipeline_version" yaml:"pipeline_version"`

	Workers           int    `toml:"workers" mapstructure:"workers" json:"workers" yaml:"workers"`
	RescanInterval    uint   `toml:"rescan_interval" mapstructure:"rescan_interval" json:"rescan_interval" yaml:"rescan_interval"`
	MaxAttempts       uint   `toml:"max_attempts" mapstructure:"max_attempts" json:"max_attempts" yaml:"max_attempts"`
	TimeoutSeconds    uint   `toml:"timeout_seconds" mapstructure:"timeout_seconds" json:"timeout_seconds" yaml:"timeout_seconds"`
	IdleUnloadSeconds uint   `toml:"idle_unload_seconds" mapstructure:"idle_unload_seconds" json:"idle_unload_seconds" yaml:"idle_unload_seconds"`
	MaxSourcePixels   uint64 `toml:"max_source_pixels" mapstructure:"max_source_pixels" json:"max_source_pixels" yaml:"max_source_pixels"`
	IntraOpThreads    int    `toml:"intra_op_threads" mapstructure:"intra_op_threads" json:"intra_op_threads" yaml:"intra_op_threads"`
	CPUMemArena       bool   `toml:"cpu_mem_arena" mapstructure:"cpu_mem_arena" json:"cpu_mem_arena" yaml:"cpu_mem_arena"`
	EnqueueBatchSize  int    `toml:"enqueue_batch_size" mapstructure:"enqueue_batch_size" json:"enqueue_batch_size" yaml:"enqueue_batch_size"`

	ManyACG         VisionManyACGConfig `toml:"manyacg" mapstructure:"manyacg" json:"manyacg" yaml:"manyacg"`
	ClassThresholds map[string]float64  `toml:"class_thresholds" mapstructure:"class_thresholds" json:"class_thresholds" yaml:"class_thresholds"`
}

// NormalizedEngine returns the configured engine name, defaulting to manyacg.
func (c VisionConfig) NormalizedEngine() string {
	if c.Engine == "" {
		return VisionEngineManyACG
	}
	return c.Engine
}

func (c VisionConfig) ManyACGThreshold() float64 {
	if c.ManyACG.Threshold > 0 {
		return c.ManyACG.Threshold
	}
	return 0.25
}

func (c VisionConfig) ManyACGIoUThreshold() float64 {
	if c.ManyACG.IoUThreshold > 0 {
		return c.ManyACG.IoUThreshold
	}
	return 0.7
}

func (c VisionConfig) ManyACGMaxDet() int {
	if c.ManyACG.MaxDet > 0 {
		return c.ManyACG.MaxDet
	}
	return 300
}

func (c VisionConfig) Validate() error {
	if !c.Enable {
		return nil
	}
	if c.NormalizedEngine() != VisionEngineManyACG {
		return fmt.Errorf("vision.engine must be manyacg")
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
	if c.ManyACG.Threshold < 0 || c.ManyACG.Threshold >= 1 {
		return fmt.Errorf("vision.manyacg.threshold must be in [0, 1)")
	}
	if c.ManyACG.IoUThreshold < 0 || c.ManyACG.IoUThreshold >= 1 {
		return fmt.Errorf("vision.manyacg.iou_threshold must be in [0, 1)")
	}
	if c.ManyACG.MaxDet < 0 {
		return fmt.Errorf("vision.manyacg.max_det must not be negative")
	}
	for label, threshold := range c.ClassThresholds {
		if threshold <= 0 || threshold > 1 {
			return fmt.Errorf("vision.class_thresholds[%q] must be in (0, 1]", label)
		}
	}
	return nil
}
