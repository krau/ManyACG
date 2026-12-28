package service

import (
	"context"
	"errors"
	"io"
	"sort"

	"github.com/krau/ManyACG/internal/infra/imseek"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/model/query"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/samber/oops"
	"github.com/unvgo/ouid"
)

type PictureSearchHit struct {
	Picture *entity.Picture
	Score   float32 // feature score (0 if phash-only)
	// Source: "phash", "feature", or "both"
	Source string
}

const DefaultDedupMinScore float32 = 0.65

const dedupMinScore float32 = DefaultDedupMinScore

func (s *Service) SearchPicturesByImage(ctx context.Context, imageBytes []byte, phashDistance, limit int) ([]PictureSearchHit, error) {
	return s.SearchPicturesByImageWithMinScore(ctx, imageBytes, phashDistance, limit, 0)
}

func (s *Service) SearchPicturesByImageWithMinScore(ctx context.Context, imageBytes []byte, phashDistance, limit int, minScore float32) ([]PictureSearchHit, error) {
	return s.searchPicturesByImageOrPhash(ctx, imageBytes, "", phashDistance, limit, minScore, false)
}

// SearchPicturesByPhashOrImage uses imseek (requiring imageBytes) when enabled, and falls back
// to phash (reusing precomputedPhash when provided) while propagating DB errors.
func (s *Service) SearchPicturesByPhashOrImage(ctx context.Context, imageBytes []byte, precomputedPhash string, phashDistance, limit int, minScore float32) ([]PictureSearchHit, error) {
	return s.searchPicturesByImageOrPhash(ctx, imageBytes, precomputedPhash, phashDistance, limit, minScore, true)
}

func (s *Service) searchPicturesByImageOrPhash(ctx context.Context, imageBytes []byte, precomputedPhash string, phashDistance, limit int, minScore float32, propagatePhashErr bool) ([]PictureSearchHit, error) {
	if limit <= 0 {
		limit = 10
	}
	if phashDistance < 0 {
		phashDistance = 10
	}

	// Use visual embedding search (pgvector HNSW) when enabled; only fall back to
	// full-table phash scan when imseek is disabled or returns an error.
	if s.imseek != nil && s.imseek.Enabled() && len(imageBytes) > 0 {
		hits, err := s.imseek.Search(ctx, imageBytes, imseek.SearchOpts{Count: limit, MinScore: minScore})
		if err == nil {
			byID := make(map[string]*PictureSearchHit, len(hits))
			for _, h := range hits {
				pic, err := s.resolveImseekHit(ctx, h)
				if err != nil || pic == nil {
					continue
				}
				resolvedID := pic.ID.Hex()
				if existing, ok := byID[resolvedID]; ok {
					if h.Score > existing.Score {
						existing.Score = h.Score
					}
					continue
				}
				byID[resolvedID] = &PictureSearchHit{Picture: pic, Score: h.Score, Source: "feature"}
			}
			out := make([]PictureSearchHit, 0, len(byID))
			for _, hit := range byID {
				out = append(out, *hit)
			}
			sort.SliceStable(out, func(i, j int) bool {
				if out[i].Score != out[j].Score {
					return out[i].Score > out[j].Score
				}
				return out[i].Picture.ID.Hex() < out[j].Picture.ID.Hex()
			})
			if len(out) > limit {
				out = out[:limit]
			}
			return out, nil
		}
		log.Warn("imseek feature search failed, falling back to phash", "err", err)
	}

	hash := precomputedPhash
	if hash == "" && len(imageBytes) > 0 {
		var err error
		hash, err = getPhashFromBytes(imageBytes)
		if err != nil {
			if propagatePhashErr {
				return nil, oops.Wrapf(err, "compute phash")
			}
			return nil, nil
		}
	}
	if hash == "" {
		return nil, nil
	}
	pics, err := s.QueryPicturesByPhash(ctx, query.PicturesPhash{
		Input:    hash,
		Distance: phashDistance,
		Limit:    limit,
	})
	if err != nil {
		log.Warn("phash search failed", "err", err)
		if propagatePhashErr {
			return nil, oops.Wrapf(err, "phash search failed")
		}
		return nil, nil
	}
	out := make([]PictureSearchHit, 0, len(pics))
	for _, p := range pics {
		out = append(out, PictureSearchHit{Picture: p, Source: "phash"})
	}
	return out, nil
}

