package runtimecfg

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func validVisionConfig() VisionConfig {
	return VisionConfig{
		Enable:           true,
		Engine:           VisionEngineManyACG,
		Workers:          1,
		RescanInterval:   600,
		TimeoutSeconds:   120,
		MaxAttempts:      5,
		IntraOpThreads:   1,
		EnqueueBatchSize: 200,
	}
}

func TestVisionConfigValidateIntervals(t *testing.T) {
	cfg := validVisionConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid vision config rejected: %v", err)
	}
	cfg.TimeoutSeconds = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("zero timeout was accepted")
	}
	cfg.TimeoutSeconds = 120
	cfg.ExecutionProvider = "cuda"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("CUDA vision config rejected: %v", err)
	}
	cfg.ExecutionProvider = "gpu"
	if err := cfg.Validate(); err == nil {
		t.Fatal("unknown execution provider was accepted")
	}
}

func TestVisionDisabledConfigIsValid(t *testing.T) {
	cfg := VisionConfig{}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled vision config rejected: %v", err)
	}
}

func TestVisionEngineValidation(t *testing.T) {
	cfg := validVisionConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("manyacg config rejected: %v", err)
	}
	cfg.Engine = "legacy"
	if err := cfg.Validate(); err == nil {
		t.Fatal("legacy engine was accepted")
	}
	cfg.Engine = ""
	if err := cfg.Validate(); err != nil {
		t.Fatalf("empty engine should default to manyacg: %v", err)
	}
}

func TestVisionManyACGDefaults(t *testing.T) {
	cfg := VisionConfig{}
	if got := cfg.NormalizedEngine(); got != VisionEngineManyACG {
		t.Fatalf("default engine = %q", got)
	}
	if got := cfg.ManyACGThreshold(); got != 0.25 {
		t.Fatalf("default threshold = %v", got)
	}
	if got := cfg.ManyACGIoUThreshold(); got != 0.7 {
		t.Fatalf("default IoU = %v", got)
	}
	if got := cfg.ManyACGMaxDet(); got != 300 {
		t.Fatalf("default max_det = %d", got)
	}
}

func TestVisionClassThresholdValidation(t *testing.T) {
	cfg := validVisionConfig()
	cfg.ClassThresholds = map[string]float64{"foot": 1.5}
	if err := cfg.Validate(); err == nil {
		t.Fatal("out-of-range class threshold was accepted")
	}
	cfg.ClassThresholds = map[string]float64{"foot": 0.3}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid class threshold rejected: %v", err)
	}
}

func TestVisionManyACGEnvOverridesUnmarshal(t *testing.T) {
	t.Setenv("MANYACG_VISION_MANYACG_MODEL_PATH", "/custom/model.onnx")
	t.Setenv("MANYACG_VISION_MANYACG_SHA256", "deadbeef")
	t.Setenv("MANYACG_VISION_MANYACG_THRESHOLD", "0.42")
	t.Setenv("MANYACG_VISION_MANYACG_IOU_THRESHOLD", "0.55")
	t.Setenv("MANYACG_VISION_MANYACG_MAX_DET", "123")

	v := viper.New()
	v.SetEnvPrefix("manyacg")
	v.AutomaticEnv()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.SetDefault("vision.manyacg.model_path", DefaultVisionModelPath)
	v.SetDefault("vision.manyacg.sha256", "")
	v.SetDefault("vision.manyacg.threshold", 0.25)
	v.SetDefault("vision.manyacg.iou_threshold", 0.7)
	v.SetDefault("vision.manyacg.max_det", 300)

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if cfg.Vision.ManyACG.ModelPath != "/custom/model.onnx" ||
		cfg.Vision.ManyACG.SHA256 != "deadbeef" ||
		cfg.Vision.ManyACG.Threshold != 0.42 ||
		cfg.Vision.ManyACG.IoUThreshold != 0.55 ||
		cfg.Vision.ManyACG.MaxDet != 123 {
		t.Fatalf("env overrides were not applied: %+v", cfg.Vision.ManyACG)
	}
}
