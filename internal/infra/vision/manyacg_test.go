package vision

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func TestNonMaximumSuppressionPerClassKeepsDifferentClasses(t *testing.T) {
	candidates := []yoloCandidate{
		{rect: Rect{X1: 0, Y1: 0, X2: 100, Y2: 100}, score: 0.9, classID: 2},
		{rect: Rect{X1: 0, Y1: 0, X2: 100, Y2: 100}, score: 0.85, classID: 2},
		{rect: Rect{X1: 0, Y1: 0, X2: 100, Y2: 100}, score: 0.8, classID: 3},
	}
	got := nonMaximumSuppressionPerClass(candidates, 0.7, 0)
	if len(got) != 2 {
		t.Fatalf("per-class NMS returned %d boxes, want 2: %+v", len(got), got)
	}
	seen := map[int]float64{}
	for _, candidate := range got {
		seen[candidate.classID] = candidate.score
	}
	if seen[2] != 0.9 || seen[3] != 0.8 {
		t.Fatalf("unexpected kept scores: %+v", seen)
	}

	capped := nonMaximumSuppressionPerClass([]yoloCandidate{
		{rect: Rect{X1: 0, Y1: 0, X2: 10, Y2: 10}, score: 0.9, classID: 0},
		{rect: Rect{X1: 20, Y1: 0, X2: 30, Y2: 10}, score: 0.8, classID: 1},
		{rect: Rect{X1: 40, Y1: 0, X2: 50, Y2: 10}, score: 0.7, classID: 2},
	}, 0.7, 2)
	if len(capped) != 2 || capped[0].classID != 0 || capped[1].classID != 1 {
		t.Fatalf("max_det cap returned %+v", capped)
	}
}

func TestLetterboxGeometryAndInverse(t *testing.T) {
	landscape := newLetterboxTransform(1280, 720, 640)
	if landscape.Scale != 0.5 || landscape.NewWidth != 640 || landscape.NewHeight != 360 ||
		landscape.PadX != 0 || landscape.PadY != 140 {
		t.Fatalf("unexpected landscape transform: %+v", landscape)
	}
	if got := landscape.mapRect(Rect{X1: 0, Y1: 140, X2: 640, Y2: 500}); got != (Rect{X1: 0, Y1: 0, X2: 1280, Y2: 720}) {
		t.Fatalf("landscape inverse = %+v", got)
	}

	portrait := newLetterboxTransform(720, 1280, 640)
	if portrait.Scale != 0.5 || portrait.NewWidth != 360 || portrait.NewHeight != 640 ||
		portrait.PadX != 140 || portrait.PadY != 0 {
		t.Fatalf("unexpected portrait transform: %+v", portrait)
	}
	if got := portrait.mapRect(Rect{X1: 140, Y1: 0, X2: 500, Y2: 640}); got != (Rect{X1: 0, Y1: 0, X2: 720, Y2: 1280}) {
		t.Fatalf("portrait inverse = %+v", got)
	}
}

func TestFillLetterboxNCHWFillsPaddingWith114(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 320, 160))
	for y := range 160 {
		for x := range 320 {
			source.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	size := 640
	plane := size * size
	canvas := image.NewRGBA(image.Rect(0, 0, size, size))
	dst := make([]float32, 3*plane)
	transform := fillLetterboxNCHW(source, size, canvas, dst)
	if transform.PadY != 160 || transform.NewHeight != 320 {
		t.Fatalf("unexpected transform: %+v", transform)
	}
	wantPad := float32(114) / 255
	for c := range 3 {
		if math.Abs(float64(dst[c*plane]-wantPad)) > 1e-5 {
			t.Fatalf("padding channel %d = %v, want %v", c, dst[c*plane], wantPad)
		}
	}
	contentIdx := 160 * size
	if dst[contentIdx] < 0.98 || dst[plane+contentIdx] > 0.02 || dst[2*plane+contentIdx] > 0.02 {
		t.Fatalf("content pixel = (%v,%v,%v), want red", dst[contentIdx], dst[plane+contentIdx], dst[2*plane+contentIdx])
	}

	// Verify transparent NRGBA pixels composite onto the 114-gray pad instead of leaking hidden RGB.
	transparent := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for y := range 100 {
		for x := range 100 {
			transparent.SetNRGBA(x, y, color.NRGBA{R: 255, G: 0, B: 0, A: 0})
		}
	}
	fillLetterboxNCHW(transparent, size, canvas, dst)
	center := 320*size + 320
	if math.Abs(float64(dst[center]-wantPad)) > 1e-5 ||
		math.Abs(float64(dst[plane+center]-wantPad)) > 1e-5 ||
		math.Abs(float64(dst[2*plane+center]-wantPad)) > 1e-5 {
		t.Fatalf("transparent pixel leaked hidden RGB: (%v,%v,%v), want %v",
			dst[center], dst[plane+center], dst[2*plane+center], wantPad)
	}
}

func TestDecodeManyACGOutputAppliesClassThresholdsAndInverse(t *testing.T) {
	labels := unifiedLabels()
	boxes := 2
	attributes := 4 + len(labels)
	values := make([]float32, attributes*boxes)
	values[0] = 320
	values[1] = 320
	values[boxes+0] = 320
	values[boxes+1] = 320
	values[2*boxes+0] = 64
	values[2*boxes+1] = 64
	values[3*boxes+0] = 64
	values[3*boxes+1] = 64
	values[(4+2)*boxes+0] = 0.9  // head
	values[(4+15)*boxes+1] = 0.3 // foot

	transform := newLetterboxTransform(1280, 720, 640)
	got, err := decodeManyACGOutput(values, []int64{1, int64(attributes), int64(boxes)}, transform,
		labels, 0.25, map[string]float64{"foot": 0.5}, 0.7, 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].classID != 2 {
		t.Fatalf("class threshold did not drop foot: %+v", got)
	}
	want := Rect{X1: 576, Y1: 296, X2: 704, Y2: 424}
	if got[0].rect != want {
		t.Fatalf("mapped rect = %+v, want %+v", got[0].rect, want)
	}

	both, err := decodeManyACGOutput(values, []int64{1, int64(attributes), int64(boxes)}, transform,
		labels, 0.25, map[string]float64{"foot": 0.2}, 0.7, 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(both) != 2 {
		t.Fatalf("per-class override kept %d boxes, want 2: %+v", len(both), both)
	}

	_, err = decodeManyACGOutput(values, []int64{1, 24, int64(boxes)}, transform,
		labels, 0.25, nil, 0.7, 300)
	if err == nil {
		t.Fatal("class-count mismatch was accepted")
	}
}

func TestClassMetaAllClasses(t *testing.T) {
	wantDisplays := map[uint8][2]string{
		0: {"person", "Person"}, 1: {"halfbody", "Upper Body"}, 2: {"head", "Head"},
		3: {"face", "Face"}, 4: {"eye", "Eye"}, 5: {"shoulder", "Shoulder"},
		6: {"armpit", "Armpit"}, 7: {"bust", "Bust"}, 8: {"nipple", "Nipple"},
		9: {"belly", "Belly"}, 10: {"hand", "Hand"}, 11: {"hip", "Hip"},
		12: {"buttocks", "Buttocks"}, 13: {"genitalia", "Genitalia"},
		14: {"anus", "Anus"}, 15: {"foot", "Foot"},
	}
	for id, want := range wantDisplays {
		label, display := ClassMeta(id)
		if label != want[0] || display != want[1] {
			t.Fatalf("ClassMeta(%d) = %q %q, want %q %q", id, label, display, want[0], want[1])
		}
	}
}
