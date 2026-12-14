package vision

import (
	"context"
	"errors"
	"image"
)

var ErrNotEnabled = errors.New("object detection is not enabled")

type Rect struct {
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
	X2 float64 `json:"x2"`
	Y2 float64 `json:"y2"`
}

type Detection struct {
	ClassID      uint8
	Model        string
	Label        string
	DisplayName  string
	SubjectIndex int
	Confidence   float64
	BBox         Rect
}

type Engine interface {
	Enabled() bool
	PipelineVersion() string
	Analyze(ctx context.Context, img image.Image) ([]Detection, error)
	Close() error
}

type noopEngine struct{}

func (n *noopEngine) Enabled() bool { return false }

func (n *noopEngine) PipelineVersion() string { return "" }

func (n *noopEngine) Analyze(ctx context.Context, img image.Image) ([]Detection, error) {
	return nil, ErrNotEnabled
}

func (n *noopEngine) Close() error { return nil }
