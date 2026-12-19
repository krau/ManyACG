package imseek

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	ort "github.com/getcharzp/onnxruntime_purego"
	"github.com/krau/ManyACG/internal/infra/ortengine"
)

var ErrClosed = errors.New("imseek: engine closed")

type ONNXConfig struct {
	Model             ModelSpec
	RuntimePath       string
	ExecutionProvider string
	DeviceID          int
	IntraOpThreads    int
	CPUMemArena       bool
	IdleUnloadSeconds uint
}

// ONNXEmbedder runs any standard NCHW image embedding ONNX model with lazy
// loading and optional idle session unloading.
type ONNXEmbedder struct {
	spec          ModelSpec
	modelVersion  string
	runtimePath   string
	provider      string
	deviceID      int
	threads       int
	cpuMemArena   bool
	idleUnload    time.Duration

	mu            sync.Mutex
	cond          *sync.Cond
	closed        bool
	inFlight      int
	unloading     int
	engine        *ort.Engine
	releaseEngine func()
	session       *ort.Session
	idleTimer     *time.Timer

	runMu    sync.Mutex
	canvas   *image.RGBA
	inputBuf []float32
}

func NewONNXEmbedder(ctx context.Context, cfg ONNXConfig) (*ONNXEmbedder, error) {
	spec, err := ResolveModelSpec(cfg.Model)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(spec.ModelPath) == "" {
		return nil, fmt.Errorf("imseek: model_path is required")
	}
	info, err := os.Stat(spec.ModelPath)
	if err != nil {
		return nil, fmt.Errorf("imseek: model unavailable at %s: %w", spec.ModelPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("imseek: model path is not a regular file: %s", spec.ModelPath)
	}
	actualSHA, err := fileSHA256(spec.ModelPath)
	if err != nil {
		return nil, fmt.Errorf("imseek: hash model: %w", err)
	}
	if spec.SHA256 != "" && !strings.EqualFold(spec.SHA256, actualSHA) {
		return nil, fmt.Errorf("imseek: model sha256 mismatch: got %s, want %s", actualSHA, spec.SHA256)
	}

	version := strings.TrimSpace(spec.ModelVersion)
	if version == "" {
		short := actualSHA
		if len(short) > 12 {
			short = short[:12]
		}
		version = fmt.Sprintf("%s:%s", spec.Preset, short)
	}

	runtimePath := strings.TrimSpace(cfg.RuntimePath)
	if runtimePath == "" {
		runtimePath = ort.DefaultLibraryPath()
	}
	threads := cfg.IntraOpThreads
	if threads <= 0 {
		threads = 2
	}

	provider := strings.ToLower(strings.TrimSpace(cfg.ExecutionProvider))
	switch provider {
	case "", "cpu", "cuda":
	default:
		return nil, fmt.Errorf("imseek: unsupported execution provider %q", cfg.ExecutionProvider)
	}

	e := &ONNXEmbedder{
		spec:         spec,
		modelVersion: version,
		runtimePath:  runtimePath,
		provider:     provider,
		deviceID:     cfg.DeviceID,
		threads:      threads,
		cpuMemArena:  cfg.CPUMemArena,
		idleUnload:   time.Duration(cfg.IdleUnloadSeconds) * time.Second,
	}
	e.cond = sync.NewCond(&e.mu)

	// If dim is unknown (e.g., custom model without explicit dim) or idle unload is disabled,
	// load once up front so Dim() is always known before indexing/searching.
	if e.spec.Dim <= 0 || e.idleUnload == 0 {
		if err := e.warmup(ctx); err != nil {
			return nil, err
		}
		if e.idleUnload > 0 {
			e.scheduleIdleUnload()
		}
	}
	return e, nil
}

func (e *ONNXEmbedder) ModelVersion() string { return e.modelVersion }

func (e *ONNXEmbedder) Dim() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.spec.Dim
}

func (e *ONNXEmbedder) warmup(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	if e.session != nil {
		return nil
	}
	return e.loadLocked()
}

func (e *ONNXEmbedder) loadLocked() error {
	engine, releaseEngine, err := ortengine.Acquire(e.runtimePath)
	if err != nil {
		return err
	}
	opts, err := engine.NewSessionOptions()
	if err != nil {
		releaseEngine()
		return err
	}
	defer opts.Close()

	if err := opts.SetIntraOpNumThreads(e.threads); err != nil {
		releaseEngine()
		return err
	}
	if err := opts.SetCPUMemArena(e.cpuMemArena); err != nil {
		releaseEngine()
		return err
	}
	switch e.provider {
	case "", "cpu":
	case "cuda":
		if err := opts.EnableCUDA(map[string]string{
			"device_id":              strconv.Itoa(e.deviceID),
			"arena_extend_strategy":  "kSameAsRequested",
			"cudnn_conv_algo_search": "HEURISTIC",
		}); err != nil {
			releaseEngine()
			return fmt.Errorf("imseek: enable CUDA: %w", err)
		}
	default:
		releaseEngine()
		return fmt.Errorf("imseek: unsupported execution provider %q", e.provider)
	}

	session, err := engine.NewSession(e.spec.ModelPath, opts)
	if err != nil {
		releaseEngine()
		return fmt.Errorf("imseek: load model %s: %w", e.spec.ModelPath, err)
	}
	if len(session.Inputs) == 0 || len(session.Outputs) == 0 {
		session.Close()
		releaseEngine()
		return fmt.Errorf("imseek: model %s has no inputs or outputs", e.spec.ModelPath)
	}
	if e.spec.Dim <= 0 {
		outShape := session.Outputs[0].Shape
		if len(outShape) >= 2 && outShape[len(outShape)-1] > 0 {
			e.spec.Dim = int(outShape[len(outShape)-1])
		}
	}
	e.engine = engine
	e.releaseEngine = releaseEngine
	e.session = session
	return nil
}

