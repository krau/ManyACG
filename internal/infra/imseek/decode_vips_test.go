//go:build vips

package imseek

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestDecodeImageFallbackVIPS(t *testing.T) {
	// 2000x1000 image should be downscaled proportionally to 1024x512 by vips fallback.
	src := image.NewRGBA(image.Rect(0, 0, 2000, 1000))
	for y := 0; y < 1000; y += 50 {
		for x := 0; x < 2000; x += 50 {
			src.SetRGBA(x, y, color.RGBA{R: 120, G: 200, B: 80, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}

	got, err := decodeImageFallback(buf.Bytes(), 1024, errors.New("too large"))
	if err != nil {
		t.Fatalf("decodeImageFallback failed: %v", err)
	}
	b := got.Bounds()
	if b.Dx() != 1024 || b.Dy() != 512 {
		t.Fatalf("expected 1024x512 after vips thumbnail fallback, got %dx%d", b.Dx(), b.Dy())
	}
}
