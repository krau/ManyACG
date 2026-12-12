package vision

import (
	"context"
	"image"
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp"
	"os"
	"testing"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
)

func TestIntegrationHeadDetection(t *testing.T) {
	runtimePath := os.Getenv("MANYACG_VISION_TEST_RUNTIME")
	modelDir := os.Getenv("MANYACG_VISION_TEST_MODEL_DIR")
	imagePath := os.Getenv("MANYACG_VISION_TEST_IMAGE")
	if runtimePath == "" || modelDir == "" || imagePath == "" {
		t.Skip("set MANYACG_VISION_TEST_RUNTIME, MANYACG_VISION_TEST_MODEL_DIR and MANYACG_VISION_TEST_IMAGE")
	}
	engine, err := Init(context.Background(), runtimecfg.VisionConfig{
		Enable:           true,
		RuntimePath:      runtimePath,
		ModelDir:         modelDir,
		Detectors:        []string{"head"},
		Workers:          1,
		RescanInterval:   600,
		IntraOpThreads:   1,
		EnqueueBatchSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	file, err := os.Open(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, _, err := image.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	detections, err := engine.Analyze(context.Background(), img)
	if err != nil {
		t.Fatal(err)
	}
	if len(detections) == 0 {
		t.Fatal("head model returned no detections")
	}
	for _, detection := range detections {
		if detection.Kind != "head" || !validRect(detection.BBox) {
			t.Fatalf("unexpected detection: %+v", detection)
		}
	}
}

func TestIntegrationNudeNetInference(t *testing.T) {
	runtimePath := os.Getenv("MANYACG_VISION_TEST_RUNTIME")
	modelDir := os.Getenv("MANYACG_VISION_TEST_MODEL_DIR")
	imagePath := os.Getenv("MANYACG_VISION_TEST_IMAGE")
	if runtimePath == "" || modelDir == "" || imagePath == "" {
		t.Skip("set MANYACG_VISION_TEST_RUNTIME, MANYACG_VISION_TEST_MODEL_DIR and MANYACG_VISION_TEST_IMAGE")
	}
	engine, err := Init(context.Background(), runtimecfg.VisionConfig{
		Enable:           true,
		RuntimePath:      runtimePath,
		ModelDir:         modelDir,
		Detectors:        []string{"nudenet"},
		Workers:          1,
		RescanInterval:   600,
		IntraOpThreads:   1,
		EnqueueBatchSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	file, err := os.Open(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, _, err := image.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	detections, err := engine.Analyze(context.Background(), img)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("detections: %+v", detections)
	for _, detection := range detections {
		if detection.Detector != "nudenet" || !validRect(detection.BBox) {
			t.Fatalf("unexpected detection: %+v", detection)
		}
	}
}

func TestIntegrationDefaultDetectors(t *testing.T) {
	runtimePath := os.Getenv("MANYACG_VISION_TEST_RUNTIME")
	modelDir := os.Getenv("MANYACG_VISION_TEST_MODEL_DIR")
	imagePath := os.Getenv("MANYACG_VISION_TEST_IMAGE")
	if runtimePath == "" || modelDir == "" || imagePath == "" {
		t.Skip("set MANYACG_VISION_TEST_RUNTIME, MANYACG_VISION_TEST_MODEL_DIR and MANYACG_VISION_TEST_IMAGE")
	}
	engine, err := Init(context.Background(), runtimecfg.VisionConfig{
		Enable:           true,
		RuntimePath:      runtimePath,
		ModelDir:         modelDir,
		Workers:          1,
		RescanInterval:   600,
		IntraOpThreads:   1,
		EnqueueBatchSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	file, err := os.Open(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, _, err := image.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	detections, err := engine.Analyze(context.Background(), img)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("loaded %v, detections=%d", engine.(interface{ LoadedDetectors() []string }).LoadedDetectors(), len(detections))
	if len(detections) == 0 {
		t.Fatal("no detections")
	}
}

func TestIntegrationBooruInference(t *testing.T) {
	runtimePath := os.Getenv("MANYACG_VISION_TEST_RUNTIME")
	modelDir := os.Getenv("MANYACG_VISION_TEST_MODEL_DIR")
	imagePath := os.Getenv("MANYACG_VISION_TEST_IMAGE")
	if runtimePath == "" || modelDir == "" || imagePath == "" {
		t.Skip("set MANYACG_VISION_TEST_RUNTIME, MANYACG_VISION_TEST_MODEL_DIR and MANYACG_VISION_TEST_IMAGE")
	}
	engine, err := Init(context.Background(), runtimecfg.VisionConfig{
		Enable:           true,
		RuntimePath:      runtimePath,
		ModelDir:         modelDir,
		Detectors:        []string{"booru"},
		Workers:          1,
		RescanInterval:   600,
		IntraOpThreads:   1,
		EnqueueBatchSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	file, err := os.Open(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, _, err := image.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	detections, err := engine.Analyze(context.Background(), img)
	if err != nil {
		t.Fatal(err)
	}
	for _, detection := range detections {
		if detection.Detector != "booru" || !validRect(detection.BBox) {
			t.Fatalf("unexpected detection: %+v", detection)
		}
	}
}

func TestIntegrationTeacher16(t *testing.T) {
	runtimePath := os.Getenv("MANYACG_VISION_TEST_RUNTIME")
	modelDir := os.Getenv("MANYACG_VISION_TEST_MODEL_DIR")
	imagePath := os.Getenv("MANYACG_VISION_TEST_IMAGE")
	if runtimePath == "" || modelDir == "" || imagePath == "" {
		t.Skip("set MANYACG_VISION_TEST_RUNTIME, MANYACG_VISION_TEST_MODEL_DIR and MANYACG_VISION_TEST_IMAGE")
	}
	engine, err := Init(context.Background(), runtimecfg.VisionConfig{
		Enable:           true,
		Engine:           runtimecfg.VisionEngineTeacher16,
		RuntimePath:      runtimePath,
		ModelDir:         modelDir,
		Workers:          1,
		RescanInterval:   600,
		TimeoutSeconds:   120,
		MaxAttempts:      5,
		IntraOpThreads:   1,
		EnqueueBatchSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	file, err := os.Open(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, _, err := image.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	detections, err := engine.Analyze(context.Background(), img)
	if err != nil {
		t.Fatal(err)
	}
	if len(detections) == 0 {
		t.Fatal("teacher16 returned no detections")
	}
	unified := make(map[string]struct{}, len(unifiedClasses))
	for _, class := range unifiedClasses {
		unified[class.Label] = struct{}{}
	}
	counts := make(map[string]int)
	subjects := make(map[int]int)
	for _, detection := range detections {
		if detection.Detector != "teacher16" || detection.Model != "teacher16" ||
			detection.Kind != detection.Label || detection.Exposure != "" {
			t.Fatalf("unexpected unified detection: %+v", detection)
		}
		if _, ok := unified[detection.Label]; !ok {
			t.Fatalf("label %q is outside the 16-class schema", detection.Label)
		}
		if !validRect(detection.BBox) {
			t.Fatalf("invalid bbox: %+v", detection)
		}
		counts[detection.Label]++
		if detection.SubjectIndex >= 0 {
			subjects[detection.SubjectIndex]++
		}
	}
	for i := range detections {
		for j := i + 1; j < len(detections); j++ {
			if detections[i].Label == detections[j].Label &&
				iou(detections[i].BBox, detections[j].BBox) > 0.95 {
				t.Fatalf("duplicate %s boxes survived NMS: %+v %+v",
					detections[i].Label, detections[i].BBox, detections[j].BBox)
			}
		}
	}
	t.Logf("teacher16 %dx%d: %d boxes, counts=%v, subjects=%v",
		img.Bounds().Dx(), img.Bounds().Dy(), len(detections), counts, subjects)
}
