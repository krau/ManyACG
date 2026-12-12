package repo

import (
	"context"
	"errors"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/unvgo/ouid"
)

var ErrVisionResultStale = errors.New("vision result is stale")

type VisionPictureSource struct {
	PictureID         ouid.OUID
	SourceFingerprint string
}

func VisionSourceFingerprint(phash, original string) string {
	if phash != "" {
		return phash
	}
	return original
}

type Vision interface {
	GetVisionPictureSources(ctx context.Context, pipelineVersion string, after ouid.OUID, limit int) ([]VisionPictureSource, ouid.OUID, error)
	CompletePictureAnalysis(ctx context.Context, pictureID ouid.OUID, pipelineVersion, sourceFingerprint string, result *entity.PictureVisionResult, objects []*entity.PictureObject) error
	GetPictureVisionResultsByPictureIDs(ctx context.Context, pictureIDs []ouid.OUID) ([]*entity.PictureVisionResult, error)
	GetPictureObjectsByPictureIDs(ctx context.Context, pictureIDs []ouid.OUID) ([]*entity.PictureObject, error)
}
