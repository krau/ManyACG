package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadVisionCurateRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.json")
	data := `{
		"schema_version": "manyacg-vision-curation-v1",
		"reference_threshold": 0.3,
		"minimum_boxes": 500,
		"classes": [{"id": 0, "name": "head", "sources": ["head/head"]}],
		"exclude": [{"source": "booru/head", "reason": "semantic_duplicate", "detail": "test"}]
	}`
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	rules, classes, sources, err := loadVisionCurateRules(path)
	if err != nil {
		t.Fatal(err)
	}
	if rules.MinimumBoxes != 500 || len(classes) != 1 || classes[0].Name != "head" {
		t.Fatalf("unexpected rules: %+v %+v", rules, classes)
	}
	if sources["head/head"].ID != 0 {
		t.Fatalf("unexpected source map: %+v", sources)
	}
	if err := validateVisionCurateCoverage(map[string]struct{}{
		"head/head":  {},
		"booru/head": {},
	}, rules); err != nil {
		t.Fatal(err)
	}
	if err := validateVisionCurateCoverage(map[string]struct{}{
		"head/head":   {},
		"unknown/new": {},
	}, rules); err == nil {
		t.Fatal("unknown model label should be rejected")
	}
}

func TestLoadVisionCurateRulesRejectsMultipleTeachers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.json")
	data := `{
		"schema_version": "manyacg-vision-curation-v1",
		"reference_threshold": 0.3,
		"minimum_boxes": 500,
		"classes": [{"id": 0, "name": "head", "sources": ["head/head", "booru/head"]}],
		"exclude": []
	}`
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := loadVisionCurateRules(path); err == nil {
		t.Fatal("multiple teachers for one canonical class should be rejected")
	}
}
