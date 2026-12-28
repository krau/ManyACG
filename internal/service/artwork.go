package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/duke-git/lancet/v2/slice"
	"github.com/duke-git/lancet/v2/validator"
	"github.com/krau/ManyACG/internal/infra/search"
	"github.com/krau/ManyACG/internal/model/command"
	"github.com/krau/ManyACG/internal/model/converter"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/model/query"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/strutil"
	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
)

func (s *Service) CreateArtwork(ctx context.Context, cmd *command.ArtworkCreation) (*entity.Artwork, error) {
	awExist, err := s.repos.Artwork().GetArtworkByURL(ctx, cmd.SourceURL)
	if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
		return nil, err
	}
	if awExist != nil {
		return nil, errs.ErrArtworkAlreadyExist
	}
	if !cmd.ForceUndelete && s.repos.DeletedRecord().CheckDeletedByURL(ctx, cmd.SourceURL) {
		return nil, errs.ErrArtworkDeleted
	}
	err = s.repos.Transaction(ctx, func(repos repo.Repositories) error {
		if cmd.ForceUndelete {
			if err := repos.DeletedRecord().DeleteDeletedByURL(ctx, cmd.SourceURL); err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
				return err
			}
		}
		// 创建或复用 artist
		var artistID ouid.OUID
		if !cmd.ArtistID.IsZero() {
			atsEnt, err := repos.Artist().GetArtistByID(ctx, cmd.ArtistID)
			if err != nil {
				return err
			}
			artistID = atsEnt.ID
		} else {
			artistType := cmd.ArtistType
			if artistType == "" {
				artistType = cmd.SourceType
			}
			s.artistUpsertMu.Lock()
			atsEnt, err := repos.Artist().GetArtistByUID(ctx, cmd.Artist.UID, artistType)
			if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
				s.artistUpsertMu.Unlock()
				return err
			}
			if atsEnt != nil {
				changed := false
				if !cmd.Artist.PreserveExistingName && cmd.Artist.Name != "" && atsEnt.Name != cmd.Artist.Name {
					atsEnt.Name = cmd.Artist.Name
					changed = true
				}
				if cmd.Artist.Username != "" && atsEnt.Username != cmd.Artist.Username {
					atsEnt.Username = cmd.Artist.Username
					changed = true
				}
				if changed {
					if err := repos.Artist().UpdateArtist(ctx, atsEnt); err != nil {
						s.artistUpsertMu.Unlock()
						return err
					}
				}
				artistID = atsEnt.ID
			} else {
				atsEnt = &entity.Artist{
					Type:     artistType,
					UID:      cmd.Artist.UID,
					Username: cmd.Artist.Username,
					Name:     cmd.Artist.Name,
				}
				res, err := repos.Artist().CreateArtist(ctx, atsEnt)
				if err != nil {
					s.artistUpsertMu.Unlock()
					return err
				}
				artistID = *res
			}
			s.artistUpsertMu.Unlock()
		}
		// 创建 tags
		tagEnts := make([]*entity.Tag, 0, len(cmd.Tags))
		tagsStr := slice.Unique(cmd.Tags)
		for _, tag := range tagsStr {
			tagEnt, err := repos.Tag().GetTagByNameWithAlias(ctx, tag)
			if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
				return err
			}
			if tagEnt != nil {
				if tagEnt.Alias == nil {
					tagEnt.Alias = []entity.TagAlias{}
				}
				tagEnts = append(tagEnts, tagEnt)
				continue
			}
			tagEnt = &entity.Tag{
				Name:  tag,
				Alias: []entity.TagAlias{},
			}
			res, err := repos.Tag().CreateTag(ctx, tagEnt)
			if err != nil {
				return err
			}
			tagEnts = append(tagEnts, res)
		}
		// 创建 artwork
		awEnt := &entity.Artwork{
			ID:          cmd.ID,
			Title:       cmd.Title,
			Description: cmd.Description,
			R18:         cmd.R18,
			SourceType:  cmd.SourceType,
			SourceURL:   cmd.SourceURL,
			ArtistID:    artistID,
			Tags:        tagEnts,
		}
		pics := make([]*entity.Picture, 0, len(cmd.Pictures))
		for _, pic := range cmd.Pictures {
			pics = append(pics, &entity.Picture{
				OrderIndex:   pic.Index,
				ArtworkID:    awEnt.ID,
				Thumbnail:    pic.Thumbnail,
				Original:     pic.Original,
				Width:        pic.Width,
				Height:       pic.Height,
				Phash:        pic.Phash,
				ThumbHash:    pic.ThumbHash,
				TelegramInfo: datatypes.NewJSONType(pic.TelegramInfo),
				StorageInfo:  datatypes.NewJSONType(pic.StorageInfo),
			})
		}
		awEnt.Pictures = pics

		if len(cmd.UgoiraMetas) > 0 {
			// Ugoira metas
			for _, ugoira := range cmd.UgoiraMetas {
				ugoiraData := &entity.UgoiraMeta{
					OrderIndex:      ugoira.Index,
					Data:            datatypes.NewJSONType(ugoira.Data),
					OriginalStorage: datatypes.NewJSONType(ugoira.OriginalStorage),
					TelegramInfo:    datatypes.NewJSONType(ugoira.TelegramInfo),
				}
				awEnt.UgoiraMetas = append(awEnt.UgoiraMetas, ugoiraData)
			}
		}
		if len(cmd.Videos) > 0 {
			// Videos
			for _, video := range cmd.Videos {
				videoData := &entity.Video{
					OrderIndex:      video.Index,
					URL:             video.URL,
					Width:           video.Width,
					Height:          video.Height,
					Duration:        video.DurationMs,
					Poster:          video.Poster,
					MimeType:        video.MimeType,
					TelegramInfo:    datatypes.NewJSONType(video.TelegramInfo),
					OriginalStorage: datatypes.NewJSONType(video.OriginalStorage),
				}
				awEnt.Videos = append(awEnt.Videos, videoData)
			}
		}

		_, err = repos.Artwork().CreateArtwork(ctx, awEnt)
		if err != nil {
			return err
		}
		// update cached artwork status when a cached row exists
		cached, err := repos.CachedArtwork().GetCachedArtworkByURL(ctx, cmd.SourceURL)
		if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
			return err
		}
		if cached != nil {
			cached.Status = shared.ArtworkStatusPosted
			if _, err = repos.CachedArtwork().SaveCachedArtwork(ctx, cached); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	created, err := s.repos.Artwork().GetArtworkByURL(ctx, cmd.SourceURL)
	if err != nil {
		return nil, err
	}

	return created, nil
}

