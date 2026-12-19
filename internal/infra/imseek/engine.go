package imseek

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"sync"

	"github.com/unvgo/ouid"
	_ "golang.org/x/image/webp"
	"gorm.io/gorm"
)

type Hit struct {
	PictureID string
	ArtworkID string
	Score     float32 // cosine similarity in [-1, 1]
}

type SearchOpts struct {
	Count            int
	MinScore         float32
	CoarseCandidates int
	Mode             string // "bq" (default) or "exact"
}

type Status struct {
	Indexed       int64
	Missing       int64
	TotalPictures int64
	ModelVersion  string
	Dim           int
}

type Engine interface {
	Enabled() bool
	ModelVersion() string
	IndexPicture(ctx context.Context, pictureID, artworkID ouid.OUID, imageBytes []byte) error
	DeletePicture(ctx context.Context, pictureID ouid.OUID) error
	Search(ctx context.Context, imageBytes []byte, opts SearchOpts) ([]Hit, error)
	Status(ctx context.Context) (Status, error)
	ListMissingPictures(ctx context.Context, after ouid.OUID, limit int) ([]ouid.OUID, ouid.OUID, error)
	Close() error
}

type Config struct {
	Enable            bool
	Preset            string
	ModelPath         string
	ModelVersion      string
	SHA256            string
	RuntimePath       string
	ExecutionProvider string
	DeviceID          int
	IntraOpThreads    int
	CPUMemArena       bool
	IdleUnloadSeconds uint

	InputSize int
	Dim       int
	Pooling   string
	Mean      [3]float32
	Std       [3]float32

	Count            int
	MinScore         float32
	CoarseCandidates int
	SearchMode       string
}

func DefaultConfig() Config {
	return Config{
		Enable:            false,
		Preset:            PresetSSCD,
		ModelPath:         "./models/imseek/sscd_disc_mixup.int8.onnx",
		ExecutionProvider: "cpu",
		IntraOpThreads:    2,
		IdleUnloadSeconds: 600,
		Count:             10,
		MinScore:          0.55,
		CoarseCandidates:  128,
		SearchMode:        SearchModeBQ,
	}
}

func Disabled() Engine { return &noopEngine{} }

const (
	defaultMaxDecodePixels = uint64(50_000_000)
	vipsFallbackMaxEdge    = 1024
)

type engine struct {
	cfg        Config
	embedder   Embedder
	store      Store
	closeOnce  sync.Once
	dimMu      sync.Mutex
	ensuredDim int
}

// Init creates a production imseek engine backed by an ONNX embedder and PostgreSQL pgvector.
func Init(ctx context.Context, db *gorm.DB, cfg Config) (Engine, error) {
	if !cfg.Enable {
		return Disabled(), nil
	}
	store, err := NewPGStore(db)
	if err != nil {
		return nil, err
	}
	embedder, err := NewONNXEmbedder(ctx, ONNXConfig{
		Model: ModelSpec{
			Preset:       cfg.Preset,
			ModelPath:    cfg.ModelPath,
			ModelVersion: cfg.ModelVersion,
			SHA256:       cfg.SHA256,
			InputSize:    cfg.InputSize,
			Dim:          cfg.Dim,
			Pooling:      cfg.Pooling,
			Mean:         cfg.Mean,
			Std:          cfg.Std,
		},
		RuntimePath:       cfg.RuntimePath,
		ExecutionProvider: cfg.ExecutionProvider,
		DeviceID:          cfg.DeviceID,
		IntraOpThreads:    cfg.IntraOpThreads,
		CPUMemArena:       cfg.CPUMemArena,
		IdleUnloadSeconds: cfg.IdleUnloadSeconds,
	})
	if err != nil {
		return nil, err
	}
	if err := store.EnsureSchema(ctx, embedder.Dim()); err != nil {
		_ = embedder.Close()
		return nil, err
	}
	return NewWithDeps(embedder, store, cfg), nil
}

// NewWithDeps constructs an Engine with custom Embedder and Store implementations,
// enabling pluggable models and offline/unit evaluation.
func NewWithDeps(embedder Embedder, store Store, cfg Config) Engine {
	if cfg.Count <= 0 {
		cfg.Count = 10
	}
	if cfg.MinScore <= 0 {
		cfg.MinScore = 0.55
	}
	if cfg.CoarseCandidates <= 0 {
		cfg.CoarseCandidates = 128
	}
	if cfg.SearchMode == "" {
		cfg.SearchMode = SearchModeBQ
	}
	return &engine{
		cfg:        cfg,
		embedder:   embedder,
		store:      store,
		ensuredDim: embedder.Dim(),
	}
}

func (e *engine) ensureDimIndexed(ctx context.Context, dim int) error {
	if dim <= 0 {
		return nil
	}
	e.dimMu.Lock()
	defer e.dimMu.Unlock()
	if e.ensuredDim == dim {
		return nil
	}
	if err := e.store.EnsureSchema(ctx, dim); err != nil {
		return err
	}
	e.ensuredDim = dim
	return nil
}

