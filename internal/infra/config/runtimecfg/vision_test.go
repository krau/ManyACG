package runtimecfg

import "testing"

func TestVisionConfigValidateIntervals(t *testing.T) {
	cfg := VisionConfig{
		Enable:           true,
		Workers:          1,
		RescanInterval:   600,
		TimeoutSeconds:   120,
		MaxAttempts:      5,
		IntraOpThreads:   1,
		EnqueueBatchSize: 200,
	}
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
		t.Fatalf("read-only vision config rejected: %v", err)
	}
}

func TestDefaultVisionDetectorsIncludeEveryDetector(t *testing.T) {
	enabled := (VisionConfig{}).EnabledDetectorSet()
	if len(enabled) != len(knownVisionDetectors) {
		t.Fatalf("default detectors = %d, known = %d", len(enabled), len(knownVisionDetectors))
	}
	for _, detector := range knownVisionDetectors {
		if _, ok := enabled[detector]; !ok {
			t.Fatalf("default detector set is missing %q", detector)
		}
	}
}

func validVisionConfig() VisionConfig {
	return VisionConfig{
		Enable:           true,
		Workers:          1,
		RescanInterval:   600,
		TimeoutSeconds:   120,
		MaxAttempts:      5,
		IntraOpThreads:   1,
		EnqueueBatchSize: 200,
	}
}

func TestVisionEngineValidation(t *testing.T) {
	cfg := validVisionConfig()
	cfg.Engine = VisionEngineDistill
	cfg.Detectors = []string{"head"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("distill accepted an explicit detector list")
	}
	cfg.Detectors = nil
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid distill config rejected: %v", err)
	}

	cfg.Engine = VisionEngineTeacher16
	cfg.Detectors = []string{"head"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("teacher16 accepted a partial detector list")
	}
	cfg.Detectors = nil
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid teacher16 config rejected: %v", err)
	}
	cfg.Detectors = VisionDetectorNames()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("teacher16 rejected the full detector list: %v", err)
	}

	cfg.Engine = "bogus"
	if err := cfg.Validate(); err == nil {
		t.Fatal("unknown engine was accepted")
	}
}

func TestVisionDistillDefaults(t *testing.T) {
	cfg := VisionConfig{}
	if got := cfg.NormalizedEngine(); got != VisionEngineLegacy {
		t.Fatalf("default engine = %q", got)
	}
	if got := cfg.DistillThreshold(); got != 0.25 {
		t.Fatalf("default distill threshold = %v", got)
	}
	if got := cfg.DistillIoUThreshold(); got != 0.7 {
		t.Fatalf("default distill IoU = %v", got)
	}
	if got := cfg.DistillMaxDet(); got != 300 {
		t.Fatalf("default distill max_det = %d", got)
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
