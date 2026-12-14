package vision

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
)

func TestPipelineVersionIsDeterministicAndConfigurationSensitive(t *testing.T) {
	cfg := runtimecfg.VisionConfig{
		Enable:  true,
		Engine:  runtimecfg.VisionEngineManyACG,
		Workers: 1,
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
	cfg.ManyACG.Threshold = 0.3
	changed, err := PipelineVersion(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if changed == first {
		t.Fatalf("pipeline version did not change with threshold: %q", first)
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

func TestPipelineVersionChangesWithResolvedModelFileSHA256(t *testing.T) {
	dir := t.TempDir()
	modelA := filepath.Join(dir, "a.onnx")
	modelB := filepath.Join(dir, "b.onnx")
	if err := os.WriteFile(modelA, []byte("model-v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelB, []byte("model-v3"), 0o600); err != nil {
		t.Fatal(err)
	}
	shaA, err := fileSHA256(modelA)
	if err != nil {
		t.Fatal(err)
	}
	shaB, err := fileSHA256(modelB)
	if err != nil {
		t.Fatal(err)
	}
	cfg := runtimecfg.VisionConfig{
		Enable: true,
		Engine: runtimecfg.VisionEngineManyACG,
	}
	specA, err := manyACGSpec(cfg)
	if err != nil {
		t.Fatal(err)
	}
	specA.Revision = shaA
	specB := specA
	specB.Revision = shaB

	versionA := pipelineVersionForSpecs(cfg, []modelSpec{specA})
	versionB := pipelineVersionForSpecs(cfg, []modelSpec{specB})
	if versionA == versionB {
		t.Fatalf("pipeline version did not change when model file hash changed: %q", versionA)
	}
	if specA.Version() == specB.Version() {
		t.Fatalf("model spec version did not include file revision: %q", specA.Version())
	}
}

func TestNormalizeRectClipsAndConvertsCoordinates(t *testing.T) {
	got := normalizeRect(Rect{X1: -10, Y1: 20, X2: 60, Y2: 120}, 100, 100)
	if got.X1 != 0 || got.Y1 != 0.2 || got.X2 != 0.6 || got.Y2 != 1 {
		t.Fatalf("unexpected normalized rect: %+v", got)
	}
}
