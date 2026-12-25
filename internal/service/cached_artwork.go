package service

import (
	"context"
	"errors"

	"github.com/krau/ManyACG/internal/model/converter"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
)

func (s *Service) DeleteCachedArtworkByURL(ctx context.Context, sourceURL string) error {
	return s.repos.CachedArtwork().DeleteCachedArtworkIfNotPosting(ctx, sourceURL)
}

func (s *Service) GetOrFetchCachedArtwork(ctx context.Context, sourceURL string) (*entity.CachedArtwork, error) {
	cached, err := s.repos.CachedArtwork().GetCachedArtworkByURL(ctx, sourceURL)
	if err == nil {
		return cached, nil
	}
	fetched, err := s.GetArtworkInfo(ctx, sourceURL)
	if err != nil {
		return nil, err
	}
	cached, err = s.repos.CachedArtwork().GetCachedArtworkByURL(ctx, fetched.SourceURL)
	if err == nil {
		return cached, nil
	}
	ent := converter.DtoFetchedArtworkToEntityCached(fetched)
	created, err := s.repos.CachedArtwork().CreateCachedArtwork(ctx, ent)
	if err != nil {
		// Handle concurrent uncached fetches racing on unique source_url.
		if existing, getErr := s.repos.CachedArtwork().GetCachedArtworkByURL(ctx, fetched.SourceURL); getErr == nil {
			return existing, nil
		}
		return nil, err
	}
	return created, nil
}

func (s *Service) UpdateCachedArtworkStatusByURL(ctx context.Context, sourceURL string, status shared.ArtworkStatus) error {
	return s.repos.CachedArtwork().UpdateCachedArtworkStatusByURL(ctx, sourceURL, status)
}

func (s *Service) GetCachedArtworkByURL(ctx context.Context, sourceURL string) (*entity.CachedArtwork, error) {
	return s.repos.CachedArtwork().GetCachedArtworkByURL(ctx, sourceURL)
}

func (s *Service) UpdateCachedArtwork(ctx context.Context, data *entity.CachedArtworkData) error {
	cachedArt, err := s.repos.CachedArtwork().GetCachedArtworkByURL(ctx, data.SourceURL)
	if err != nil {
		return err
	}
	cachedArt.Artwork = datatypes.NewJSONType(data)
	_, err = s.repos.CachedArtwork().SaveCachedArtwork(ctx, cachedArt)
	return err
}

func (s *Service) CreateCachedArtwork(ctx context.Context, ent *entity.CachedArtwork) (*entity.CachedArtwork, error) {
	return s.repos.CachedArtwork().CreateCachedArtwork(ctx, ent)
}

func (s *Service) HideCachedArtworkPicture(ctx context.Context, cachedArt *entity.CachedArtwork, picIndex int) error {
	data := cachedArt.Artwork.Data()
	for _, pic := range data.Pictures {
		if pic.OrderIndex == uint(picIndex) {
			pic.Hidden = true
		}
	}
	cachedArt.Artwork = datatypes.NewJSONType(data)
	_, err := s.repos.CachedArtwork().SaveCachedArtwork(ctx, cachedArt)
	return err
}

// resetCachedArtworkOnDeleteTx resets CachedArtwork back to cached state inside a delete transaction,
// clearing stale storage/channel references and rotating CachedArtworkData.ID so a subsequent
// force_undelete republish cannot collide with async search-index delete events.
func resetCachedArtworkOnDeleteTx(ctx context.Context, repos repo.Repositories, sourceURL string) error {
	cached, err := repos.CachedArtwork().GetCachedArtworkByURL(ctx, sourceURL)
	if err != nil {
		if errors.Is(err, errs.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if cached == nil {
		return nil
	}
	cached.Status = shared.ArtworkStatusCached
	if data := cached.Artwork.Data(); data != nil {
		data.ID = ouid.New().Hex()
		data.ChannelPublishFingerprint = ""
		for _, p := range data.Pictures {
			if p != nil {
				p.StorageInfo = shared.ZeroStorageInfo
				p.TelegramInfo.Messages = nil
			}
		}
		for _, u := range data.UgoiraMetas {
			if u != nil {
				u.OriginalStorage = shared.ZeroStorageDetail
				u.TelegramInfo.Messages = nil
			}
		}
		for _, v := range data.Videos {
			if v != nil {
				v.OriginalStorage = shared.ZeroStorageDetail
				v.TelegramInfo.Messages = nil
			}
		}
		cached.Artwork = datatypes.NewJSONType(data)
	}
	_, err = repos.CachedArtwork().SaveCachedArtwork(ctx, cached)
	return err
}