func (s *Service) UpdateArtworkR18ByURL(ctx context.Context, sourceURL string, r18 bool) error {
	awEnt, err := s.repos.Artwork().GetArtworkByURL(ctx, sourceURL)
	if err != nil {
		return err
	}
	return s.repos.Artwork().UpdateArtworkByMap(ctx, awEnt.ID, map[string]any{"r18": r18})
}

func (s *Service) UpdateArtworkR18ByID(ctx context.Context, id ouid.OUID, r18 bool) error {
	return s.repos.Artwork().UpdateArtworkByMap(ctx, id, map[string]any{"r18": r18})
}

func updateArtworkTagsTx(ctx context.Context, repos repo.Repositories, artworkID ouid.OUID, tags []string) error {
	uniTags := slice.Unique(tags)
	tagEnts := make([]*entity.Tag, 0, len(uniTags))
	for _, tag := range uniTags {
		tagEnt, err := repos.Tag().GetTagByNameWithAlias(ctx, tag)
		if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
			return err
		}
		if tagEnt != nil {
			tagEnts = append(tagEnts, tagEnt)
			continue
		}
		tagEnt = &entity.Tag{
			Name: tag,
		}
		res, err := repos.Tag().CreateTag(ctx, tagEnt)
		if err != nil {
			return err
		}
		tagEnts = append(tagEnts, res)
	}
	slices.SortFunc(tagEnts, func(i, j *entity.Tag) int {
		iIsChinese := validator.ContainChinese(i.Name)
		jIsChinese := validator.ContainChinese(j.Name)
		if iIsChinese && !jIsChinese {
			return 1
		}
		if !iIsChinese && jIsChinese {
			return -1
		}
		return 0
	})
	return repos.Artwork().UpdateArtworkTags(ctx, artworkID, tagEnts)
}

