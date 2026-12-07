package service

import (
	"context"

	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/unvgo/ouid"
)

func (s *Service) GetArtistByID(ctx context.Context, id ouid.OUID) (*entity.Artist, error) {
	return s.repos.Artist().GetArtistByID(ctx, id)
}

func (s *Service) QuerySitemapArtists(ctx context.Context, offset, limit int) ([]*dto.SitemapArtist, error) {
	return s.repos.Artist().QuerySitemapArtists(ctx, offset, limit)
}

func (s *Service) CountSitemapArtists(ctx context.Context) (int64, error) {
	return s.repos.Artist().CountSitemapArtists(ctx)
}
