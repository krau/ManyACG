package vision

import (
	"image"
	"image/color"
	"testing"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
)

func normalizedDetection(detector, label string, x1, y1, x2, y2, score float64) Detection {
	return Detection{
		Detector:   detector,
		Label:      label,
		Confidence: score,
		BBox:       Rect{X1: x1, Y1: y1, X2: x2, Y2: y2},
	}
}

func TestTeacherUnifiedClassMapping(t *testing.T) {
	cases := []struct {
		detector string
		label    string
		want     int
	}{
		{"person", "person", 0},
		{"halfbody", "halfbody", 1},
		{"head", "head", 2},
		{"face", "face", 3},
		{"eye", "eye", 4},
		{"booru", "shld", 5},
		{"nudenet", "ARMPITS_EXPOSED", 6},
		{"nudenet", "ARMPITS_COVERED", 6},
		{"booru", "bust", 7},
		{"censor", "nipple_f", 8},
		{"booru", "belly", 9},
		{"hand", "hand", 10},
		{"booru", "hip", 11},
		{"booru", "ass", 12},
		{"booru", "butt", 12},
		{"censor", "pussy", 13},
		{"censor", "penis", 13},
		{"nudenet", "FEMALE_GENITALIA_EXPOSED", 13},
		{"nudenet", "FEMALE_GENITALIA_COVERED", 13},
		{"nudenet", "MALE_GENITALIA_EXPOSED", 13},
		{"nudenet", "ANUS_EXPOSED", 14},
		{"nudenet", "ANUS_COVERED", 14},
		{"nudenet", "FEET_EXPOSED", 15},
		{"nudenet", "FEET_COVERED", 15},
	}
	for _, test := range cases {
		got, ok := teacherUnifiedClassID(test.detector, test.label)
		if !ok || got != test.want {
			t.Fatalf("%s/%s = %d, %v; want %d, true", test.detector, test.label, got, ok, test.want)
		}
	}
	unmapped := []struct{ detector, label string }{
		{"booru", "boob"}, {"booru", "head"}, {"booru", "wing"},
		{"booru", "hcat"}, {"nudenet", "BELLY_EXPOSED"}, {"nudenet", "FACE_FEMALE"},
		{"censor", "unknown"},
	}
	for _, test := range unmapped {
		if got, ok := teacherUnifiedClassID(test.detector, test.label); ok {
			t.Fatalf("%s/%s unexpectedly mapped to %d", test.detector, test.label, got)
		}
	}
}

