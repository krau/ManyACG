package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsVisionRegularImage(t *testing.T) {
	cases := map[string]bool{
		"index/pixiv/1/a_regular.webp":       true,
		"index/pixiv/1/a_regular.avif":       true,
		"index/thumb/pixiv/1/a_thumb.avif":   false,
		"index/pixiv/1/a_thumb.webp":         false,
		"index/pixiv/1/a_regular-thumb.webp": false,
	}
	for path, expected := range cases {
		if actual := isVisionRegularImage(path); actual != expected {
			t.Fatalf("isVisionRegularImage(%q) = %v, want %v", path, actual, expected)
		}
	}
}

func TestLoadVisionExportResumeTruncatesPartialLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "predictions.jsonl")
	valid := `{"file":"index/pixiv/1/a_regular.webp","file_sha256":"` + strings.Repeat("a", 64) + `"}` + "\n"
	partial := `{"file":"index/pixiv/1/b_regular.webp"`
	if err := os.WriteFile(path, []byte(valid+partial), 0o644); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	state, err := loadVisionExportResume(path, &log)
	if err != nil {
		t.Fatal(err)
	}
	if state.records != 1 {
		t.Fatalf("resume records = %d, want 1", state.records)
	}
	if _, ok := state.files["index/pixiv/1/a_regular.webp"]; !ok {
		t.Fatal("valid file was not loaded")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != valid {
		t.Fatalf("partial line was not truncated: %q", data)
	}
	if !strings.Contains(log.String(), "truncated incomplete trailing line") {
		t.Fatalf("missing truncation log: %q", log.String())
	}
}
