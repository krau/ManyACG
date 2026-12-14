package service

import (
	"testing"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/vision"
	"github.com/krau/ManyACG/internal/infra/visionqueue"
)

func TestVisionInferenceDisabledStillAttachesQueue(t *testing.T) {
	queue := visionqueue.New()
	serv := NewService(nil, nil, nil, nil, nil, runtimecfg.StorageConfig{},
		WithVision(vision.Disabled(), 0), WithVisionQueue(queue))
	if serv.VisionEnabled() {
		t.Fatal("disabled service reported inference enabled")
	}
	if serv.VisionQueue() != queue {
		t.Fatal("vision queue was not attached")
	}
}
