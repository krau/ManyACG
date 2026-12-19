package runtimecfg

import (
	"fmt"
	"math"
	"strings"
)

const DefaultImseekModelPath = "./models/imseek/sscd_disc_mixup.int8.onnx"

type ImseekConfig struct {
	Enable            bool   `toml:"enable" mapstructure:"enable" json:"enable" yaml:"enable"`
	Preset            string `toml:"preset" mapstructure:"preset" json:"preset" yaml:"preset"`
	ModelPath         string `toml:"model_path" mapstructure:"model_path" json:"model_path" yaml:"model_path"`
	ModelVersion      string `toml:"model_version" mapstructure:"model_version" json:"model_version" yaml:"model_version"`
	SHA256            string `toml:"sha256" mapstructure:"sha256" json:"sha256" yaml:"sha256"`
	RuntimePath       string `toml:"runtime_path" mapstructure:"runtime_path" json:"runtime_path" yaml:"runtime_path"`
	ExecutionProvider string `toml:"execution_provider" mapstructure:"execution_provider" json:"execution_provider" yaml:"execution_provider"`
	DeviceID          int    `toml:"device_id" mapstructure:"device_id" json:"device_id" yaml:"device_id"`
	IntraOpThreads    int    `toml:"intra_op_threads" mapstructure:"intra_op_threads" json:"intra_op_threads" yaml:"intra_op_threads"`
	CPUMemArena       bool   `toml:"cpu_mem_arena" mapstructure:"cpu_mem_arena" json:"cpu_mem_arena" yaml:"cpu_mem_arena"`
	IdleUnloadSeconds uint   `toml:"idle_unload_seconds" mapstructure:"idle_unload_seconds" json:"idle_unload_seconds" yaml:"idle_unload_seconds"`

	// Optional overrides for custom or non-default models.
	InputSize int       `toml:"input_size" mapstructure:"input_size" json:"input_size" yaml:"input_size"`
	Dim       int       `toml:"dim" mapstructure:"dim" json:"dim" yaml:"dim"`
	Pooling   string    `toml:"pooling" mapstructure:"pooling" json:"pooling" yaml:"pooling"`
	Mean      []float32 `toml:"mean" mapstructure:"mean" json:"mean" yaml:"mean"`
	Std       []float32 `toml:"std" mapstructure:"std" json:"std" yaml:"std"`

	Count            int     `toml:"count" mapstructure:"count" json:"count" yaml:"count"`
	MinScore         float32 `toml:"min_score" mapstructure:"min_score" json:"min_score" yaml:"min_score"`
	CoarseCandidates int     `toml:"coarse_candidates" mapstructure:"coarse_candidates" json:"coarse_candidates" yaml:"coarse_candidates"`
	SearchMode       string  `toml:"search_mode" mapstructure:"search_mode" json:"search_mode" yaml:"search_mode"`
}

func (c ImseekConfig) Validate() error {
	if !c.Enable {
		return nil
	}
	preset := strings.ToLower(strings.TrimSpace(c.Preset))
	switch preset {
	case "", "sscd", "custom":
	default:
		return fmt.Errorf("imseek.preset must be sscd or custom")
	}
	if preset == "custom" && c.InputSize <= 0 {
		return fmt.Errorf("imseek.input_size must be greater than 0 when imseek.preset is custom")
	}
	if c.InputSize < 0 {
		return fmt.Errorf("imseek.input_size must not be negative")
	}
	if c.Dim < 0 || (c.Dim > 0 && (c.Dim < 8 || c.Dim > 4096)) {
		return fmt.Errorf("imseek.dim must be 0 or in [8, 4096]")
	}
	switch strings.ToLower(strings.TrimSpace(c.Pooling)) {
	case "", "direct", "cls", "mean":
	default:
		return fmt.Errorf("imseek.pooling must be one of direct, cls, mean")
	}
	if strings.TrimSpace(c.ModelPath) == "" {
		return fmt.Errorf("imseek.model_path is required when imseek.enable is true")
	}
	switch strings.ToLower(strings.TrimSpace(c.ExecutionProvider)) {
	case "", "cpu", "cuda":
	default:
		return fmt.Errorf("imseek.execution_provider must be cpu or cuda")
	}
	if c.DeviceID < 0 {
		return fmt.Errorf("imseek.device_id must not be negative")
	}
	if c.IntraOpThreads < 0 {
		return fmt.Errorf("imseek.intra_op_threads must not be negative")
	}
	if uint64(c.IdleUnloadSeconds) > maxDurationSeconds-1 {
		return fmt.Errorf("imseek.idle_unload_seconds is too large")
	}
	if c.Count < 0 {
		return fmt.Errorf("imseek.count must not be negative")
	}
	if c.CoarseCandidates < 0 {
		return fmt.Errorf("imseek.coarse_candidates must not be negative")
	}
	if len(c.Mean) != 0 || len(c.Std) != 0 {
		if len(c.Mean) != 3 || len(c.Std) != 3 {
			return fmt.Errorf("imseek.mean and imseek.std must both have 3 values when specified")
		}
		for i := range 3 {
			if math.IsNaN(float64(c.Mean[i])) || math.IsInf(float64(c.Mean[i]), 0) {
				return fmt.Errorf("imseek.mean[%d] must be finite", i)
			}
			if math.IsNaN(float64(c.Std[i])) || math.IsInf(float64(c.Std[i]), 0) || c.Std[i] <= 0 {
				return fmt.Errorf("imseek.std[%d] must be finite and positive", i)
			}
		}
	}
	if !(c.MinScore >= 0 && c.MinScore <= 1) {
		return fmt.Errorf("imseek.min_score must be in [0, 1]")
	}
	switch strings.ToLower(strings.TrimSpace(c.SearchMode)) {
	case "", "bq", "exact":
	default:
		return fmt.Errorf("imseek.search_mode must be bq or exact")
	}
	return nil
}

func (c ImseekConfig) MeanTriplet() [3]float32 {
	if len(c.Mean) != 3 {
		return [3]float32{}
	}
	return [3]float32{c.Mean[0], c.Mean[1], c.Mean[2]}
}

func (c ImseekConfig) StdTriplet() [3]float32 {
	if len(c.Std) != 3 {
		return [3]float32{}
	}
	return [3]float32{c.Std[0], c.Std[1], c.Std[2]}
}
