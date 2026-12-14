package handlers

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
)

func TestPictureAnnotationsResponseHasCompactCoordinatesAndCounts(t *testing.T) {
	picture := &entity.Picture{Width: 1000, Height: 500}
	visionResult := &entity.PictureVisionResult{
		PipelineVersion:   "objects-test",
		Model:             "yolo26m-class16@test",
		ImageWidth:        1000,
		ImageHeight:       500,
		ObjectCount:       1,
		SubjectCount:      1,
		UnassignedCount:   0,
		AnalyzedAt:        time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC),
		SourceFingerprint: "phash-test",
	}
	object := entity.CompactVisionObject{
		ClassID:      15, // foot
		SubjectIndex: 0,
		Confidence:   0.8,
		X1:           0.1,
		Y1:           0.2,
		X2:           0.3,
		Y2:           0.4,
	}
	response := pictureAnnotationsResponse(picture, &dto.PictureObjectSet{
		Result:  visionResult,
		Objects: []entity.CompactVisionObject{object},
	}, true, true)
	if response == nil {
		t.Fatal("expected non-nil response")
	}
	if response.Status != "succeeded" || response.Model != "yolo26m-class16@test" {
		t.Fatalf("unexpected annotation metadata: %+v", response)
	}
	if response.PipelineVersion != "objects-test" || response.AnalyzedAt == nil {
		t.Fatalf("unexpected result metadata: %+v", response)
	}
	if !response.ObjectsIncluded || response.Objects == nil || len(*response.Objects) != 1 {
		t.Fatalf("objects were not included: %+v", response)
	}
	if response.Counts.Total != 1 || response.Counts.SubjectCount != 1 ||
		response.Counts.ByLabel["foot"] != 1 {
		t.Fatalf("unexpected counts: %+v", response.Counts)
	}
	gotObj := (*response.Objects)[0]
	if gotObj.ClassID != 15 || gotObj.Label != "foot" || gotObj.DisplayName != "Foot" {
		t.Fatalf("unexpected object class: %+v", gotObj)
	}
	if gotObj.BBox != [4]float32{0.1, 0.2, 0.3, 0.4} {
		t.Fatalf("unexpected bbox: %+v", gotObj.BBox)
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
	if response == nil || response.Status != "pending" || response.PipelineVersion != "objects-old" {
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
	if strings.Contains(string(encoded), `"objects"`) || strings.Contains(string(encoded), `"by_label"`) {
		t.Fatalf("summary unexpectedly contained objects or by_label: %s", encoded)
	}

	// Unprocessed summary returns nil so annotations can be omitted in list responses.
	if got := pictureAnnotationsResponse(picture, nil, false, true); got != nil {
		t.Fatalf("unprocessed summary should be nil, got %+v", got)
	}
}

func TestPictureAnnotationsUnavailable(t *testing.T) {
	response := pictureAnnotationsResponse(&entity.Picture{Width: 10, Height: 20}, nil, true, false)
	if response == nil || response.Status != "unavailable" || response.ObjectsIncluded || response.Objects != nil {
		t.Fatalf("unexpected unavailable response: %+v", response)
	}
	if response.Counts.ByLabel != nil {
		t.Fatalf("unavailable breakdown map should be nil: %+v", response.Counts)
	}
}
