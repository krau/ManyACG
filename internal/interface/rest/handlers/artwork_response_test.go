package handlers

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
)

func TestPictureAnnotationsResponseOmitsInternalFields(t *testing.T) {
	visionResult := &entity.PictureVisionResult{
		PipelineVersion:   "objects-internal",
		Model:             "yolo26m-class16@secret",
		ImageWidth:        1000,
		ImageHeight:       500,
		ObjectCount:       2,
		SubjectCount:      1,
		UnassignedCount:   1,
		ClassMask:         entity.ClassMaskForIDs(0, 15),
		SourceFingerprint: "phash-test",
	}
	objects := []entity.CompactVisionObject{
		{ClassID: 0, SubjectIndex: 0, Confidence: 0.9, X1: 0.1, Y1: 0.2, X2: 0.5, Y2: 0.8},
		{ClassID: 15, SubjectIndex: -1, Confidence: 0.8, X1: 0.1, Y1: 0.8, X2: 0.3, Y2: 0.95},
	}
	response := pictureAnnotationsResponse(&dto.PictureObjectSet{
		Result:  visionResult,
		Objects: objects,
	})
	if response == nil {
		t.Fatal("expected non-nil annotations")
	}
	if response.Total != 2 || response.Subjects != 1 || len(response.Objects) != 2 {
		t.Fatalf("unexpected annotations summary: %+v", response)
	}
	if len(response.Labels) != 2 || response.Labels[0] != "person" || response.Labels[1] != "foot" {
		t.Fatalf("unexpected labels: %v", response.Labels)
	}
	if response.Objects[0].Subject == nil || *response.Objects[0].Subject != 0 {
		t.Fatalf("expected subject=0 on assigned object: %+v", response.Objects[0])
	}
	if response.Objects[1].Subject != nil {
		t.Fatalf("expected nil subject on unassigned object: %+v", response.Objects[1])
	}
	if response.Objects[0].BBox != [4]float32{0.1, 0.2, 0.5, 0.8} {
		t.Fatalf("unexpected bbox: %+v", response.Objects[0].BBox)
	}

	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(encoded)
	for _, forbidden := range []string{
		"pipeline_version", "model", "status", "analyzed_at",
		"width", "height", "unassigned_count", "objects_included",
		"class_id", "display_name",
	} {
		if strings.Contains(raw, `"`+forbidden+`"`) {
			t.Fatalf("annotations leaked internal/duplicate field %q: %s", forbidden, raw)
		}
	}

	// Unprocessed or nil returns nil so ResponsePicture omits annotations.
	if got := pictureAnnotationsResponse(nil); got != nil {
		t.Fatalf("expected nil for unprocessed picture, got %+v", got)
	}
	if got := pictureAnnotationsResponse(&dto.PictureObjectSet{Task: &dto.VisionTaskStatus{Status: "pending"}}); got != nil {
		t.Fatalf("expected nil when only pending task exists, got %+v", got)
	}
}

func TestPictureObjectsResponseStandalone(t *testing.T) {
	picture := &entity.Picture{Width: 1000, Height: 500}
	unprocessed := pictureObjectsResponse(picture, nil)
	if unprocessed.Width != 1000 || unprocessed.Height != 500 || unprocessed.Total != 0 ||
		len(unprocessed.Labels) != 0 || len(unprocessed.Objects) != 0 {
		t.Fatalf("unexpected unprocessed standalone response: %+v", unprocessed)
	}

	result := &entity.PictureVisionResult{
		ImageWidth:   1000,
		ImageHeight:  500,
		ObjectCount:  1,
		SubjectCount: 1,
		ClassMask:    entity.ClassMaskForIDs(3),
	}
	got := pictureObjectsResponse(picture, &dto.PictureObjectSet{
		Result:  result,
		Objects: []entity.CompactVisionObject{{ClassID: 3, SubjectIndex: 0, Confidence: 0.95, X1: 0.2, Y1: 0.1, X2: 0.4, Y2: 0.3}},
	})
	if got.Width != 1000 || got.Height != 500 || got.Total != 1 || got.Subjects != 1 ||
		len(got.Labels) != 1 || got.Labels[0] != "face" || len(got.Objects) != 1 {
		t.Fatalf("unexpected standalone response: %+v", got)
	}
}
