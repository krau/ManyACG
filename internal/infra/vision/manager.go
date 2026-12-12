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
	yoloDetectors   []*yoloDetector
	nudeNet         *nudeNetDetector
	loadedDetectors []string

	teacher16     bool
	distill       *yoloDetector
	unifiedIoU    float64
	unifiedMaxDet int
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
	if cfg.AutoDownload {
		if _, err := PullModels(ctx, cfg); err != nil {
			return nil, err
		}
	}
	for _, spec := range specs {
		path := spec.LocalPath(cfg.ModelDir)
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("object model %s is unavailable at %s (run `manyacg vision models pull`): %w",
				spec.Detector, path, err)
		}
		if spec.Size > 0 && info.Size() != spec.Size {
			return nil, fmt.Errorf("object model %s has size %d, expected %d", spec.Detector, info.Size(), spec.Size)
		}
		if spec.SHA256 != "" {
			if err := verifySHA256(path, spec.SHA256); err != nil {
				return nil, fmt.Errorf("object model %s: %w", spec.Detector, err)
			}
		}
	}

	runtimePath := cfg.RuntimePath
	if runtimePath == "" {
		runtimePath = ort.DefaultLibraryPath()
	}
	engine, err := ort.NewEngine(runtimePath)
	if err != nil {
		return nil, fmt.Errorf("initialize ONNX Runtime from %s: %w", runtimePath, err)
	}
	pipelineVersion, err := PipelineVersion(cfg)
	if err != nil {
		engine.Close()
		return nil, err
	}
	result := &manager{
		pipelineVersion: pipelineVersion,
		engine:          engine,
		teacher16:       cfg.NormalizedEngine() == runtimecfg.VisionEngineTeacher16,
		unifiedIoU:      cfg.DistillIoUThreshold(),
		unifiedMaxDet:   cfg.DistillMaxDet(),
	}
	sessionConfig := detectorSessionConfig{
		intraOpThreads:    cfg.IntraOpThreads,
		executionProvider: cfg.ExecutionProvider,
		deviceID:          cfg.DeviceID,
	}
	for _, spec := range specs {
		modelPath := spec.LocalPath(cfg.ModelDir)
		switch spec.Kind {
		case modelKindYOLO:
			detector, err := newYOLODetector(engine, spec, modelPath, sessionConfig)
			if err != nil {
				_ = result.Close()
				return nil, err
			}
			result.yoloDetectors = append(result.yoloDetectors, detector)
			result.loadedDetectors = append(result.loadedDetectors, spec.Detector)
			if spec.Detector == "distill" {
				result.distill = detector
			}
		case modelKindNudeNet:
			detector, err := newNudeNetDetector(engine, spec, modelPath, sessionConfig)
			if err != nil {
				_ = result.Close()
				return nil, err
			}
			result.nudeNet = detector
			result.loadedDetectors = append(result.loadedDetectors, spec.Detector)
		}
	}
	return result, nil
}

func (m *manager) Enabled() bool { return true }

func (m *manager) PipelineVersion() string { return m.pipelineVersion }

func (m *manager) LoadedDetectors() []string {
	return append([]string(nil), m.loadedDetectors...)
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
	var detections []Detection
	var err error
	if m.distill != nil {
		detections, err = m.distill.detectLetterbox(ctx, img)
	} else {
		detections, err = m.detectTeachers(ctx, img)
	}
	if err != nil {
		return nil, err
	}
	if m.teacher16 {
		detections = unifyTeacherDetections(detections,
			img.Bounds().Dx(), img.Bounds().Dy(), m.unifiedIoU, m.unifiedMaxDet)
	}
	assignSubjectIndexes(detections)
	detections = filterAndSortDetections(detections)
	return detections, nil
}

func (m *manager) detectTeachers(ctx context.Context, img image.Image) ([]Detection, error) {
	var detections []Detection
	// YOLO detectors with the same input size share one resized NCHW tensor.
	// The tensor is read-only and can be passed to each independent session.
	type yoloGroup struct {
		size      int
		detectors []*yoloDetector
	}
	groups := make([]yoloGroup, 0)
	groupIndex := make(map[int]int)
	for _, detector := range m.yoloDetectors {
		size := detector.spec.InputSize
		index, ok := groupIndex[size]
		if !ok {
			index = len(groups)
			groupIndex[size] = index
			groups = append(groups, yoloGroup{size: size})
		}
		groups[index].detectors = append(groups[index].detectors, detector)
	}
	for _, group := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		input, err := prepareYOLOInput(img, group.size)
		if err != nil {
			return nil, err
		}
		for _, detector := range group.detectors {
			if err := ctx.Err(); err != nil {
				input.Close()
				return nil, err
			}
			items, err := detector.detectWithInput(ctx, img, input)
			if err != nil {
				input.Close()
				return nil, err
			}
			detections = append(detections, items...)
		}
		input.Close()
	}
	if m.nudeNet != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		items, err := m.nudeNet.Detect(ctx, img)
		if err != nil {
			return nil, err
		}
		detections = append(detections, items...)
	}
	return detections, nil
}

func (m *manager) Close() error {
	closed := make(map[*yoloDetector]struct{})
	for _, detector := range m.yoloDetectors {
		if _, ok := closed[detector]; ok {
			continue
		}
		closed[detector] = struct{}{}
		detector.Close()
	}
	if m.nudeNet != nil {
		m.nudeNet.Close()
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
