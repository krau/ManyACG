package repo

import (
	"context"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/unvgo/ouid"
)

type CachedArtwork interface {
	CreateCachedArtwork(ctx context.Context, cachedArt *entity.CachedArtwork) (*entity.CachedArtwork, error)
	ResetPostingCachedArtworkStatus(ctx context.Context) error
	TryMarkPosting(ctx context.Context, sourceURL string) (bool, error)
	TryMarkPostingFrom(ctx context.Context, sourceURL string, from shared.ArtworkStatus) (bool, error)
	RollbackPosting(ctx context.Context, sourceURL string) error
	UpdateCachedArtworkStatusByURL(ctx context.Context, sourceURL string, status shared.ArtworkStatus) error
	DeleteCachedArtworkByID(ctx context.Context, id ouid.OUID) error
	DeleteCachedArtworkIfNotPosting(ctx context.Context, sourceURL string) error
	GetCachedArtworkByURL(ctx context.Context, url string) (*entity.CachedArtwork, error)
	SaveCachedArtwork(ctx context.Context, artwork *entity.CachedArtwork) (*entity.CachedArtwork, error)
}