func (s *Service) UpdateArtworkTagsByURL(ctx context.Context, sourceURL string, tags []string) error {
	awEnt, err := s.repos.Artwork().GetArtworkByURL(ctx, sourceURL)
	if err != nil {
		return err
	}
	return s.repos.Transaction(ctx, func(repos repo.Repositories) error {
		return updateArtworkTagsTx(ctx, repos, awEnt.ID, tags)
	})
}

func (s *Service) GetArtworkByURL(ctx context.Context, sourceURL string) (*entity.Artwork, error) {
	return s.repos.Artwork().GetArtworkByURL(ctx, sourceURL)
}

func (s *Service) DeleteArtworkByURL(ctx context.Context, sourceURL string) error {
	awEnt, err := s.repos.Artwork().GetArtworkByURL(ctx, sourceURL)
	if err != nil {
		return err
	}
	return s.repos.Transaction(ctx, func(repos repo.Repositories) error {
		err := repos.DeletedRecord().CreateDeletedRecord(ctx, &entity.DeletedRecord{
			SourceURL: sourceURL,
		})
		if err != nil {
			return err
		}
		if err := repos.Artwork().DeleteArtworkByID(ctx, awEnt.ID); err != nil {
			return err
		}
		return resetCachedArtworkOnDeleteTx(ctx, repos, sourceURL)
	})
}

func (s *Service) GetArtworkByID(ctx context.Context, id ouid.OUID) (*entity.Artwork, error) {
	return s.repos.Artwork().GetArtworkByID(ctx, id)
}

func (s *Service) DeleteArtworkByID(ctx context.Context, id ouid.OUID) error {
	awEnt, err := s.repos.Artwork().GetArtworkByID(ctx, id)
	if err != nil {
		return err
	}
	return s.repos.Transaction(ctx, func(repos repo.Repositories) error {
		err := repos.DeletedRecord().CreateDeletedRecord(ctx, &entity.DeletedRecord{
			SourceURL: awEnt.SourceURL,
		})
		if err != nil {
			return err
		}
		if err := repos.Artwork().DeleteArtworkByID(ctx, id); err != nil {
			return err
		}
		return resetCachedArtworkOnDeleteTx(ctx, repos, awEnt.SourceURL)
	})
}

func (s *Service) UpdateArtworkTitleByURL(ctx context.Context, sourceURL, title string) error {
	awEnt, err := s.repos.Artwork().GetArtworkByURL(ctx, sourceURL)
	if err != nil {
		return err
	}
	return s.repos.Artwork().UpdateArtworkByMap(ctx, awEnt.ID, map[string]any{"title": title})
}

func (s *Service) QueryArtworks(ctx context.Context, que query.ArtworksDB) ([]*entity.Artwork, error) {
	return s.repos.Artwork().QueryArtworks(ctx, que)
}

func (s *Service) QuerySitemapArtworks(ctx context.Context, offset, limit int) ([]*entity.Artwork, error) {
	return s.repos.Artwork().QuerySitemapArtworks(ctx, offset, limit)
}

type ArtworkQueryParams struct {
	R18        int
	ArtistID   string
	Tag        string
	Keyword    string
	Random     bool
	HasPicture bool
	Limit      int
	Offset     int
}

