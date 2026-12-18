package imseek

import (
	"context"
	"fmt"
	"image"
	"math"
	"strings"

	"golang.org/x/image/draw"
)

// Embedder extracts a unit-length L2-normalized visual embedding from an image.
// Implement this interface to plug in any custom vision model.
type Embedder interface {
	ModelVersion() string
	Dim() int
	Embed(ctx context.Context, img image.Image) ([]float32, error)
	Close() error
}

const (
	PresetSSCD   = "sscd"
	PresetCustom = "custom"

	PoolingDirect = "direct" // output shape [1, D]
	PoolingCLS    = "cls"    // output shape [1, seq, D] -> token 0
	PoolingMean   = "mean"   // output shape [1, seq, D] -> mean over tokens
)

var (
	imageNetMean = [3]float32{0.485, 0.456, 0.406}
	imageNetStd  = [3]float32{0.229, 0.224, 0.225}
)

// ModelSpec defines the preprocessing and output decoding parameters for an ONNX embedder.
type ModelSpec struct {
	Preset       string
	ModelPath    string
	ModelVersion string
	SHA256       string
	InputSize    int
	Dim          int
	Pooling      string
	Mean         [3]float32
	Std          [3]float32
}

// ResolveModelSpec applies preset defaults and validates explicit overrides.
func ResolveModelSpec(in ModelSpec) (ModelSpec, error) {
	spec := in
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = PresetSSCD
	}
	spec.Preset = preset

	switch preset {
	case PresetSSCD:
		if spec.InputSize <= 0 {
			spec.InputSize = 320
		}
		if spec.Dim <= 0 {
			spec.Dim = 512
		}
		if spec.Pooling == "" {
			spec.Pooling = PoolingDirect
		}
	case PresetCustom:
		if spec.InputSize <= 0 {
			return ModelSpec{}, fmt.Errorf("imseek: input_size is required for custom preset")
		}
		if spec.Pooling == "" {
			spec.Pooling = PoolingDirect
		}
	default:
		return ModelSpec{}, fmt.Errorf("imseek: unsupported preset %q (want sscd or custom)", spec.Preset)
	}

	spec.Pooling = strings.ToLower(strings.TrimSpace(spec.Pooling))
	switch spec.Pooling {
	case PoolingDirect, PoolingCLS, PoolingMean:
	default:
		return ModelSpec{}, fmt.Errorf("imseek: unsupported pooling %q (want direct, cls, or mean)", spec.Pooling)
	}

	if spec.Mean == ([3]float32{}) && spec.Std == ([3]float32{}) {
		spec.Mean = imageNetMean
		spec.Std = imageNetStd
	}
	for i := range 3 {
		if math.IsNaN(float64(spec.Mean[i])) || math.IsInf(float64(spec.Mean[i]), 0) {
			return ModelSpec{}, fmt.Errorf("imseek: mean[%d] must be finite", i)
		}
		if math.IsNaN(float64(spec.Std[i])) || math.IsInf(float64(spec.Std[i]), 0) || spec.Std[i] <= 0 {
			return ModelSpec{}, fmt.Errorf("imseek: std[%d] must be finite and positive", i)
		}
	}
	return spec, nil
}

// fillResizedNCHW resizes img to size×size (bilinear) into canvas and writes normalized NCHW float32s to dst.
func fillResizedNCHW(img image.Image, size int, mean, std [3]float32, canvas *image.RGBA, dst []float32) {
	dstRect := image.Rect(0, 0, size, size)
	// Use draw.Src to overwrite all destination pixels and avoid leaking previous
	// images through transparent regions on reused canvases.
	draw.BiLinear.Scale(canvas, dstRect, img, img.Bounds(), draw.Src, nil)

	plane := size * size
	invStdR := 1.0 / std[0]
	invStdG := 1.0 / std[1]
	invStdB := 1.0 / std[2]
	meanR, meanG, meanB := mean[0], mean[1], mean[2]
	const inv255 = float32(1.0 / 255.0)

	pix := canvas.Pix
	stride := canvas.Stride
	for y := range size {
		row := pix[y*stride:]
		rowOff := y * size
		for x := range size {
			p := x * 4
			idx := rowOff + x
			r := float32(row[p]) * inv255
			g := float32(row[p+1]) * inv255
			b := float32(row[p+2]) * inv255
			dst[idx] = (r - meanR) * invStdR
			dst[plane+idx] = (g - meanG) * invStdG
			dst[2*plane+idx] = (b - meanB) * invStdB
		}
	}
}

// decodeEmbedding extracts a 1D L2-normalized embedding from raw ONNX output tensor values.
func decodeEmbedding(values []float32, shape []int64, pooling string, expectedDim int) ([]float32, error) {
	var out []float32
	switch len(shape) {
	case 2:
		if shape[0] < 1 || shape[1] <= 0 {
			return nil, fmt.Errorf("imseek: invalid 2D output shape %v", shape)
		}
		dim := int(shape[1])
		if len(values) < dim {
			return nil, fmt.Errorf("imseek: output tensor too short (%d < %d)", len(values), dim)
		}
		out = make([]float32, dim)
		copy(out, values[:dim])
	case 3:
		if shape[0] < 1 || shape[1] <= 0 || shape[2] <= 0 {
			return nil, fmt.Errorf("imseek: invalid 3D output shape %v", shape)
		}
		seq, dim := int(shape[1]), int(shape[2])
		if len(values) < seq*dim {
			return nil, fmt.Errorf("imseek: output tensor too short (%d < %d)", len(values), seq*dim)
		}
		out = make([]float32, dim)
		switch pooling {
		case PoolingCLS, PoolingDirect:
			copy(out, values[:dim])
		case PoolingMean:
			invSeq := float32(1.0 / float64(seq))
			for t := range seq {
				base := t * dim
				for d := range dim {
					out[d] += values[base+d]
				}
			}
			for d := range dim {
				out[d] *= invSeq
			}
		default:
			return nil, fmt.Errorf("imseek: unsupported pooling %q", pooling)
		}
	default:
		return nil, fmt.Errorf("imseek: unsupported output rank %d (shape %v)", len(shape), shape)
	}

	if expectedDim > 0 && len(out) != expectedDim {
		return nil, fmt.Errorf("imseek: embedding dim mismatch: got %d, configured %d", len(out), expectedDim)
	}
	if err := l2NormalizeInPlace(out); err != nil {
		return nil, err
	}
	return out, nil
}

func l2NormalizeInPlace(v []float32) error {
	var sum float64
	for _, x := range v {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return fmt.Errorf("imseek: embedding contains NaN/Inf")
		}
		sum += float64(x) * float64(x)
	}
	norm := math.Sqrt(sum)
	if norm == 0 {
		return fmt.Errorf("imseek: zero-norm embedding")
	}
	inv := float32(1.0 / norm)
	for i := range v {
		v[i] *= inv
	}
	return nil
}
