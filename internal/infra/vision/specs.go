package vision

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
)

type modelSpec struct {
	Detector     string
	Name         string
	Revision     string
	FileName     string
	LocalFile    string
	SHA256       string
	Labels       []string
	Threshold    float64
	IoUThreshold float64
	InputSize    int

	Letterbox       bool
	MaxDetections   int
	ClassThresholds map[string]float64
}

func (s modelSpec) Version() string {
	revision := s.Revision
	if len(revision) > 12 {
		revision = revision[:12]
	}
	if revision == "" {
		return s.Name
	}
	return s.Name + "@" + revision
}

func (s modelSpec) LocalPath() string {
	if s.LocalFile != "" {
		return s.LocalFile
	}
	return runtimecfg.DefaultVisionModelPath
}

func specsForConfig(cfg runtimecfg.VisionConfig) ([]modelSpec, error) {
	spec, err := manyACGSpec(cfg)
	if err != nil {
		return nil, err
	}
	return []modelSpec{spec}, nil
}

func manyACGSpec(cfg runtimecfg.VisionConfig) (modelSpec, error) {
	for label := range cfg.ClassThresholds {
		if _, ok := unifiedClassIndex[label]; !ok {
			return modelSpec{}, fmt.Errorf("vision.class_thresholds contains unknown class %q", label)
		}
	}
	thresholds := make(map[string]float64, len(cfg.ClassThresholds))
	for label, threshold := range cfg.ClassThresholds {
		thresholds[label] = threshold
	}
	spec := modelSpec{
		Detector:        "manyacg",
		Name:            "yolo26m-class16",
		FileName:        "model.onnx",
		Labels:          unifiedLabels(),
		Threshold:       cfg.ManyACGThreshold(),
		IoUThreshold:    cfg.ManyACGIoUThreshold(),
		InputSize:       640,
		Letterbox:       true,
		MaxDetections:   cfg.ManyACGMaxDet(),
		ClassThresholds: thresholds,
	}
	spec.LocalFile = cfg.ManyACG.ModelPath
	if cfg.ManyACG.SHA256 != "" {
		spec.SHA256 = strings.ToLower(strings.TrimSpace(cfg.ManyACG.SHA256))
		spec.Revision = spec.SHA256
	}
	return spec, nil
}

// PipelineVersion returns the configured version or a deterministic fingerprint
// of the active model and thresholds. Existing pictures are re-queued
// automatically when the model or thresholds change.
func PipelineVersion(cfg runtimecfg.VisionConfig) (string, error) {
	if cfg.PipelineVersion != "" {
		return cfg.PipelineVersion, nil
	}
	specs, err := specsForConfig(cfg)
	if err != nil {
		return "", err
	}
	return pipelineVersionForSpecs(cfg, specs), nil
}

func pipelineVersionForSpecs(cfg runtimecfg.VisionConfig, specs []modelSpec) string {
	if cfg.PipelineVersion != "" {
		return cfg.PipelineVersion
	}
	hash := sha256.New()
	for _, spec := range specs {
		_, _ = fmt.Fprintf(hash, "%s|%s|%s|%.8f|%.8f|%d|%t|%d;",
			spec.Detector, spec.Name, spec.Revision, spec.Threshold, spec.IoUThreshold,
			spec.InputSize, spec.Letterbox, spec.MaxDetections)
	}
	labels := make([]string, 0, len(cfg.ClassThresholds))
	for label := range cfg.ClassThresholds {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	for _, label := range labels {
		_, _ = fmt.Fprintf(hash, "class:%s=%.8f;", label, cfg.ClassThresholds[label])
	}
	return "objects-" + hex.EncodeToString(hash.Sum(nil))[:12]
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func verifySHA256(path, expected string) error {
	actual, err := fileSHA256(path)
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("sha256 mismatch: got %s, expected %s", actual, expected)
	}
	return nil
}
