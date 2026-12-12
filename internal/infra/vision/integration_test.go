package vision

import (
	"context"
	"image"
	_ "image/jpeg"
	_ "image/png"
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
