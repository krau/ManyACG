package app

import (
	"context"

	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/unvgo/ouid"
)

func registerArtworkEventVisionHandlers(ctx context.Context, bus repo.EventBus[*dto.ArtworkEventItem], serv *service.Service) {
	if serv == nil || !serv.VisionEnabled() {
		return
	}
	filter := func(payload *dto.ArtworkEventItem) bool {
		return payload != nil && len(payload.Pictures) > 0
	}
	enqueue := func(payload *dto.ArtworkEventItem) {
		if err := serv.EnqueueVisionArtworkPictures(ctx, payload.Pictures); err != nil {
			log.Error("enqueue object detection failed", "artwork_id", payload.ID, "err", err)
		}
	}
	cancel := func(payload *dto.ArtworkEventItem) {
		pictureIDs := make([]ouid.OUID, 0, len(payload.Pictures))
		for _, picture := range payload.Pictures {
			pictureIDs = append(pictureIDs, picture.ID)
		}
		serv.CancelVisionPictures(pictureIDs)
	}
	bus.Subscribe(repo.EventTypeArtworkCreate, enqueue, filter)
	bus.Subscribe(repo.EventTypeArtworkUpdate, enqueue, filter)
	bus.Subscribe(repo.EventTypeArtworkDelete, cancel, filter)
}
