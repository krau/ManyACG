package vision

import (
	"image"
	"image/color"
	"testing"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
)

func TestDecodeYOLOOutputAppliesThresholdAndNMS(t *testing.T) {
	const boxes = 2
	values := []float32{
		320, 321,
		320, 321,
		100, 100,
		100, 100,
		0.9, 0.2,
	}
	got, err := decodeYOLOOutput(values, []int64{1, 5, boxes}, 640, 1000, 500,
		[]string{"head"}, 0.3, 0.7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d detections, want 1: %+v", len(got), got)
	}
	if got[0].classID != 0 || got[0].score < 0.89 {
		t.Fatalf("unexpected detection: %+v", got[0])
	}
	if got[0].rect.X1 < 420 || got[0].rect.X2 > 580 {
		t.Fatalf("unexpected scaled box: %+v", got[0].rect)
	}
}

func TestClassificationIncludesNudeNetFeetStates(t *testing.T) {
	kind, _, side, exposure := classify("nudenet", "FEET_EXPOSED")
	if kind != "feet" || side != "unknown" || exposure != "exposed" {
		t.Fatalf("unexpected exposed feet classification: %q %q %q", kind, side, exposure)
	}
	kind, _, _, exposure = classify("nudenet", "FEET_COVERED")
	if kind != "feet" || exposure != "covered" {
		t.Fatalf("unexpected covered feet classification: %q %q", kind, exposure)
	}
}

func TestPipelineVersionIsDeterministicAndConfigurationSensitive(t *testing.T) {
	cfg := runtimecfg.VisionConfig{
		Enable:    true,
		Detectors: []string{"head", "person"},
		Workers:   1,
	}
	first, err := PipelineVersion(cfg)
	if err != nil {
		t.Fatal(err)
	}
	second, err := PipelineVersion(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("pipeline version is not deterministic: %q != %q", first, second)
	}
	cfg.Detectors = append(cfg.Detectors, "eye")
	changed, err := PipelineVersion(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if changed == first {
		t.Fatalf("pipeline version did not change with detectors: %q", first)
	}
	cfg.PipelineVersion = "custom-pipeline"
	custom, err := PipelineVersion(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if custom != "custom-pipeline" {
		t.Fatalf("explicit pipeline version ignored: %q", custom)
	}
}

func TestNormalizeRectClipsAndConvertsCoordinates(t *testing.T) {
	got := normalizeRect(Rect{X1: -10, Y1: 20, X2: 60, Y2: 120}, 100, 100)
	if got.X1 != 0 || got.Y1 != 0.2 || got.X2 != 0.6 || got.Y2 != 1 {
		t.Fatalf("unexpected normalized rect: %+v", got)
	}
}

func TestResizeRGBAKeepsOpaquePixels(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			src.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	resized := resizeRGBA(src, 4, 4)
	r, _, _, a := resized.At(3, 3).RGBA()
	if r>>8 < 250 || a>>8 < 250 {
		t.Fatalf("unexpected resized pixel: r=%d a=%d", r>>8, a>>8)
	}
}

func TestNonMaximumSuppressionUsesConfiguredIoU(t *testing.T) {
	candidates := []yoloCandidate{
		{rect: Rect{X1: 0, Y1: 0, X2: 100, Y2: 100}, score: 0.9},
		{rect: Rect{X1: 60, Y1: 0, X2: 160, Y2: 100}, score: 0.8},
	}
	if got := nonMaximumSuppression(append([]yoloCandidate(nil), candidates...), 0.3, 0); len(got) != 2 {
		t.Fatalf("IoU 0.3 retained %d boxes, want 2", len(got))
	}
	if got := nonMaximumSuppression(append([]yoloCandidate(nil), candidates...), 0.2, 0); len(got) != 1 {
		t.Fatalf("IoU 0.2 retained %d boxes, want 1", len(got))
	}
}

func TestNonMaximumSuppressionKeepsNestedBoxBelowIoUThreshold(t *testing.T) {
	candidates := []yoloCandidate{
		{rect: Rect{X1: 0, Y1: 0, X2: 100, Y2: 100}, score: 0.9},
		{rect: Rect{X1: 0, Y1: 0, X2: 50, Y2: 50}, score: 0.8},
	}
	if got := nonMaximumSuppression(candidates, 0.45, 0); len(got) != 2 {
		t.Fatalf("nested box was suppressed at IoU %.2f: %+v", nmsIoU(candidates[0].rect, candidates[1].rect), got)
	}
}

func TestDefaultDetectorModelsUseAccuracyVariants(t *testing.T) {
	cfg := runtimecfg.VisionConfig{
		Detectors: []string{"person", "head", "face", "eye", "hand", "halfbody", "censor", "nudenet", "booru"},
	}
	specs, err := specsForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		"person":   "person_detect_v1.1_s",
		"head":     "head_detect_v2.0_s",
		"face":     "face_detect_v1.4_s",
		"eye":      "eye_detect_v1.0_s",
		"hand":     "hand_detect_v1.0_s",
		"halfbody": "halfbody_detect_v1.0_s",
		"censor":   "censor_detect_v1.0_s",
		"nudenet":  "nudenet_320n",
		"booru":    "yolov8s_aa11",
	}
	for _, spec := range specs {
		if want := expected[spec.Detector]; spec.Name != want {
			t.Fatalf("%s model = %q, want %q", spec.Detector, spec.Name, want)
		}
	}
}
