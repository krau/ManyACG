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