// keyword 使用逗号连接 OR, 竖线分隔 AND 组。
func (s *Service) ResolveArtworkDBQuery(ctx context.Context, params ArtworkQueryParams) (query.ArtworksDB, error) {
	dbQuery := query.ArtworksDB{
		R18:        shared.R18TypeFromInt(params.R18),
		HasPicture: params.HasPicture,
		Random:     params.Random,
		Limit:      params.Limit,
		Offset:     params.Offset,
	}
	if params.ArtistID != "" {
		parsed, err := ouid.FromObjectIDHex(params.ArtistID)
		if err != nil {
			return dbQuery, fmt.Errorf("invalid artist id %q: %w", params.ArtistID, err)
		}
		dbQuery.ArtistID = parsed
	}
	if params.Tag != "" {
		tagEntity, err := s.GetTagByNameWithAlias(ctx, params.Tag)
		switch {
		case errors.Is(err, errs.ErrRecordNotFound):
			return dbQuery, errs.ErrTagNotFound
		case err != nil:
			return dbQuery, fmt.Errorf("resolve tag %q: %w", params.Tag, err)
		}
		dbQuery.Tags = [][]ouid.OUID{{tagEntity.ID}}
	}
	if keywords := strutil.ParseTo2DArray(params.Keyword, ",", "|"); len(keywords) > 0 {
		dbQuery.Keywords = keywords
	}
	return dbQuery, nil
}

func (s *Service) QueryArtworksFiltered(ctx context.Context, params ArtworkQueryParams) ([]*entity.Artwork, error) {
	dbQuery, err := s.ResolveArtworkDBQuery(ctx, params)
	if err != nil {
		return nil, err
	}
	return s.QueryArtworks(ctx, dbQuery)
}

// GetArtworksByIDs 批量加载作品实体(含媒体与标签预载)。
func (s *Service) GetArtworksByIDs(ctx context.Context, ids []ouid.OUID) ([]*entity.Artwork, error) {
	return s.repos.Artwork().GetArtworksByIDs(ctx, ids)
}

func (s *Service) FindSimilarArtworks(ctx context.Context, que *query.ArtworkSimilar) ([]*entity.Artwork, error) {
	if s.searcher == nil {
		return nil, search.ErrNotEnabled
	}
	result, err := s.searcher.FindSimilarArtworks(ctx, que)
	if err != nil {
		return nil, fmt.Errorf("find similar artworks failed: %w", err)
	}
	if len(result.IDs) == 0 {
		return []*entity.Artwork{}, nil
	}
	artworks, err := s.repos.Artwork().GetArtworksByIDs(ctx, result.IDs)
	if err != nil {
		return nil, fmt.Errorf("get artworks by ids failed: %w", err)
	}
	return artworks, nil
}

func (s *Service) SearchArtworks(ctx context.Context, que *query.ArtworkSearch) ([]*entity.Artwork, error) {
	if s.searcher == nil {
		return nil, search.ErrNotEnabled
	}
	result, err := s.searcher.SearchArtworks(ctx, que)
	if err != nil {
		return nil, fmt.Errorf("search artworks failed: %w", err)
	}
	if len(result.IDs) == 0 {
		return []*entity.Artwork{}, nil
	}
	artworks, err := s.repos.Artwork().GetArtworksByIDs(ctx, result.IDs)
	if err != nil {
		return nil, fmt.Errorf("get artworks by ids failed: %w", err)
	}
	return artworks, nil
}

func (s *Service) ReIndexArtworks(ctx context.Context, ids []ouid.OUID) error {
	if s.indexer == nil {
		return search.ErrNotEnabled
	}
	artworks, err := s.repos.Artwork().GetArtworksByIDs(ctx, ids)
	if err != nil {
		return fmt.Errorf("get artworks by ids failed: %w", err)
	}
	docs := make([]*dto.ArtworkSearchDocument, 0, len(artworks))
	for _, aw := range artworks {
		doc := converter.EntityArtworkToSearchDocument(aw)
		docs = append(docs, doc)
	}
	err = s.indexer.AddDocuments(ctx, docs)
	if err != nil {
		return fmt.Errorf("add documents to searcher failed: %w", err)
	}
	return nil
}

func (s *Service) CountArtworks(ctx context.Context, que query.ArtworksDB) (int64, error) {
	return s.repos.Artwork().CountArtworks(ctx, que)
}
