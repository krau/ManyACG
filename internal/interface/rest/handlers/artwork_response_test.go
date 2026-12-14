package handlers

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"gorm.io/datatypes"
)

func TestPictureAnnotationsResponseHasStableCoordinatesAndCounts(t *testing.T) {
	picture := &entity.Picture{Width: 1000, Height: 500}
	visionResult := &entity.PictureVisionResult{
		PipelineVersion:   "objects-test",
		ImageWidth:        1000,
		ImageHeight:       500,
		ObjectCount:       1,
		SubjectCount:      1,
		UnassignedCount:   0,
		AnalyzedAt:        time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC),
		SourceFingerprint: "phash-test",
	}
	object := &entity.PictureObject{
		Detector:     "nudenet",
		Model:        "nudenet_320n@test",
		Label:        "FEET_EXPOSED",
		Kind:         "feet",
		DisplayName:  "Feet Exposed",
		Side:         "unknown",
		Exposure:     "exposed",
		SubjectIndex: 0,
		Confidence:   0.8,
		X1:           0.1,
		Y1:           0.2,
		X2:           0.3,
		Y2:           0.4,
		Attributes:   datatypes.NewJSONType(map[string]any{"coverage": "exposed"}),
	}
	response := pictureAnnotationsResponse(picture, &dto.PictureObjectSet{
		Result:  visionResult,
		Objects: []*entity.PictureObject{object},
	}, true, true)
	if response.SchemaVersion != entity.VisionObjectsSchemaVersion {
		t.Fatalf("schema version = %q", response.SchemaVersion)
	}
	if response.Status != "succeeded" || response.CoordinateSpace != "normalized-0-1" {
		t.Fatalf("unexpected annotation metadata: %+v", response)
	}
	if response.PipelineVersion != "objects-test" || response.AnalyzedAt == nil {
		t.Fatalf("unexpected result metadata: %+v", response)
	}
	if !response.ObjectsIncluded || response.Objects == nil || len(*response.Objects) != 1 {
		t.Fatalf("objects were not included: %+v", response)
	}
	if response.Counts.Total != 1 || response.Counts.SubjectCount != 1 ||
		response.Counts.ByKind["feet"] != 1 || response.Counts.ByLabel["FEET_EXPOSED"] != 1 {
		t.Fatalf("unexpected counts: %+v", response.Counts)
	}
	bbox := (*response.Objects)[0].BBox
	if bbox.Normalized.X != 0.1 || bbox.Normalized.Width != 0.2 ||
		bbox.Normalized.CenterX != 0.2 {
		t.Fatalf("unexpected normalized bbox: %+v", bbox.Normalized)
	}
	if bbox.Pixel.X != 100 || bbox.Pixel.Width != 200 || bbox.Pixel.CenterX != 200 {
		t.Fatalf("unexpected pixel bbox: %+v", bbox.Pixel)
	}
	if (*response.Objects)[0].Attributes["coverage"] != "exposed" {
		t.Fatalf("attributes were not preserved: %+v", (*response.Objects)[0].Attributes)
	}
}

func TestPictureAnnotationsSummaryAndJobState(t *testing.T) {
	picture := &entity.Picture{Width: 1000, Height: 500}
	visionResult := &entity.PictureVisionResult{
		PipelineVersion: "objects-old",
		ImageWidth:      1000,
		ImageHeight:     500,
		ObjectCount:     2,
		SubjectCount:    1,
		AnalyzedAt:      time.Now(),
	}
	response := pictureAnnotationsResponse(picture, &dto.PictureObjectSet{
		Task:   &dto.VisionTaskStatus{Status: "pending", Attempts: 1},
		Result: visionResult,
	}, false, true)
	if response.Status != "pending" || response.PipelineVersion != "objects-old" {
		t.Fatalf("unexpected pending response: %+v", response)
	}
	if response.ObjectsIncluded || response.Objects != nil {
		t.Fatalf("summary unexpectedly included objects: %+v", response)
	}
	if response.Counts.Total != 2 || response.Counts.SubjectCount != 1 {
		t.Fatalf("summary counts = %+v", response.Counts)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"objects"`) {
		t.Fatalf("summary unexpectedly contained object rows: %s", encoded)
	}
	if strings.Contains(string(encoded), `"by_kind"`) ||
		strings.Contains(string(encoded), `"by_label"`) ||
		strings.Contains(string(encoded), `"by_detector"`) {
		t.Fatalf("summary unexpectedly contained breakdown maps when objects_included is false: %s", encoded)
	}
}

func TestPictureAnnotationsUnavailable(t *testing.T) {
	response := pictureAnnotationsResponse(&entity.Picture{Width: 10, Height: 20}, nil, true, false)
	if response.Status != "unavailable" || response.ObjectsIncluded || response.Objects != nil {
		t.Fatalf("unexpected unavailable response: %+v", response)
	}
	if response.Counts.ByKind != nil || response.Counts.ByLabel != nil || response.Counts.ByDetector != nil {
		t.Fatalf("unavailable breakdown maps should be omitted: %+v", response.Counts)
	}
}
