package runtimecfg

import (
	"fmt"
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
	InputSize int    `toml:"input_size" mapstructure:"input_size" json:"input_size" yaml:"input_size"`
	Dim       int    `toml:"dim" mapstructure:"dim" json:"dim" yaml:"dim"`
	Pooling   string `toml:"pooling" mapstructure:"pooling" json:"pooling" yaml:"pooling"`

	Count            int     `toml:"count" mapstructure:"count" json:"count" yaml:"count"`
	MinScore         float32 `toml:"min_score" mapstructure:"min_score" json:"min_score" yaml:"min_score"`
	CoarseCandidates int     `toml:"coarse_candidates" mapstructure:"coarse_candidates" json:"coarse_candidates" yaml:"coarse_candidates"`
	SearchMode       string  `toml:"search_mode" mapstructure:"search_mode" json:"search_mode" yaml:"search_mode"`
}

func (c ImseekConfig) Validate() error {
	if !c.Enable {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(c.Preset)) {
	case "", "sscd", "dinov2", "dinov3", "custom":
	default:
		return fmt.Errorf("imseek.preset must be one of sscd, dinov2, dinov3, custom")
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
	if c.MinScore < 0 || c.MinScore > 1 {
		return fmt.Errorf("imseek.min_score must be in [0, 1]")
	}
	switch strings.ToLower(strings.TrimSpace(c.SearchMode)) {
	case "", "bq", "exact":
	default:
		return fmt.Errorf("imseek.search_mode must be bq or exact")
	}
	return nil
}