func (e *ONNXEmbedder) acquireSession() (*ort.Session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	if e.idleTimer != nil {
		e.idleTimer.Stop()
		e.idleTimer = nil
	}
	if e.session == nil {
		if err := e.loadLocked(); err != nil {
			return nil, err
		}
	}
	e.inFlight++
	return e.session, nil
}

func (e *ONNXEmbedder) releaseSession() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inFlight > 0 {
		e.inFlight--
	}
	if e.inFlight == 0 {
		e.cond.Broadcast()
		if !e.closed && e.idleUnload > 0 && e.session != nil {
			if e.idleTimer != nil {
				e.idleTimer.Stop()
			}
			e.idleTimer = time.AfterFunc(e.idleUnload, e.unloadIfIdle)
		}
	}
}

func (e *ONNXEmbedder) scheduleIdleUnload() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inFlight == 0 && !e.closed && e.idleUnload > 0 && e.session != nil {
		if e.idleTimer != nil {
			e.idleTimer.Stop()
		}
		e.idleTimer = time.AfterFunc(e.idleUnload, e.unloadIfIdle)
	}
}

func (e *ONNXEmbedder) unloadIfIdle() {
	e.mu.Lock()
	if e.closed || e.inFlight > 0 || e.session == nil {
		e.mu.Unlock()
		return
	}
	sess := e.session
	releaseEngine := e.releaseEngine
	e.session = nil
	e.engine = nil
	e.releaseEngine = nil
	e.idleTimer = nil
	e.unloading++
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		e.unloading--
		if e.unloading == 0 {
			e.cond.Broadcast()
		}
		e.mu.Unlock()
	}()

	e.runMu.Lock()
	sess.Close()
	if releaseEngine != nil {
		releaseEngine()
	}
	e.canvas = nil
	e.inputBuf = nil
	e.runMu.Unlock()
	trimProcessMemory()
}

func (e *ONNXEmbedder) Embed(ctx context.Context, img image.Image) ([]float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if img == nil || img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		return nil, fmt.Errorf("imseek: invalid input image")
	}
	sess, err := e.acquireSession()
	if err != nil {
		return nil, err
	}
	defer e.releaseSession()

	e.runMu.Lock()
	defer e.runMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	size := e.spec.InputSize
	if e.canvas == nil || e.canvas.Bounds().Dx() != size || e.canvas.Bounds().Dy() != size {
		e.canvas = image.NewRGBA(image.Rect(0, 0, size, size))
	}
	if len(e.inputBuf) != 3*size*size {
		e.inputBuf = make([]float32, 3*size*size)
	}
	fillResizedNCHW(img, size, e.spec.Mean, e.spec.Std, e.canvas, e.inputBuf)

	input, err := ort.NewTensor([]int64{1, 3, int64(size), int64(size)}, e.inputBuf)
	if err != nil {
		return nil, err
	}
	defer input.Close()

	outputs, err := sess.Run(map[string]*ort.Value{sess.Inputs[0].Name: input})
	if err != nil {
		return nil, fmt.Errorf("imseek: onnx run: %w", err)
	}
	defer func() {
		for _, v := range outputs {
			v.Close()
		}
	}()

	outVal := outputs[sess.Outputs[0].Name]
	if outVal == nil {
		return nil, fmt.Errorf("imseek: missing output %q", sess.Outputs[0].Name)
	}
	shape, err := outVal.GetShape()
	if err != nil {
		return nil, err
	}
	raw, err := ort.GetTensorData[float32](outVal)
	if err != nil {
		return nil, err
	}
	expectedDim := e.Dim()
	vec, err := decodeEmbedding(raw, shape, e.spec.Pooling, expectedDim)
	if err != nil {
		return nil, err
	}
	if expectedDim <= 0 {
		e.mu.Lock()
		e.spec.Dim = len(vec)
		e.mu.Unlock()
	}
	return vec, nil
}

func (e *ONNXEmbedder) Close() error {
	e.mu.Lock()
	e.closed = true
	if e.idleTimer != nil {
		e.idleTimer.Stop()
		e.idleTimer = nil
	}
	for e.inFlight > 0 || e.unloading > 0 {
		e.cond.Wait()
	}
	sess := e.session
	releaseEngine := e.releaseEngine
	e.session = nil
	e.engine = nil
	e.releaseEngine = nil
	e.mu.Unlock()

	e.runMu.Lock()
	if sess != nil {
		sess.Close()
	}
	if releaseEngine != nil {
		releaseEngine()
	}
	e.canvas = nil
	e.inputBuf = nil
	e.runMu.Unlock()

	if sess != nil || releaseEngine != nil {
		trimProcessMemory()
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