// FindSimilarPictures finds existing pictures visually similar to pic from other artworks.
// Uses imseek (pgvector HNSW) when enabled and falls back to phash scan otherwise.
func (s *Service) FindSimilarPictures(ctx context.Context, pic *entity.Picture, limit int) ([]*entity.Picture, error) {
	if pic == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}

	if s.imseek != nil && s.imseek.Enabled() {
		data, err := s.loadPictureBytesForImseek(ctx, pic)
		if err != nil {
			log.Warn("imseek dedup load picture failed, falling back to phash", "picture_id", pic.ID, "err", err)
		} else {
			hits, err := s.imseek.Search(ctx, data, imseek.SearchOpts{
				Count:    limit + 10,
				MinScore: dedupMinScore,
			})
			if err == nil {
				seen := make(map[ouid.OUID]struct{}, len(hits))
				out := make([]*entity.Picture, 0, min(limit, len(hits)))
				for _, h := range hits {
					sim, err := s.resolveImseekHit(ctx, h)
					if err != nil || sim == nil || sim.Artwork == nil {
						continue
					}
					if !pic.ArtworkID.IsZero() && sim.ArtworkID == pic.ArtworkID {
						continue
					}
					if _, dup := seen[sim.ID]; dup {
						continue
					}
					seen[sim.ID] = struct{}{}
					out = append(out, sim)
					if len(out) >= limit {
						break
					}
				}
				return out, nil
			}
			log.Warn("imseek dedup search failed, falling back to phash", "picture_id", pic.ID, "err", err)
		}
	}

	if pic.Phash == "" {
		return nil, nil
	}
	similars, err := s.QueryPicturesByPhash(ctx, query.PicturesPhash{
		Input:    pic.Phash,
		Distance: 10,
		Limit:    limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]*entity.Picture, 0, len(similars))
	for _, sim := range similars {
		if !pic.ArtworkID.IsZero() && sim.ArtworkID == pic.ArtworkID {
			continue
		}
		out = append(out, sim)
	}
	return out, nil
}

func (s *Service) IndexPictureForImseek(ctx context.Context, pic *entity.Picture) error {
	if s.imseek == nil || !s.imseek.Enabled() || pic == nil {
		return nil
	}
	data, err := s.loadPictureBytesForImseek(ctx, pic)
	if err != nil {
		return err
	}
	return s.imseek.IndexPicture(ctx, pic.ID, pic.ArtworkID, data)
}

func (s *Service) resolveImseekHit(ctx context.Context, h imseek.Hit) (*entity.Picture, error) {
	oid, err := ouid.FromObjectIDHex(h.PictureID)
	if err != nil {
		return nil, err
	}
	pic, err := s.repos.Picture().GetPictureByID(ctx, oid)
	if err == nil {
		if pic.Artwork == nil || len(pic.Artwork.Pictures) == 0 {
			aw, awErr := s.repos.Artwork().GetArtworkByID(ctx, pic.ArtworkID)
			if awErr == nil {
				pic.Artwork = aw
			} else if pic.Artwork == nil {
				return nil, nil
			}
		}
		return pic, nil
	}
	if !errors.Is(err, errs.ErrRecordNotFound) {
		return nil, err
	}
	// Picture gone: fall back via stored artwork id.
	if h.ArtworkID == "" {
		return nil, nil
	}
	awOID, err := ouid.FromObjectIDHex(h.ArtworkID)
	if err != nil {
		return nil, nil
	}
	aw, err := s.repos.Artwork().GetArtworkByID(ctx, awOID)
	if err != nil {
		return nil, nil
	}
	if len(aw.Pictures) == 0 {
		return nil, nil
	}
	// Prefer first remaining picture; attach artwork for display.
	fallback := aw.Pictures[0]
	fallback.Artwork = aw
	return fallback, nil
}

func (s *Service) DeletePictureFromImseek(ctx context.Context, id ouid.OUID) error {
	if s.imseek == nil || !s.imseek.Enabled() {
		return nil
	}
	return s.imseek.DeletePicture(ctx, id)
}

func (s *Service) loadPictureBytesForImseek(ctx context.Context, pic *entity.Picture) ([]byte, error) {
	info := pic.StorageInfo.Data()
	var detail *shared.StorageDetail
	if info.Regular != nil && !info.Regular.IsZero() {
		detail = info.Regular
	} else if info.Original != nil && !info.Original.IsZero() {
		detail = info.Original
	}
	if detail == nil {
		return nil, oops.New("picture has no regular/original storage")
	}
	f, err := s.StorageGetFile(ctx, *detail)
	if err != nil {
		return nil, oops.Wrapf(err, "get storage file")
	}
	defer f.Close()
	return io.ReadAll(f)
}
