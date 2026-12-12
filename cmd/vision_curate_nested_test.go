package cmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func TestVisionCurateDoesNotDeduplicateNestedClassesByIoU(t *testing.T) {
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "input.jsonl")
	rulesPath := filepath.Join(dir, "rules.json")
	outputDir := filepath.Join(dir, "out")
	input := `{
		"record_key":"record",
		"file":"index/test/a_regular.webp",
		"file_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"image_width":100,
		"image_height":100,
		"inference":{"models":[
			{"detector":"head","labels":["head"]},
			{"detector":"face","labels":["face"]},
			{"detector":"eye","labels":["eye"]}
		]},
		"detections":[
			{"detector":"head","model":"head@1","label":"head","kind":"head","confidence":0.9,
			 "bbox":{"x1":0.1,"y1":0.1,"x2":0.9,"y2":0.9}},
			{"detector":"face","model":"face@1","label":"face","kind":"face","confidence":0.9,
			 "bbox":{"x1":0.2,"y1":0.2,"x2":0.8,"y2":0.8}},
			{"detector":"eye","model":"eye@1","label":"eye","kind":"eye","confidence":0.9,
			 "bbox":{"x1":0.3,"y1":0.3,"x2":0.4,"y2":0.4}}
		]
	}`
	rules := `{
		"schema_version":"manyacg-vision-curation-v1",
		"reference_threshold":0.3,
		"minimum_boxes":1,
		"classes":[
			{"id":0,"name":"head","sources":["head/head"]},
			{"id":1,"name":"face","sources":["face/face"]},
			{"id":2,"name":"eye","sources":["eye/eye"]}
		],
		"exclude":[]
	}`
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(input)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inputPath, append(compact.Bytes(), '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rulesPath, []byte(rules), 0o644); err != nil {
		t.Fatal(err)
	}

	previous := visionCurateCmdOptions
	defer func() { visionCurateCmdOptions = previous }()
	visionCurateCmdOptions = visionCurateOptions{
		inputPath:        inputPath,
		rulesPath:        rulesPath,
		outputDir:        outputDir,
		thresholds:       []float64{0.3},
		progressInterval: time.Hour,
	}
	command := &cobra.Command{}
	command.SetContext(context.Background())
	if err := runVisionCurate(command, nil); err != nil {
		t.Fatal(err)
	}

	output, err := os.Open(filepath.Join(outputDir, "labels-0.30.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	scanner := bufio.NewScanner(output)
	if !scanner.Scan() {
		t.Fatal("missing curated record")
	}
	var record visionCurateCompactRecord
	if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if len(record.Labels) != 3 {
		t.Fatalf("nested head/face/eye were collapsed: %+v", record.Labels)
	}
}
