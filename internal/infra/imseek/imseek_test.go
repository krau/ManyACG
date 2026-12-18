package imseek

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"
	"testing"

	"github.com/unvgo/ouid"
)

type fakeEmbedder struct {
	version string
	dim     int
}

func (f *fakeEmbedder) ModelVersion() string { return f.version }
func (f *fakeEmbedder) Dim() int             { return f.dim }
func (f *fakeEmbedder) Close() error         { return nil }

// Embed maps the image's average RGB into a deterministic unit vector.
func (f *fakeEmbedder) Embed(_ context.Context, img image.Image) ([]float32, error) {
	b := img.Bounds()
	var sr, sg, sb float64
	n := float64(b.Dx() * b.Dy())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			sr += float64(r >> 8)
			sg += float64(g >> 8)
			sb += float64(bl >> 8)
		}
	}
	v := make([]float32, f.dim)
	r, g, bl := sr/n/255.0, sg/n/255.0, sb/n/255.0
	for i := range f.dim {
		angle := float64(i+1) * 0.13
		v[i] = float32(r*math.Cos(angle) + g*math.Sin(angle) + (bl-0.5)*math.Cos(angle*2))
	}
	if err := l2NormalizeInPlace(v); err != nil {
		return nil, err
	}
	return v, nil
}

func encodeSolidPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestResolveModelSpec(t *testing.T) {
	s, err := ResolveModelSpec(ModelSpec{Preset: PresetSSCD})
	if err != nil {
		t.Fatalf("sscd preset: %v", err)
	}
	if s.InputSize != 320 || s.Dim != 512 || s.Pooling != PoolingDirect {
		t.Fatalf("unexpected sscd spec: %+v", s)
	}

	c, err := ResolveModelSpec(ModelSpec{Preset: PresetCustom, InputSize: 224, Dim: 384, Pooling: PoolingCLS})
	if err != nil {
		t.Fatalf("custom preset: %v", err)
	}
	if c.InputSize != 224 || c.Dim != 384 || c.Pooling != PoolingCLS {
		t.Fatalf("unexpected custom spec: %+v", c)
	}

	if _, err := ResolveModelSpec(ModelSpec{Preset: PresetCustom}); err == nil {
		t.Fatal("expected error when custom preset omits input_size")
	}
	if _, err := ResolveModelSpec(ModelSpec{Preset: "unknown"}); err == nil {
		t.Fatal("expected error for unknown preset")
	}
}

func TestDecodeEmbedding(t *testing.T) {
	// 2D direct
	v, err := decodeEmbedding([]float32{3, 4}, []int64{1, 2}, PoolingDirect, 2)
	if err != nil {
		t.Fatalf("2D decode: %v", err)
	}
	if math.Abs(float64(v[0]-0.6)) > 1e-5 || math.Abs(float64(v[1]-0.8)) > 1e-5 {
		t.Fatalf("unexpected normalized 2D vec: %v", v)
	}

	// 3D CLS
	v, err = decodeEmbedding([]float32{0, 3, 4, 10, 10, 10}, []int64{1, 2, 3}, PoolingCLS, 3)
	if err != nil {
		t.Fatalf("3D cls decode: %v", err)
	}
	if math.Abs(float64(v[1]-0.6)) > 1e-5 || math.Abs(float64(v[2]-0.8)) > 1e-5 {
		t.Fatalf("unexpected 3D cls vec: %v", v)
	}

	// 3D mean
	v, err = decodeEmbedding([]float32{2, 0, 4, 0}, []int64{1, 2, 2}, PoolingMean, 2)
	if err != nil {
		t.Fatalf("3D mean decode: %v", err)
	}
	if math.Abs(float64(v[0]-1.0)) > 1e-5 || math.Abs(float64(v[1])) > 1e-5 {
		t.Fatalf("unexpected 3D mean vec: %v", v)
	}

	// Zero norm rejected
	if _, err := decodeEmbedding([]float32{0, 0}, []int64{1, 2}, PoolingDirect, 2); err == nil {
		t.Fatal("expected error for zero-norm embedding")
	}
}

func TestFillResizedNCHWOverwritesTransparentCanvas(t *testing.T) {
	const sz = 8
	canvas := image.NewRGBA(image.Rect(0, 0, sz, sz))
	dst := make([]float32, 3*sz*sz)

	// First draw an opaque white image onto the reused canvas.
	opaque := image.NewRGBA(image.Rect(0, 0, sz, sz))
	for y := range sz {
		for x := range sz {
			opaque.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	fillResizedNCHW(opaque, sz, [3]float32{0, 0, 0}, [3]float32{1, 1, 1}, canvas, dst)

	// Then draw a fully transparent image; draw.Src must overwrite previous white pixels with 0.
	transparent := image.NewNRGBA(image.Rect(0, 0, sz, sz))
	fillResizedNCHW(transparent, sz, [3]float32{0, 0, 0}, [3]float32{1, 1, 1}, canvas, dst)
	for i, v := range dst {
		if v != 0 {
			t.Fatalf("expected reused canvas pixel %d to be overwritten to 0, got %f", i, v)
		}
	}
}

func TestEngineLifecycleAndConcurrency(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	emb := &fakeEmbedder{version: "fake:v1", dim: 64}
	cfg := DefaultConfig()
	cfg.MinScore = 0.8
	eng := NewWithDeps(emb, store, cfg)
	defer eng.Close()

	redID, greenID, blueID := ouid.New(), ouid.New(), ouid.New()
	artID := ouid.New()
	redPNG := encodeSolidPNG(t, color.RGBA{R: 240, G: 20, B: 20, A: 255})
	greenPNG := encodeSolidPNG(t, color.RGBA{R: 20, G: 240, B: 20, A: 255})
	bluePNG := encodeSolidPNG(t, color.RGBA{R: 20, G: 20, B: 240, A: 255})

	for _, item := range []struct {
		id  ouid.OUID
		raw []byte
	}{
		{redID, redPNG},
		{greenID, greenPNG},
		{blueID, bluePNG},
	} {
		if err := eng.IndexPicture(ctx, item.id, artID, item.raw); err != nil {
			t.Fatalf("IndexPicture: %v", err)
		}
	}

	// Both BQ and Exact modes should find redID as top-1.
	for _, mode := range []string{SearchModeBQ, SearchModeExact} {
		hits, err := eng.Search(ctx, redPNG, SearchOpts{Count: 3, Mode: mode})
		if err != nil {
			t.Fatalf("Search (%s): %v", mode, err)
		}
		if len(hits) == 0 || hits[0].PictureID != redID.Hex() {
			t.Fatalf("Search (%s) expected top hit %s, got %+v", mode, redID.Hex(), hits)
		}
	}

	// Delete redID and confirm it disappears.
	if err := eng.DeletePicture(ctx, redID); err != nil {
		t.Fatalf("DeletePicture: %v", err)
	}
	st, err := eng.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Indexed != 2 || st.ModelVersion != "fake:v1" || st.Dim != 64 {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Concurrent upsert/delete/search safety check under -race.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				_ = eng.IndexPicture(ctx, redID, artID, redPNG)
				_, _ = eng.Search(ctx, greenPNG, SearchOpts{Count: 5})
				_ = eng.DeletePicture(ctx, redID)
			}
		}()
	}
	wg.Wait()
}
