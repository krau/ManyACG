package vision

import (
	"context"
	"fmt"
	"image"
	"os"
	"sort"
	"strconv"
	"strings"

	ort "github.com/getcharzp/onnxruntime_purego"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
)

type manager struct {
	pipelineVersion string
	engine          *ort.Engine
	detector        *yoloDetector
}

type detectorSessionConfig struct {
	intraOpThreads    int
	executionProvider string
	deviceID          int
}

func newDetectorSessionOptions(engine *ort.Engine, cfg detectorSessionConfig) (*ort.SessionOptions, error) {
	options, err := engine.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	if err := options.SetIntraOpNumThreads(cfg.intraOpThreads); err != nil {
		options.Close()
		return nil, err
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.executionProvider))
	switch provider {
	case "", "cpu":
	case "cuda":
		if err := options.EnableCUDA(map[string]string{
			"device_id":              strconv.Itoa(cfg.deviceID),
			"arena_extend_strategy":  "kSameAsRequested",
			"cudnn_conv_algo_search": "HEURISTIC",
		}); err != nil {
			options.Close()
			return nil, fmt.Errorf("enable CUDA execution provider: %w", err)
		}
	default:
		options.Close()
		return nil, fmt.Errorf("unsupported execution provider %q", cfg.executionProvider)
	}
	return options, nil
}

func Disabled() Engine {
	return &noopEngine{}
}

func Init(ctx context.Context, cfg runtimecfg.VisionConfig) (Engine, error) {
	if !cfg.Enable {
		return Disabled(), nil
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	specs, err := specsForConfig(cfg)
	if err != nil {
		return nil, err
	}
	spec := specs[0]
	path := spec.LocalPath()
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("object model %s is unavailable at %s: %w", spec.Detector, path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("object model %s is not a regular file: %s", spec.Detector, path)
	}
	actualSHA256, err := fileSHA256(path)
	if err != nil {
		return nil, fmt.Errorf("object model %s: %w", spec.Detector, err)
	}
	if spec.SHA256 != "" && actualSHA256 != spec.SHA256 {
		return nil, fmt.Errorf("object model %s: sha256 mismatch: got %s, expected %s",
			spec.Detector, actualSHA256, spec.SHA256)
	}
	spec.SHA256 = actualSHA256
	spec.Revision = actualSHA256

	runtimePath := cfg.RuntimePath
	if runtimePath == "" {
		runtimePath = ort.DefaultLibraryPath()
	}
	engine, err := ort.NewEngine(runtimePath)
	if err != nil {
		return nil, fmt.Errorf("initialize ONNX Runtime from %s: %w", runtimePath, err)
	}
	pipelineVersion := pipelineVersionForSpecs(cfg, []modelSpec{spec})
	sessionConfig := detectorSessionConfig{
		intraOpThreads:    cfg.IntraOpThreads,
		executionProvider: cfg.ExecutionProvider,
		deviceID:          cfg.DeviceID,
	}
	detector, err := newYOLODetector(engine, spec, path, sessionConfig)
	if err != nil {
		engine.Close()
		return nil, err
	}
	return &manager{
		pipelineVersion: pipelineVersion,
		engine:          engine,
		detector:        detector,
	}, nil
}

func (m *manager) Enabled() bool { return true }

func (m *manager) PipelineVersion() string { return m.pipelineVersion }

func (m *manager) LoadedDetectors() []string {
	if m.detector == nil {
		return nil
	}
	return []string{m.detector.spec.Detector}
}

func (m *manager) AvailableProviders() []string {
	if m.engine == nil {
		return nil
	}
	providers, err := m.engine.GetAvailableProviders()
	if err != nil {
		return nil
	}
	return providers
}

func (m *manager) Analyze(ctx context.Context, img image.Image) ([]Detection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if img == nil || img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		return nil, fmt.Errorf("invalid input image")
	}
	detections, err := m.detector.Detect(ctx, img)
	if err != nil {
		return nil, err
	}
	assignSubjectIndexes(detections)
	return filterAndSortDetections(detections), nil
}

func (m *manager) Close() error {
	if m.detector != nil {
		m.detector.Close()
		m.detector = nil
	}
	if m.engine != nil {
		m.engine.Close()
		m.engine = nil
	}
	return nil
}

func assignSubjectIndexes(detections []Detection) {
	people := make([]int, 0)
	for index, detection := range detections {
		if detection.Kind == "person" {
			people = append(people, index)
		}
	}
	sort.SliceStable(people, func(i, j int) bool {
		a, b := detections[people[i]], detections[people[j]]
		if a.BBox.X1 == b.BBox.X1 {
			return a.BBox.Y1 < b.BBox.Y1
		}
		return a.BBox.X1 < b.BBox.X1
	})
	for subjectIndex, detectionIndex := range people {
		detections[detectionIndex].SubjectIndex = subjectIndex
	}
	for i := range detections {
		if detections[i].Kind == "person" {
			continue
		}
		if detections[i].SubjectIndex >= 0 {
			continue
		}
		bestIndex := -1
		bestContainment := 0.0
		area := rectArea(detections[i].BBox)
		if area <= 0 {
			continue
		}
		for subjectIndex, detectionIndex := range people {
			person := detections[detectionIndex]
			containment := intersectionArea(detections[i].BBox, person.BBox) / area
			if containment > bestContainment {
				bestContainment = containment
				bestIndex = subjectIndex
			}
		}
		if bestContainment >= 0.5 {
			detections[i].SubjectIndex = bestIndex
		}
	}
}

func filterAndSortDetections(detections []Detection) []Detection {
	filtered := detections[:0]
	for _, detection := range detections {
		if detection.Kind == "" || detection.Detector == "" || detection.Confidence <= 0 {
			continue
		}
		detection.BBox = clipRect(detection.BBox, 1, 1)
		if !validRect(detection.BBox) {
			continue
		}
		if detection.SubjectIndex < -1 {
			detection.SubjectIndex = -1
		}
		filtered = append(filtered, detection)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		if a.SubjectIndex != b.SubjectIndex {
			return a.SubjectIndex < b.SubjectIndex
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Detector != b.Detector {
			return a.Detector < b.Detector
		}
		if a.Confidence != b.Confidence {
			return a.Confidence > b.Confidence
		}
		if a.BBox.X1 != b.BBox.X1 {
			return a.BBox.X1 < b.BBox.X1
		}
		return a.BBox.Y1 < b.BBox.Y1
	})
	copy(detections, filtered)
	return detections[:len(filtered)]
}