func decodeImageChecked(imageBytes []byte) (image.Image, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(imageBytes))
	if err != nil {
		return decodeImageFallback(imageBytes, vipsFallbackMaxEdge, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("invalid image dimensions %dx%d", cfg.Width, cfg.Height)
	}
	if uint64(cfg.Width)*uint64(cfg.Height) > defaultMaxDecodePixels {
		limitErr := fmt.Errorf("image resolution %dx%d exceeds limit of %d pixels", cfg.Width, cfg.Height, defaultMaxDecodePixels)
		return decodeImageFallback(imageBytes, vipsFallbackMaxEdge, limitErr)
	}
	img, _, err := image.Decode(bytes.NewReader(imageBytes))
	if err != nil {
		return decodeImageFallback(imageBytes, vipsFallbackMaxEdge, err)
	}
	return img, nil
}

func (e *engine) Enabled() bool        { return true }
func (e *engine) ModelVersion() string { return e.embedder.ModelVersion() }

func (e *engine) IndexPicture(ctx context.Context, pictureID, artworkID ouid.OUID, imageBytes []byte) error {
	if pictureID.IsZero() {
		return errors.New("imseek: empty picture id")
	}
	if len(imageBytes) == 0 {
		return errors.New("imseek: empty image bytes")
	}
	img, err := decodeImageChecked(imageBytes)
	if err != nil {
		return fmt.Errorf("imseek decode: %w", err)
	}
	vec, err := e.embedder.Embed(ctx, img)
	if err != nil {
		return fmt.Errorf("imseek embed: %w", err)
	}
	if err := e.ensureDimIndexed(ctx, len(vec)); err != nil {
		return fmt.Errorf("imseek ensure index: %w", err)
	}
	if err := e.store.Upsert(ctx, pictureID, artworkID, e.embedder.ModelVersion(), vec); err != nil {
		return fmt.Errorf("imseek store upsert: %w", err)
	}
	return nil
}

func (e *engine) DeletePicture(ctx context.Context, pictureID ouid.OUID) error {
	if pictureID.IsZero() {
		return nil
	}
	return e.store.Delete(ctx, pictureID)
}

func (e *engine) Search(ctx context.Context, imageBytes []byte, opts SearchOpts) ([]Hit, error) {
	if len(imageBytes) == 0 {
		return nil, nil
	}
	img, err := decodeImageChecked(imageBytes)
	if err != nil {
		return nil, fmt.Errorf("imseek decode: %w", err)
	}
	vec, err := e.embedder.Embed(ctx, img)
	if err != nil {
		return nil, fmt.Errorf("imseek embed: %w", err)
	}
	if err := e.ensureDimIndexed(ctx, len(vec)); err != nil {
		return nil, fmt.Errorf("imseek ensure index: %w", err)
	}
	sopts := StoreSearchOpts{
		Count:            e.cfg.Count,
		MinScore:         e.cfg.MinScore,
		CoarseCandidates: e.cfg.CoarseCandidates,
		Mode:             e.cfg.SearchMode,
	}
	if opts.Count > 0 {
		sopts.Count = opts.Count
	}
	if opts.MinScore > 0 {
		sopts.MinScore = opts.MinScore
	}
	if opts.CoarseCandidates > 0 {
		sopts.CoarseCandidates = opts.CoarseCandidates
	}
	if opts.Mode != "" {
		sopts.Mode = opts.Mode
	}
	return e.store.Search(ctx, e.embedder.ModelVersion(), vec, sopts)
}

func (e *engine) Status(ctx context.Context) (Status, error) {
	st, err := e.store.Status(ctx, e.embedder.ModelVersion(), e.embedder.Dim())
	if err != nil {
		return Status{}, err
	}
	return Status{
		Indexed:       st.Indexed,
		Missing:       st.Missing,
		TotalPictures: st.TotalPictures,
		ModelVersion:  st.ModelVersion,
		Dim:           st.Dim,
	}, nil
}

func (e *engine) ListMissingPictures(ctx context.Context, after ouid.OUID, limit int) ([]ouid.OUID, ouid.OUID, error) {
	return e.store.ListMissingPictures(ctx, e.embedder.ModelVersion(), e.embedder.Dim(), after, limit)
}

func (e *engine) Close() error {
	var err error
	e.closeOnce.Do(func() {
		if e.embedder != nil {
			err = e.embedder.Close()
		}
	})
	return err
}

type noopEngine struct{}

func (n *noopEngine) Enabled() bool        { return false }
func (n *noopEngine) ModelVersion() string { return "" }
func (n *noopEngine) IndexPicture(context.Context, ouid.OUID, ouid.OUID, []byte) error {
	return nil
}
func (n *noopEngine) DeletePicture(context.Context, ouid.OUID) error { return nil }
func (n *noopEngine) Search(context.Context, []byte, SearchOpts) ([]Hit, error) {
	return nil, nil
}
func (n *noopEngine) Status(context.Context) (Status, error) { return Status{}, nil }
func (n *noopEngine) ListMissingPictures(context.Context, ouid.OUID, int) ([]ouid.OUID, ouid.OUID, error) {
	return nil, ouid.OUID{}, nil
}
func (n *noopEngine) Close() error { return nil }