func TestUnifyTeacherDetectionsMergesAndDeduplicates(t *testing.T) {
	detections := []Detection{
		normalizedDetection("nudenet", "ARMPITS_EXPOSED", 0.1, 0.1, 0.2, 0.2, 0.9),
		normalizedDetection("nudenet", "ARMPITS_COVERED", 0.1, 0.1, 0.2, 0.2, 0.8),
		normalizedDetection("booru", "ass", 0.3, 0.3, 0.4, 0.4, 0.8),
		normalizedDetection("booru", "butt", 0.3, 0.3, 0.4, 0.4, 0.7),
		normalizedDetection("censor", "pussy", 0.5, 0.5, 0.6, 0.6, 0.9),
		normalizedDetection("censor", "penis", 0.5, 0.5, 0.6, 0.6, 0.85),
		normalizedDetection("nudenet", "FEET_EXPOSED", 0.7, 0.7, 0.8, 0.8, 0.8),
		normalizedDetection("nudenet", "FEET_COVERED", 0.7, 0.7, 0.8, 0.8, 0.75),
		normalizedDetection("nudenet", "ANUS_EXPOSED", 0.9, 0.1, 0.99, 0.2, 0.6),
		normalizedDetection("nudenet", "ANUS_COVERED", 0.9, 0.1, 0.99, 0.2, 0.5),
		// Same region, different classes: must not suppress each other.
		normalizedDetection("head", "head", 0.1, 0.5, 0.2, 0.6, 0.9),
		normalizedDetection("face", "face", 0.1, 0.5, 0.2, 0.6, 0.9),
		normalizedDetection("person", "person", 0.05, 0.05, 0.95, 0.95, 0.9),
		normalizedDetection("halfbody", "halfbody", 0.05, 0.05, 0.95, 0.95, 0.9),
		// Unmapped labels are dropped.
		normalizedDetection("booru", "boob", 0.2, 0.2, 0.3, 0.3, 0.95),
		normalizedDetection("nudenet", "BELLY_EXPOSED", 0.25, 0.25, 0.35, 0.35, 0.95),
	}
	got := unifyTeacherDetections(detections, 1000, 1000, 0.7, 300)
	counts := make(map[string]int)
	for _, detection := range got {
		if detection.Detector != "teacher16" || detection.Model != "teacher16" {
			t.Fatalf("unexpected detector/model: %+v", detection)
		}
		if detection.Kind != detection.Label || detection.Exposure != "" || detection.Side != "unknown" {
			t.Fatalf("unexpected unified fields: %+v", detection)
		}
		if !validRect(detection.BBox) {
			t.Fatalf("invalid bbox: %+v", detection)
		}
		counts[detection.Label]++
	}
	want := map[string]int{
		"person": 1, "halfbody": 1, "head": 1, "face": 1,
		"armpit": 1, "buttocks": 1, "genitalia": 1, "anus": 1, "foot": 1,
	}
	for label, count := range want {
		if counts[label] != count {
			t.Fatalf("%s count = %d, want %d (all: %v)", label, counts[label], count, counts)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("got %d detections, want %d: %v", len(got), len(want), counts)
	}
}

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

func TestLetterboxRGBAFillsPaddingWith114(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 320, 160))
	for y := range 160 {
		for x := range 320 {
			source.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	canvas, transform := letterboxRGBA(source, 640)
	if canvas.Bounds() != image.Rect(0, 0, 640, 640) {
		t.Fatalf("unexpected canvas bounds: %v", canvas.Bounds())
	}
	if transform.PadY != 160 || transform.NewHeight != 320 {
		t.Fatalf("unexpected transform: %+v", transform)
	}
	padR, padG, padB, _ := canvas.At(0, 0).RGBA()
	if padR>>8 != 114 || padG>>8 != 114 || padB>>8 != 114 {
		t.Fatalf("padding pixel = (%d,%d,%d), want 114", padR>>8, padG>>8, padB>>8)
	}
	r, g, b, _ := canvas.At(0, 160).RGBA()
	if r>>8 < 250 || g>>8 > 5 || b>>8 > 5 {
		t.Fatalf("content pixel = (%d,%d,%d), want red", r>>8, g>>8, b>>8)
	}
}

func TestDecodeDistillOutputAppliesClassThresholdsAndInverse(t *testing.T) {
	labels := unifiedLabels()
	boxes := 2
	attributes := 4 + len(labels)
	values := make([]float32, attributes*boxes)
	// Both candidate centers and sizes live in letterboxed coordinates.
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
	got, err := decodeDistillOutput(values, []int64{1, int64(attributes), int64(boxes)}, transform,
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

	both, err := decodeDistillOutput(values, []int64{1, int64(attributes), int64(boxes)}, transform,
		labels, 0.25, map[string]float64{"foot": 0.2}, 0.7, 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(both) != 2 {
		t.Fatalf("per-class override kept %d boxes, want 2: %+v", len(both), both)
	}

	_, err = decodeDistillOutput(values, []int64{1, 24, int64(boxes)}, transform,
		labels, 0.25, nil, 0.7, 300)
	if err == nil {
		t.Fatal("class-count mismatch was accepted")
	}
}

func TestClassifyUnifiedAllClasses(t *testing.T) {
	wantDisplays := map[string]string{
		"person": "Person", "halfbody": "Upper Body", "head": "Head", "face": "Face",
		"eye": "Eye", "shoulder": "Shoulder", "armpit": "Armpit", "bust": "Bust",
		"nipple": "Nipple", "belly": "Belly", "hand": "Hand", "hip": "Hip",
		"buttocks": "Buttocks", "genitalia": "Genitalia", "anus": "Anus", "foot": "Foot",
	}
	for label, display := range wantDisplays {
		kind, gotDisplay, side, exposure := classifyUnified(label)
		if kind != label || gotDisplay != display || side != "unknown" || exposure != "" {
			t.Fatalf("classifyUnified(%q) = %q %q %q %q", label, kind, gotDisplay, side, exposure)
		}
	}
}

func TestSpecsForConfigEngines(t *testing.T) {
	base := runtimecfg.VisionConfig{Enable: true, ModelDir: "/models"}

	legacy, err := specsForConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy) != len(runtimecfg.VisionDetectorNames()) {
		t.Fatalf("legacy loaded %d specs", len(legacy))
	}

	teacher := base
	teacher.Engine = runtimecfg.VisionEngineTeacher16
	teacherSpecs, err := specsForConfig(teacher)
	if err != nil {
		t.Fatal(err)
	}
	if len(teacherSpecs) != len(runtimecfg.VisionDetectorNames()) {
		t.Fatalf("teacher16 loaded %d specs", len(teacherSpecs))
	}

	distill := base
	distill.Engine = runtimecfg.VisionEngineDistill
	specs, err := specsForConfig(distill)
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 {
		t.Fatalf("distill loaded %d specs", len(specs))
	}
	spec := specs[0]
	if spec.Detector != "distill" || len(spec.Labels) != 16 || !spec.Letterbox ||
		spec.InputSize != 640 || spec.Threshold != 0.25 || spec.IoUThreshold != 0.7 ||
		spec.MaxDetections != 300 {
		t.Fatalf("unexpected distill spec: %+v", spec)
	}
	if got := spec.LocalPath("/models"); got != "/models/distill/model.onnx" {
		t.Fatalf("default distill path = %q", got)
	}

	distill.ClassThresholds = map[string]float64{"unknown": 0.3}
	if _, err := specsForConfig(distill); err == nil {
		t.Fatal("unknown class threshold was accepted")
	}
}

func TestPipelineVersionSeparatesEngines(t *testing.T) {
	base := runtimecfg.VisionConfig{
		Enable: true, ModelDir: "/models",
		Workers: 1, RescanInterval: 600, TimeoutSeconds: 120,
		MaxAttempts: 5, IntraOpThreads: 1, EnqueueBatchSize: 200,
	}
	legacy, err := PipelineVersion(base)
	if err != nil {
		t.Fatal(err)
	}
	teacher := base
	teacher.Engine = runtimecfg.VisionEngineTeacher16
	teacherVersion, err := PipelineVersion(teacher)
	if err != nil {
		t.Fatal(err)
	}
	distill := base
	distill.Engine = runtimecfg.VisionEngineDistill
	distillVersion, err := PipelineVersion(distill)
	if err != nil {
		t.Fatal(err)
	}
	if legacy == teacherVersion || teacherVersion == distillVersion || legacy == distillVersion {
		t.Fatalf("engine versions collide: %q %q %q", legacy, teacherVersion, distillVersion)
	}
	distill.ClassThresholds = map[string]float64{"foot": 0.3}
	changed, err := PipelineVersion(distill)
	if err != nil {
		t.Fatal(err)
	}
	if changed == distillVersion {
		t.Fatal("class threshold change did not affect the pipeline version")
	}
}
