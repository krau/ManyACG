package cmd

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	_ "github.com/gen2brain/avif"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/vision"
	"github.com/spf13/cobra"
	_ "golang.org/x/image/webp"
)

const visionExportSchemaVersion = "manyacg-vision-distill-v1"

type visionExportOptions struct {
	imagesRoot        string
	manifestPath      string
	outputPath        string
	annotateDir       string
	runtimePath       string
	modelDir          string
	executionProvider string
	decodeWorkers     int
	inferenceWorkers  int
	bufferSize        int
	deviceID          int
	intraOpThreads    int
	limit             int
	annotateLimit     int
	maxSourcePixels   uint64
	confidence        float64
	flushInterval     time.Duration
	progressInterval  time.Duration
	resume            bool
	requireGPU        bool
	allowCPU          bool
	logEveryError     bool
	quietProgress     bool
}

type visionExportManifestRecord struct {
	File    string                      `json:"file"`
	Picture visionExportPictureMetadata `json:"picture"`
	Artwork visionExportArtworkMetadata `json:"artwork"`
	Artist  visionExportArtistMetadata  `json:"artist"`
	Tags    []string                    `json:"tags"`
}

type visionExportDatabaseMetadata struct {
	Matched bool                        `json:"matched"`
	Picture visionExportPictureMetadata `json:"picture"`
	Artwork visionExportArtworkMetadata `json:"artwork"`
	Artist  visionExportArtistMetadata  `json:"artist"`
	Tags    []string                    `json:"tags"`
}

type visionExportPictureMetadata struct {
	ID          string `json:"id"`
	ArtworkID   string `json:"artwork_id"`
	OrderIndex  uint   `json:"order_index"`
	Thumbnail   string `json:"thumbnail"`
	Original    string `json:"original"`
	RegularPath string `json:"regular_path"`
	RegularMIME string `json:"regular_mime"`
	Width       uint   `json:"width"`
	Height      uint   `json:"height"`
	PHash       string `json:"phash"`
	ThumbHash   string `json:"thumb_hash"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type visionExportArtworkMetadata struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	SourceType  string `json:"source_type"`
	SourceURL   string `json:"source_url"`
	R18         bool   `json:"r18"`
	LikeCount   uint64 `json:"like_count"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type visionExportArtistMetadata struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	UID      string `json:"uid"`
	Username string `json:"username"`
}

type visionExportImageMetadata struct {
	Path                    string  `json:"path"`
	FileName                string  `json:"file_name"`
	Format                  string  `json:"format"`
	Width                   int     `json:"width"`
	Height                  int     `json:"height"`
	SizeBytes               int64   `json:"size_bytes"`
	SHA256                  string  `json:"sha256"`
	CompressedBytesPerPixel float64 `json:"compressed_bytes_per_pixel"`
}

