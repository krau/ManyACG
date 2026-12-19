package vision

import (
	"context"
	"fmt"
	"image"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	ort "github.com/getcharzp/onnxruntime_purego"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/ortengine"
)

type manager struct {
	pipelineVersion string
	runtimePath     string
	modelPath       string
	spec            modelSpec
	sessionConfig   detectorSessionConfig
	idleUnload      time.Duration

	mu            sync.Mutex
	cond          *sync.Cond
	closed        bool
	inFlight      int
	unloading     int
	engine        *ort.Engine
	releaseEngine func()
	detector      *yoloDetector
	idleTimer     *time.Timer
}

type detectorSessionConfig struct {
	intraOpThreads    int
	executionProvider string
	deviceID          int
	cpuMemArena       bool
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
	if err := options.SetCPUMemArena(cfg.cpuMemArena); err != nil {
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
	pipelineVersion := pipelineVersionForSpecs(cfg, []modelSpec{spec})
	sessionConfig := detectorSessionConfig{
		intraOpThreads:    cfg.IntraOpThreads,
		executionProvider: cfg.ExecutionProvider,
		deviceID:          cfg.DeviceID,
		cpuMemArena:       cfg.CPUMemArena,
	}
	mgr := &manager{
		pipelineVersion: pipelineVersion,
		runtimePath:     runtimePath,
		modelPath:       path,
		spec:            spec,
		sessionConfig:   sessionConfig,
		idleUnload:      time.Duration(cfg.IdleUnloadSeconds) * time.Second,
	}
	mgr.cond = sync.NewCond(&mgr.mu)
	// If idle unloading is disabled, load the session eagerly as before.
	if mgr.idleUnload == 0 {
		if err := mgr.Warmup(ctx); err != nil {
			return nil, err
		}
	}
	return mgr, nil
}

// Warmup eagerly loads the ONNX Runtime engine and model session.
func (m *manager) Warmup(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrNotEnabled
	}
	if m.detector != nil {
		return nil
	}
	return m.loadLocked()
}

func (m *manager) loadLocked() error {
	engine, releaseEngine, err := ortengine.Acquire(m.runtimePath)
	if err != nil {
		return err
	}
	detector, err := newYOLODetector(engine, m.spec, m.modelPath, m.sessionConfig)
	if err != nil {
		releaseEngine()
		return err
	}
	m.engine = engine
	m.releaseEngine = releaseEngine
	m.detector = detector
	return nil
}

func (m *manager) acquireDetector() (*yoloDetector, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrNotEnabled
	}
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	if m.detector == nil {
		if err := m.loadLocked(); err != nil {
			return nil, err
		}
	}
	m.inFlight++
	return m.detector, nil
}

func (m *manager) releaseDetector() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inFlight > 0 {
		m.inFlight--
	}
	if m.inFlight == 0 {
		if m.cond != nil {
			m.cond.Broadcast()
		}
		if !m.closed && m.idleUnload > 0 && m.detector != nil {
			if m.idleTimer != nil {
				m.idleTimer.Stop()
			}
			m.idleTimer = time.AfterFunc(m.idleUnload, m.unloadIfIdle)
		}
	}
}

func (m *manager) unloadIfIdle() {
	m.mu.Lock()
	if m.closed || m.inFlight > 0 || m.detector == nil {
		m.mu.Unlock()
		return
	}
	detector := m.detector
	releaseEngine := m.releaseEngine
	m.detector = nil
	m.engine = nil
	m.releaseEngine = nil
	m.idleTimer = nil
	m.unloading++
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.unloading--
		if m.unloading == 0 && m.cond != nil {
			m.cond.Broadcast()
		}
		m.mu.Unlock()
	}()

	detector.Close()
	if releaseEngine != nil {
		releaseEngine()
	}
	trimProcessMemory()
}

func (m *manager) Enabled() bool { return true }

func (m *manager) PipelineVersion() string { return m.pipelineVersion }

func (m *manager) LoadedDetectors() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.detector == nil {
		return nil
	}
	return []string{m.detector.spec.Detector}
}

func (m *manager) AvailableProviders() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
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
	detector, err := m.acquireDetector()
	if err != nil {
		return nil, err
	}
	defer m.releaseDetector()

	detections, err := detector.Detect(ctx, img)
	if err != nil {
		return nil, err
	}
	assignSubjectIndexes(detections)
	return filterAndSortDetections(detections), nil
}

func (m *manager) Close() error {
	m.mu.Lock()
	m.closed = true
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	for m.inFlight > 0 || m.unloading > 0 {
		if m.cond == nil {
			break
		}
		m.cond.Wait()
	}
	detector := m.detector
	releaseEngine := m.releaseEngine
	m.detector = nil
	m.engine = nil
	m.releaseEngine = nil
	m.mu.Unlock()

	if detector != nil {
		detector.Close()
	}
	if releaseEngine != nil {
		releaseEngine()
	}
	if detector != nil || releaseEngine != nil {
		trimProcessMemory()
	}
	return nil
}

func assignSubjectIndexes(detections []Detection) {
	people := make([]int, 0, 4)
	for index, detection := range detections {
		if detection.ClassID == 0 { // person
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
		if detections[i].ClassID == 0 {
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
		if detection.Label == "" || detection.Confidence <= 0 {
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
		if a.ClassID != b.ClassID {
			return a.ClassID < b.ClassID
		}
		if a.Confidence != b.Confidence {
			return a.Confidence > b.Confidence
		}
		if a.BBox.X1 != b.BBox.X1 {
			return a.BBox.X1 < b.BBox.X1
		}
		return a.BBox.Y1 < b.BBox.Y1
	})
	return filtered
}
