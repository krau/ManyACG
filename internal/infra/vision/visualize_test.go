package vision

import (
	"image"
	"image/color"
	"testing"
)

func TestEncodeVisualizationJPEG(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for y := range 300 {
		for x := range 400 {
			img.SetRGBA(x, y, color.RGBA{R: 240, G: 240, B: 240, A: 255})
		}
	}
	dets := []Detection{
		{ClassID: 0, Label: "person", SubjectIndex: 0, Confidence: 0.95, BBox: Rect{X1: 0.1, Y1: 0.1, X2: 0.8, Y2: 0.9}},
		{ClassID: 3, Label: "face", SubjectIndex: 0, Confidence: 0.88, BBox: Rect{X1: 0.3, Y1: 0.15, X2: 0.5, Y2: 0.35}},
	}
	data, err := EncodeVisualizationJPEG(img, dets)
	if err != nil {
		t.Fatalf("EncodeVisualizationJPEG failed: %v", err)
	}
	if len(data) < 100 || data[0] != 0xff || data[1] != 0xd8 {
		t.Fatalf("expected valid JPEG bytes, got len=%d", len(data))
	}
}