type visionExportModelMetadata struct {
	Detector     string   `json:"detector"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Kind         string   `json:"kind"`
	License      string   `json:"license"`
	Labels       []string `json:"labels"`
	InputSize    int      `json:"input_size"`
	Threshold    float64  `json:"threshold"`
	IoUThreshold float64  `json:"iou_threshold"`
	SHA256       string   `json:"sha256"`
}

type visionExportDetectorResult struct {
	Detector       string                    `json:"detector"`
	Model          visionExportModelMetadata `json:"model"`
	Detected       bool                      `json:"detected"`
	DetectionCount int                       `json:"detection_count"`
	Detections     []visionExportDetection   `json:"detections"`
}

type visionExportPixelRect struct {
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
	X2 float64 `json:"x2"`
	Y2 float64 `json:"y2"`
}

type visionExportDetection struct {
	Detector     string                `json:"detector"`
	Model        string                `json:"model"`
	ClassID      int                   `json:"class_id"`
	Label        string                `json:"label"`
	Kind         string                `json:"kind"`
	DisplayName  string                `json:"display_name"`
	Side         string                `json:"side"`
	Exposure     string                `json:"exposure"`
	SubjectIndex int                   `json:"subject_index"`
	Confidence   float64               `json:"confidence"`
	BBox         vision.Rect           `json:"bbox"`
	BBoxPixels   visionExportPixelRect `json:"bbox_pixels"`
	AreaRatio    float64               `json:"area_ratio"`
	Attributes   map[string]any        `json:"attributes"`
}

type visionExportCounts struct {
	Total           int            `json:"total"`
	SubjectCount    int            `json:"subject_count"`
	UnassignedCount int            `json:"unassigned_count"`
	ByDetector      map[string]int `json:"by_detector"`
	ByKind          map[string]int `json:"by_kind"`
	ByLabel         map[string]int `json:"by_label"`
	ByDetectorLabel map[string]int `json:"by_detector_label"`
}

type visionExportInferenceMetadata struct {
	PipelineVersion   string                      `json:"pipeline_version"`
	ExecutionProvider string                      `json:"execution_provider"`
	DeviceID          int                         `json:"device_id"`
	Confidence        float64                     `json:"confidence_threshold"`
	Providers         []string                    `json:"providers"`
	Detectors         []string                    `json:"detectors"`
	Models            []visionExportModelMetadata `json:"models"`
	DecodeMillis      float64                     `json:"decode_ms"`
	InferenceMillis   float64                     `json:"inference_ms"`
	RecordMillis      float64                     `json:"record_ms"`
}

type visionExportPredictionRecord struct {
	SchemaVersion string                                `json:"schema_version"`
	RecordKey     string                                `json:"record_key"`
	File          string                                `json:"file"`
	FileName      string                                `json:"file_name"`
	FileSHA256    string                                `json:"file_sha256"`
	FileSize      int64                                 `json:"file_size_bytes"`
	ImageWidth    int                                   `json:"image_width"`
	ImageHeight   int                                   `json:"image_height"`
	ImageFormat   string                                `json:"image_format"`
	Image         visionExportImageMetadata             `json:"image"`
	Database      visionExportDatabaseMetadata          `json:"database"`
	Inference     visionExportInferenceMetadata         `json:"inference"`
	Detectors     map[string]visionExportDetectorResult `json:"detectors"`
	Detections    []visionExportDetection               `json:"detections"`
	Counts        visionExportCounts                    `json:"counts"`
	Errors        []string                              `json:"errors"`
}

type visionExportDecodedJob struct {
	manifest     visionExportManifestRecord
	absolutePath string
	image        image.Image
	format       string
	sizeBytes    int64
	sha256       string
	decodeMillis float64
}

type visionExportStats struct {
	scheduled        atomic.Int64
	decodeAttempts   atomic.Int64
	decoded          atomic.Int64
	inferenceStarted atomic.Int64
	written          atomic.Int64
	failed           atomic.Int64
	skippedResume    atomic.Int64
	skippedDuplicate atomic.Int64
	noObjects        atomic.Int64
	detections       atomic.Int64
	bytesDecoded     atomic.Int64
	decodeNanos      atomic.Int64
	inferenceNanos   atomic.Int64
}

type visionExportStatsSnapshot struct {
	Scheduled        int64
	DecodeAttempts   int64
	Decoded          int64
	InferenceStarted int64
	Written          int64
	Failed           int64
	SkippedResume    int64
	SkippedDuplicate int64
	NoObjects        int64
	Detections       int64
	BytesDecoded     int64
	DecodeNanos      int64
	InferenceNanos   int64
}

func (s *visionExportStats) snapshot() visionExportStatsSnapshot {
	return visionExportStatsSnapshot{
		Scheduled:        s.scheduled.Load(),
		DecodeAttempts:   s.decodeAttempts.Load(),
		Decoded:          s.decoded.Load(),
		InferenceStarted: s.inferenceStarted.Load(),
		Written:          s.written.Load(),
		Failed:           s.failed.Load(),
		SkippedResume:    s.skippedResume.Load(),
		SkippedDuplicate: s.skippedDuplicate.Load(),
		NoObjects:        s.noObjects.Load(),
		Detections:       s.detections.Load(),
		BytesDecoded:     s.bytesDecoded.Load(),
		DecodeNanos:      s.decodeNanos.Load(),
		InferenceNanos:   s.inferenceNanos.Load(),
	}
}

var visionExportCmdOptions visionExportOptions

var visionExportCmd = &cobra.Command{
	Use:   "export",
	Short: "Export raw object detections for model distillation",
	Long: "Run all object detectors over a regular-image manifest and append one stable JSONL " +
		"record per image. Existing records are skipped by file path or SHA-256.",
	RunE: runVisionExport,
}

func init() {
	visionCmd.AddCommand(visionExportCmd)
	flags := visionExportCmd.Flags()
	flags.StringVar(&visionExportCmdOptions.imagesRoot, "images-root", "", "root containing archive-relative image paths")
	flags.StringVar(&visionExportCmdOptions.manifestPath, "manifest", "", "JSONL metadata manifest; empty scans images-root")
	flags.StringVar(&visionExportCmdOptions.outputPath, "output", "", "append-only predictions.jsonl path")
	flags.StringVar(&visionExportCmdOptions.annotateDir, "annotate-dir", "", "optional directory for annotated sample PNGs")
	flags.StringVar(&visionExportCmdOptions.runtimePath, "runtime-path", "", "ONNX Runtime shared library")
	flags.StringVar(&visionExportCmdOptions.modelDir, "model-dir", "", "object model root directory")
	flags.StringVar(&visionExportCmdOptions.executionProvider, "execution-provider", "cuda", "cpu or cuda")
	flags.IntVar(&visionExportCmdOptions.decodeWorkers, "decode-workers", 6, "concurrent file read/decode workers")
	flags.IntVar(&visionExportCmdOptions.inferenceWorkers, "workers", 2, "concurrent inference workers")
	flags.IntVar(&visionExportCmdOptions.bufferSize, "buffer", 32, "producer/consumer channel buffer")
	flags.IntVar(&visionExportCmdOptions.deviceID, "device-id", 0, "ONNX Runtime device id")
	flags.IntVar(&visionExportCmdOptions.intraOpThreads, "intra-op-threads", 1, "ONNX Runtime intra-op threads")
	flags.IntVar(&visionExportCmdOptions.limit, "limit", 0, "maximum new images to process, 0 means all")
	flags.IntVar(&visionExportCmdOptions.annotateLimit, "annotate-limit", 0, "maximum annotated images, 0 means none")
	flags.Uint64Var(&visionExportCmdOptions.maxSourcePixels, "max-source-pixels", 50_000_000, "skip images above this pixel count")
	flags.Float64Var(&visionExportCmdOptions.confidence, "confidence", 0.25, "confidence threshold for every detector")
	flags.DurationVar(&visionExportCmdOptions.flushInterval, "flush-interval", 5*time.Second, "fsync interval")
	flags.DurationVar(&visionExportCmdOptions.progressInterval, "progress-interval", 10*time.Second, "progress report interval")
	flags.BoolVar(&visionExportCmdOptions.resume, "resume", true, "skip records already present in output")
	flags.BoolVar(&visionExportCmdOptions.requireGPU, "require-gpu", true, "fail unless CUDAExecutionProvider is available")
	flags.BoolVar(&visionExportCmdOptions.allowCPU, "allow-cpu", false, "allow explicit CPU inference")
	flags.BoolVar(&visionExportCmdOptions.logEveryError, "log-each-error", true, "log every image error")
	flags.BoolVar(&visionExportCmdOptions.quietProgress, "quiet-progress", false, "disable periodic progress lines")
}

func runVisionExport(cmd *cobra.Command, _ []string) error {
	opts := visionExportCmdOptions
	if opts.imagesRoot == "" || opts.outputPath == "" {
		return fmt.Errorf("--images-root and --output are required")
	}
	if opts.decodeWorkers < 1 || opts.decodeWorkers > 32 {
		return fmt.Errorf("--decode-workers must be between 1 and 32")
	}
	if opts.inferenceWorkers < 1 || opts.inferenceWorkers > 8 {
		return fmt.Errorf("--workers must be between 1 and 8")
	}
	if opts.bufferSize < 1 {
		return fmt.Errorf("--buffer must be greater than zero")
	}
	if opts.confidence <= 0 || opts.confidence > 1 {
		return fmt.Errorf("--confidence must be in (0, 1]")
	}
	if opts.executionProvider == "cpu" && !opts.allowCPU {
		return fmt.Errorf("CPU inference requested without --allow-cpu")
	}
	if opts.requireGPU && opts.executionProvider != "cuda" {
		return fmt.Errorf("--require-gpu needs --execution-provider=cuda")
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, detectors, err := visionExportConfig(opts)
	if err != nil {
		return err
	}
	models, err := vision.Models(cfg)
	if err != nil {
		return err
	}
	modelByDetector, modelList, err := buildVisionExportModels(models)
	if err != nil {
		return err
	}

	engine, err := vision.Init(ctx, cfg)
	if err != nil {
		return err
	}
	defer engine.Close()

	providers := availableVisionProviders(engine)
	loaded := loadedVisionDetectors(engine)
	if !sameStringSet(loaded, detectors) {
		return fmt.Errorf("loaded detectors %v do not match requested %v", loaded, detectors)
	}
	if opts.requireGPU && !containsString(providers, "CUDAExecutionProvider") {
		return fmt.Errorf("CUDAExecutionProvider is unavailable (providers=%v); refusing silent CPU fallback", providers)
	}
	if opts.executionProvider == "cuda" && !containsString(providers, "CUDAExecutionProvider") {
		return fmt.Errorf("CUDAExecutionProvider is unavailable (providers=%v)", providers)
	}
	if opts.executionProvider == "cpu" {
		fmt.Fprintln(cmd.ErrOrStderr(), "WARNING: explicit CPU inference selected")
	}

	manifest, err := loadVisionExportManifest(opts)
	if err != nil {
		return err
	}
	if len(manifest) == 0 {
		return fmt.Errorf("no regular images found")
	}

	var resumeState visionExportResumeState
	if opts.resume {
		resumeState, err = loadVisionExportResume(opts.outputPath, cmd.ErrOrStderr())
		if err != nil {
			return err
		}
	}
	if opts.annotateDir != "" && opts.annotateLimit > 0 {
		if err := os.MkdirAll(opts.annotateDir, 0o755); err != nil {
			return fmt.Errorf("create annotation directory: %w", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(opts.outputPath), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	output, err := os.OpenFile(opts.outputPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open output: %w", err)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "models=%d detectors=%v providers=%v\n", len(modelList), detectors, providers)
	fmt.Fprintf(cmd.OutOrStdout(), "manifest=%d resume_records=%d output=%s\n",
		len(manifest), resumeState.records, opts.outputPath)
	progressTotal := len(manifest)
	if opts.limit > 0 && opts.limit < progressTotal {
		progressTotal = opts.limit
	}

	stats := &visionExportStats{}
	manifestCh := make(chan visionExportManifestRecord, opts.bufferSize)
	decodeCh := make(chan visionExportDecodedJob, opts.bufferSize)
	recordCh := make(chan *visionExportPredictionRecord, opts.bufferSize)
	seenSHA := resumeState.sha256
	var seenMu sync.Mutex
	var annotateRemaining atomic.Int64
	if opts.annotateDir != "" {
		annotateRemaining.Store(int64(opts.annotateLimit))
	}

	startedAt := time.Now()
	progressDone := make(chan struct{})
	go func() {
		defer close(progressDone)
		if opts.quietProgress || opts.progressInterval <= 0 {
			return
		}
		ticker := time.NewTicker(opts.progressInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				writeVisionExportProgress(cmd.OutOrStdout(), stats.snapshot(), progressTotal, startedAt)
			}
		}
	}()

	producerDone := make(chan struct{})
	go func() {
		defer close(producerDone)
		defer close(manifestCh)
		scheduled := 0
		for _, item := range manifest {
			if ctx.Err() != nil {
				return
			}
			if _, ok := resumeState.files[item.File]; ok {
				stats.skippedResume.Add(1)
				continue
			}
			if opts.limit > 0 && scheduled >= opts.limit {
				return
			}
			select {
			case manifestCh <- item:
				scheduled++
				stats.scheduled.Add(1)
			case <-ctx.Done():
				return
			}
		}
	}()

	var decodeWG sync.WaitGroup
	for worker := 0; worker < opts.decodeWorkers; worker++ {
		decodeWG.Add(1)
		go func() {
			defer decodeWG.Done()
			for item := range manifestCh {
				if ctx.Err() != nil {
					continue
				}
				job, err := decodeVisionExportJob(item, opts, stats)
				if err != nil {
					stats.failed.Add(1)
					logVisionExportError(cmd.ErrOrStderr(), opts, "decode", item.File, err)
					continue
				}
				seenMu.Lock()
				_, duplicate := seenSHA[job.sha256]
				if !duplicate {
					seenSHA[job.sha256] = struct{}{}
				}
				seenMu.Unlock()
				if duplicate {
					stats.skippedDuplicate.Add(1)
					continue
				}
				select {
				case decodeCh <- job:
				case <-ctx.Done():
				}
			}
		}()
	}
	decodeDone := make(chan struct{})
	go func() {
		defer close(decodeDone)
		decodeWG.Wait()
		close(decodeCh)
	}()

	var inferenceWG sync.WaitGroup
	for worker := 0; worker < opts.inferenceWorkers; worker++ {
		inferenceWG.Add(1)
		go func() {
			defer inferenceWG.Done()
			for job := range decodeCh {
				if ctx.Err() != nil {
					continue
				}
				stats.inferenceStarted.Add(1)
				record, err := analyzeVisionExportJob(ctx, job, engine, opts, modelByDetector,
					modelList, detectors, providers)
				if err != nil {
					stats.failed.Add(1)
					logVisionExportError(cmd.ErrOrStderr(), opts, "inference", job.manifest.File, err)
					continue
				}
				stats.inferenceNanos.Add(int64(time.Duration(record.Inference.InferenceMillis * float64(time.Millisecond))))
				stats.detections.Add(int64(record.Counts.Total))
				if record.Counts.Total == 0 {
					stats.noObjects.Add(1)
				}
				if opts.annotateDir != "" {
					if remaining := annotateRemaining.Add(-1); remaining >= 0 {
						if err := writeVisionExportAnnotation(job, record, opts.annotateDir); err != nil {
							logVisionExportError(cmd.ErrOrStderr(), opts, "annotate", job.manifest.File, err)
						}
					} else {
						annotateRemaining.Add(1)
					}
				}
				recordCh <- record
			}
		}()
	}
	inferenceDone := make(chan struct{})
	go func() {
		defer close(inferenceDone)
		inferenceWG.Wait()
		close(recordCh)
	}()

	writerErr := writeVisionExportRecords(recordCh, output, opts, stats, cmd.ErrOrStderr())
	<-inferenceDone
	<-decodeDone
	<-producerDone
	interrupted := ctx.Err() != nil
	stop()
	<-progressDone

	closeErr := output.Close()
	if writerErr != nil {
		return writerErr
	}
	if closeErr != nil {
		return fmt.Errorf("close output: %w", closeErr)
	}

	snapshot := stats.snapshot()
	elapsed := time.Since(startedAt)
	fmt.Fprintf(cmd.OutOrStdout(),
		"done written=%d failed=%d no_objects=%d detections=%d skipped_resume=%d skipped_duplicate=%d elapsed=%s rate=%.2f img/s\n",
		snapshot.Written, snapshot.Failed, snapshot.NoObjects, snapshot.Detections,
		snapshot.SkippedResume, snapshot.SkippedDuplicate, elapsed.Round(time.Millisecond),
		throughput(snapshot.Written, elapsed),
	)
	if snapshot.Decoded > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "average decode=%.2fms",
			float64(snapshot.DecodeNanos)/float64(snapshot.Decoded)/float64(time.Millisecond))
		if snapshot.Written > 0 {
			fmt.Fprintf(cmd.OutOrStdout(), " inference=%.2fms",
				float64(snapshot.InferenceNanos)/float64(snapshot.Written)/float64(time.Millisecond))
		}
		fmt.Fprintln(cmd.OutOrStdout())
	}
	if interrupted {
		fmt.Fprintln(cmd.ErrOrStderr(), "interrupted; completed records were flushed")
	}
	return nil
}

func visionExportConfig(opts visionExportOptions) (runtimecfg.VisionConfig, []string, error) {
	cfg := runtimecfg.Get().Vision
	cfg.Enable = true
	// The export tool always emits raw legacy labels, regardless of the main
	// service engine.
	cfg.Engine = runtimecfg.VisionEngineLegacy
	cfg.Detectors = runtimecfg.VisionDetectorNames()
	cfg.Workers = opts.inferenceWorkers
	cfg.IntraOpThreads = opts.intraOpThreads
	cfg.RescanInterval = 600
	cfg.MaxAttempts = 5
	cfg.TimeoutSeconds = 120
	cfg.EnqueueBatchSize = 200
	cfg.AutoDownload = false
	if opts.runtimePath != "" {
		cfg.RuntimePath = opts.runtimePath
	}
	if opts.modelDir != "" {
		cfg.ModelDir = opts.modelDir
	}
	if cfg.ModelDir == "" {
		return runtimecfg.VisionConfig{}, nil, fmt.Errorf("--model-dir is required when vision.model_dir is unset")
	}
	cfg.ExecutionProvider = strings.ToLower(strings.TrimSpace(opts.executionProvider))
	cfg.DeviceID = opts.deviceID
	if cfg.IntraOpThreads <= 0 {
		cfg.IntraOpThreads = 1
	}
	if cfg.Overrides == nil {
		cfg.Overrides = make(map[string]runtimecfg.VisionModelOverride)
	} else {
		copied := make(map[string]runtimecfg.VisionModelOverride, len(cfg.Overrides))
		for detector, override := range cfg.Overrides {
			copied[detector] = override
		}
		cfg.Overrides = copied
	}
	for _, detector := range cfg.Detectors {
		override := cfg.Overrides[detector]
		override.Threshold = opts.confidence
		cfg.Overrides[detector] = override
	}
	if err := cfg.Validate(); err != nil {
		return runtimecfg.VisionConfig{}, nil, err
	}
	return cfg, append([]string(nil), cfg.Detectors...), nil
}

func buildVisionExportModels(models []vision.ModelInfo) (
	map[string]visionExportModelMetadata,
	[]visionExportModelMetadata,
	error,
) {
	byDetector := make(map[string]visionExportModelMetadata, len(models))
	result := make([]visionExportModelMetadata, 0, len(models))
	for _, model := range models {
		item := visionExportModelMetadata{
			Detector:     model.Detector,
			Name:         model.Name,
			Version:      model.Version,
			Kind:         model.Kind,
			License:      model.License,
			Labels:       append([]string(nil), model.Labels...),
			InputSize:    model.InputSize,
			Threshold:    model.Threshold,
			IoUThreshold: model.IoUThreshold,
			SHA256:       model.SHA256,
		}
		if _, exists := byDetector[item.Detector]; exists {
			return nil, nil, fmt.Errorf("duplicate detector model %q", item.Detector)
		}
		byDetector[item.Detector] = item
		result = append(result, item)
	}
	return byDetector, result, nil
}

func availableVisionProviders(engine vision.Engine) []string {
	if provider, ok := engine.(interface{ AvailableProviders() []string }); ok {
		return provider.AvailableProviders()
	}
	return nil
}

func loadedVisionDetectors(engine vision.Engine) []string {
	if detectors, ok := engine.(interface{ LoadedDetectors() []string }); ok {
		return detectors.LoadedDetectors()
	}
	return nil
}

func loadVisionExportManifest(opts visionExportOptions) ([]visionExportManifestRecord, error) {
	if opts.manifestPath != "" {
		return readVisionExportManifest(opts.manifestPath)
	}
	return scanVisionExportDirectory(opts.imagesRoot)
}

func readVisionExportManifest(path string) ([]visionExportManifestRecord, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open manifest: %w", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	result := make([]visionExportManifestRecord, 0, 40_000)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var item visionExportManifestRecord
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("manifest line %d: %w", lineNumber, err)
		}
		item.File = filepath.ToSlash(strings.TrimSpace(item.File))
		if err := validateVisionExportRelativePath(item.File); err != nil {
			return nil, fmt.Errorf("manifest line %d: %w", lineNumber, err)
		}
		if !isVisionRegularImage(item.File) {
			return nil, fmt.Errorf("manifest line %d: not a regular image: %s", lineNumber, item.File)
		}
		item.Tags = nonNilStrings(item.Tags)
		result = append(result, item)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	return result, nil
}

func scanVisionExportDirectory(root string) ([]visionExportManifestRecord, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	result := make([]visionExportManifestRecord, 0, 40_000)
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch strings.ToLower(entry.Name()) {
			case "thumb", "thumbs", "cache", "imgcache":
				return filepath.SkipDir
			}
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if !isVisionRegularImage(relative) {
			return nil
		}
		result = append(result, visionExportManifestRecord{
			File: relative,
			Picture: visionExportPictureMetadata{
				RegularPath: relative,
			},
			Tags: []string{},
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(result, func(i, j int) bool { return result[i].File < result[j].File })
	return result, nil
}

func validateVisionExportRelativePath(path string) error {
	if path == "" {
		return fmt.Errorf("image file is empty")
	}
	if filepath.IsAbs(path) {
		return fmt.Errorf("image file must be relative: %s", path)
	}
	cleaned := filepath.Clean(filepath.FromSlash(path))
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return fmt.Errorf("image file escapes root: %s", path)
	}
	return nil
}

func isVisionRegularImage(path string) bool {
	lower := strings.ToLower(filepath.ToSlash(path))
	if strings.Contains(lower, "/thumb/") || strings.Contains(lower, "_thumb.") {
		return false
	}
	for _, suffix := range []string{
		"_regular.webp", "_regular.avif", "_regular.jpg", "_regular.jpeg", "_regular.png",
	} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

func decodeVisionExportJob(item visionExportManifestRecord, opts visionExportOptions,
	stats *visionExportStats,
) (visionExportDecodedJob, error) {
	startedAt := time.Now()
	stats.decodeAttempts.Add(1)
	absolutePath := filepath.Join(opts.imagesRoot, filepath.FromSlash(item.File))
	info, err := os.Stat(absolutePath)
	if err != nil {
		return visionExportDecodedJob{}, err
	}
	if !info.Mode().IsRegular() {
		return visionExportDecodedJob{}, fmt.Errorf("not a regular file")
	}
	file, err := os.Open(absolutePath)
	if err != nil {
		return visionExportDecodedJob{}, err
	}
	defer file.Close()

	imageConfig, _, err := image.DecodeConfig(file)
	if err != nil {
		return visionExportDecodedJob{}, fmt.Errorf("decode config: %w", err)
	}
	if imageConfig.Width <= 0 || imageConfig.Height <= 0 {
		return visionExportDecodedJob{}, fmt.Errorf("invalid image dimensions %dx%d", imageConfig.Width, imageConfig.Height)
	}
	if opts.maxSourcePixels > 0 &&
		uint64(imageConfig.Width)*uint64(imageConfig.Height) > opts.maxSourcePixels {
		return visionExportDecodedJob{}, fmt.Errorf("image is too large: %dx%d", imageConfig.Width, imageConfig.Height)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return visionExportDecodedJob{}, err
	}
	hash := sha256.New()
	reader := io.TeeReader(file, hash)
	img, format, err := image.Decode(reader)
	if err != nil {
		return visionExportDecodedJob{}, fmt.Errorf("decode image: %w", err)
	}
	if _, err := io.Copy(io.Discard, reader); err != nil {
		return visionExportDecodedJob{}, fmt.Errorf("hash image: %w", err)
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	decodeDuration := time.Since(startedAt)
	stats.decoded.Add(1)
	stats.bytesDecoded.Add(info.Size())
	stats.decodeNanos.Add(int64(decodeDuration))
	return visionExportDecodedJob{
		manifest:     item,
		absolutePath: absolutePath,
		image:        img,
		format:       format,
		sizeBytes:    info.Size(),
		sha256:       sum,
		decodeMillis: durationMillis(decodeDuration),
	}, nil
}

func analyzeVisionExportJob(ctx context.Context, job visionExportDecodedJob, engine vision.Engine,
	opts visionExportOptions, models map[string]visionExportModelMetadata,
	modelList []visionExportModelMetadata, detectors, providers []string,
) (record *visionExportPredictionRecord, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("panic during inference: %v", recovered)
		}
	}()
	startedAt := time.Now()
	detections, err := engine.Analyze(ctx, job.image)
	if err != nil {
		return nil, err
	}
	inferenceDuration := time.Since(startedAt)
	bounds := job.image.Bounds()
	width, height := bounds.Dx(), bounds.Dy()

	detectorResults := make(map[string]visionExportDetectorResult, len(detectors))
	counts := visionExportCounts{
		ByDetector:      make(map[string]int, len(detectors)),
		ByKind:          make(map[string]int),
		ByLabel:         make(map[string]int),
		ByDetectorLabel: make(map[string]int),
	}
	for _, detector := range detectors {
		model := models[detector]
		detectorResults[detector] = visionExportDetectorResult{
			Detector:   detector,
			Model:      model,
			Detections: []visionExportDetection{},
		}
		counts.ByDetector[detector] = 0
	}
	flat := make([]visionExportDetection, 0, len(detections))
	subjects := make(map[int]struct{})
	for _, detection := range detections {
		model, ok := models[detection.Detector]
		if !ok {
			return nil, fmt.Errorf("detector %q returned a result without model metadata", detection.Detector)
		}
		attributes := detection.Attributes
		if attributes == nil {
			attributes = map[string]any{}
		}
		item := visionExportDetection{
			Detector:     detection.Detector,
			Model:        detection.Model,
			ClassID:      labelClassID(model.Labels, detection.Label),
			Label:        detection.Label,
			Kind:         detection.Kind,
			DisplayName:  detection.DisplayName,
			Side:         detection.Side,
			Exposure:     detection.Exposure,
			SubjectIndex: detection.SubjectIndex,
			Confidence:   detection.Confidence,
			BBox:         detection.BBox,
			BBoxPixels: visionExportPixelRect{
				X1: roundCoordinate(detection.BBox.X1 * float64(width)),
				Y1: roundCoordinate(detection.BBox.Y1 * float64(height)),
				X2: roundCoordinate(detection.BBox.X2 * float64(width)),
				Y2: roundCoordinate(detection.BBox.Y2 * float64(height)),
			},
			AreaRatio: (detection.BBox.X2 - detection.BBox.X1) *
				(detection.BBox.Y2 - detection.BBox.Y1),
			Attributes: attributes,
		}
		flat = append(flat, item)
		group := detectorResults[detection.Detector]
		group.Detections = append(group.Detections, item)
		group.Detected = true
		group.DetectionCount++
		detectorResults[detection.Detector] = group
		counts.ByDetector[detection.Detector]++
		counts.ByKind[detection.Kind]++
		counts.ByLabel[detection.Label]++
		counts.ByDetectorLabel[detection.Detector+"|"+detection.Label]++
		if detection.SubjectIndex >= 0 {
			subjects[detection.SubjectIndex] = struct{}{}
		} else {
			counts.UnassignedCount++
		}
	}
	counts.Total = len(flat)
	counts.SubjectCount = len(subjects)
	fileSHA := job.sha256
	return &visionExportPredictionRecord{
		SchemaVersion: visionExportSchemaVersion,
		RecordKey:     fileSHA,
		File:          job.manifest.File,
		FileName:      filepath.Base(job.manifest.File),
		FileSHA256:    fileSHA,
		FileSize:      job.sizeBytes,
		ImageWidth:    width,
		ImageHeight:   height,
		ImageFormat:   job.format,
		Image: visionExportImageMetadata{
			Path:                    job.manifest.File,
			FileName:                filepath.Base(job.manifest.File),
			Format:                  job.format,
			Width:                   width,
			Height:                  height,
			SizeBytes:               job.sizeBytes,
			SHA256:                  fileSHA,
			CompressedBytesPerPixel: float64(job.sizeBytes) / float64(width*height),
		},
		Database: visionExportDatabaseMetadata{
			Matched: job.manifest.Picture.ID != "",
			Picture: job.manifest.Picture,
			Artwork: job.manifest.Artwork,
			Artist:  job.manifest.Artist,
			Tags:    nonNilStrings(job.manifest.Tags),
		},
		Inference: visionExportInferenceMetadata{
			PipelineVersion:   engine.PipelineVersion(),
			ExecutionProvider: opts.executionProvider,
			DeviceID:          opts.deviceID,
			Confidence:        opts.confidence,
			Providers:         append([]string(nil), providers...),
			Detectors:         append([]string(nil), detectors...),
			Models:            append([]visionExportModelMetadata(nil), modelList...),
			DecodeMillis:      job.decodeMillis,
			InferenceMillis:   durationMillis(inferenceDuration),
			RecordMillis:      durationMillis(time.Since(startedAt)),
		},
		Detectors:  detectorResults,
		Detections: flat,
		Counts:     counts,
		Errors:     []string{},
	}, nil
}

type visionExportResumeState struct {
	files   map[string]struct{}
	sha256  map[string]struct{}
	records int
}

func loadVisionExportResume(path string, errorWriter io.Writer) (visionExportResumeState, error) {
	state := visionExportResumeState{
		files:  make(map[string]struct{}),
		sha256: make(map[string]struct{}),
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, fmt.Errorf("open resume file: %w", err)
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, 256*1024)
	var validOffset int64
	lineNumber := 0
	for {
		line, readErr := reader.ReadString('\n')
		lineNumber++
		if len(line) > 0 && line[len(line)-1] != '\n' {
			if truncateErr := os.Truncate(path, validOffset); truncateErr != nil {
				return state, fmt.Errorf("truncate incomplete resume line: %w", truncateErr)
			}
			fmt.Fprintf(errorWriter, "resume: truncated incomplete trailing line %d at byte %d\n",
				lineNumber, validOffset)
			break
		}
		if len(line) > 0 {
			var record struct {
				File   string `json:"file"`
				SHA256 string `json:"file_sha256"`
			}
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				return state, fmt.Errorf("resume line %d is invalid: %w", lineNumber, err)
			}
			if record.File != "" {
				state.files[record.File] = struct{}{}
			}
			if record.SHA256 != "" {
				state.sha256[record.SHA256] = struct{}{}
			}
			state.records++
			validOffset += int64(len(line))
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return state, fmt.Errorf("read resume file: %w", readErr)
		}
	}
	return state, nil
}

func writeVisionExportRecords(records <-chan *visionExportPredictionRecord, output *os.File,
	opts visionExportOptions, stats *visionExportStats, errorWriter io.Writer,
) error {
	ticker := time.NewTicker(opts.flushInterval)
	defer ticker.Stop()
	var firstErr error
	pendingSync := false
	flush := func() {
		if !pendingSync {
			return
		}
		if err := output.Sync(); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("flush output: %w", err)
		}
		pendingSync = false
	}
	for {
		select {
		case record, ok := <-records:
			if !ok {
				flush()
				return firstErr
			}
			if firstErr != nil {
				continue
			}
			data, err := json.Marshal(record)
			if err != nil {
				firstErr = fmt.Errorf("marshal prediction for %s: %w", record.File, err)
				continue
			}
			data = append(data, '\n')
			if err := writeAll(output, data); err != nil {
				firstErr = fmt.Errorf("write prediction for %s: %w", record.File, err)
				continue
			}
			stats.written.Add(1)
			pendingSync = true
		case <-ticker.C:
			flush()
		}
	}
}

func writeVisionExportAnnotation(job visionExportDecodedJob, record *visionExportPredictionRecord,
	directory string,
) error {
	rendered := resizeForAnnotation(job.image, 1800)
	annotated := drawDetections(rendered, detectionsFromVisionExport(record.Detections), 4, true, false)
	name := strings.TrimSuffix(filepath.Base(job.manifest.File), filepath.Ext(job.manifest.File))
	if len(job.sha256) >= 12 {
		name += "-" + job.sha256[:12]
	}
	path := filepath.Join(directory, name+".png")
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(file, annotated); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func detectionsFromVisionExport(items []visionExportDetection) []vision.Detection {
	result := make([]vision.Detection, 0, len(items))
	for _, item := range items {
		result = append(result, vision.Detection{
			Detector:     item.Detector,
			Model:        item.Model,
			Label:        item.Label,
			Kind:         item.Kind,
			DisplayName:  item.DisplayName,
			Side:         item.Side,
			Exposure:     item.Exposure,
			SubjectIndex: item.SubjectIndex,
			Confidence:   item.Confidence,
			BBox:         item.BBox,
			Attributes:   item.Attributes,
		})
	}
	return result
}

func writeVisionExportProgress(writer io.Writer, stats visionExportStatsSnapshot, total int, startedAt time.Time) {
	elapsed := time.Since(startedAt)
	fmt.Fprintf(writer,
		"progress written=%d/%d scheduled=%d decoded=%d failed=%d no_objects=%d skipped_resume=%d duplicate=%d detections=%d rate=%.2f img/s elapsed=%s\n",
		stats.Written, total, stats.Scheduled, stats.Decoded, stats.Failed, stats.NoObjects,
		stats.SkippedResume, stats.SkippedDuplicate, stats.Detections,
		throughput(stats.Written, elapsed), elapsed.Round(time.Second),
	)
}

func logVisionExportError(writer io.Writer, opts visionExportOptions, stage, file string, err error) {
	if opts.logEveryError {
		fmt.Fprintf(writer, "ERROR stage=%s file=%q: %v\n", stage, file, err)
	}
}

func writeAll(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		written, err := writer.Write(data)
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		data = data[written:]
	}
	return nil
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return append([]string(nil), values...)
}

func labelClassID(labels []string, label string) int {
	for index, candidate := range labels {
		if candidate == label {
			return index
		}
	}
	return -1
}

func roundCoordinate(value float64) float64 {
	return float64(int64(value*1000+0.5)) / 1000
}

func durationMillis(duration time.Duration) float64 {
	return float64(duration) / float64(time.Millisecond)
}

func throughput(count int64, elapsed time.Duration) float64 {
	if elapsed <= 0 {
		return 0
	}
	return float64(count) / elapsed.Seconds()
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func sameStringSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	set := make(map[string]struct{}, len(left))
	for _, value := range left {
		set[value] = struct{}{}
	}
	for _, value := range right {
		if _, ok := set[value]; !ok {
			return false
		}
	}
	return true
}
