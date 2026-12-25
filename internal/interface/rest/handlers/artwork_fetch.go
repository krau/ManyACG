package handlers

import (
	"errors"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/rest/common"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/unvgo/ouid"
)

const (
	fetchCacheIDPrefix = "rest:cache:"
	fetchCacheIDTTL    = 7 * 24 * time.Hour
)

func fetchCacheKVKey(cacheID string) string {
	return fetchCacheIDPrefix + cacheID
}

type RequestFetchArtwork struct {
	URL     string `query:"url" form:"url" json:"url" validate:"required" message:"url is required and must be a valid url"`
	Refresh bool   `query:"refresh" form:"refresh" json:"refresh"`
}

type ResponseFetchArtwork struct {
	CacheID           string                       `json:"cache_id"`
	PublishStatus     string                       `json:"publish_status"`
	ExistingArtworkID string                       `json:"existing_artwork_id,omitempty"`
	DeletedAt         string                       `json:"deleted_at,omitempty"`
	Title             string                       `json:"title"`
	Description       string                       `json:"description"`
	SourceURL         string                       `json:"source_url"`
	R18               bool                         `json:"r18"`
	Tags              []string                     `json:"tags"`
	Artist            *ResponseFetchedArtist       `json:"artist"`
	SourceType        shared.SourceType            `json:"source_type"`
	Pictures          []*ResponseFetchedPicture    `json:"pictures"`
	Videos            []*ResponseFetchedVideo      `json:"videos,omitempty"`
	UgoiraMetas       []*ResponseFetchedUgoiraMeta `json:"ugoira_metas,omitempty"`
}

type ResponseFetchedArtist struct {
	Name     string `json:"name"`
	Username string `json:"username"`
	UID      string `json:"uid"`
}

type ResponseFetchedPicture struct {
	Width           uint   `json:"width"`
	Height          uint   `json:"height"`
	Index           uint   `json:"index"`
	Thumbnail       string `json:"thumbnail"`
	Original        string `json:"original"`
	FileName        string `json:"file_name"`
	SuspiciousPromo bool   `json:"suspicious_promo"`
	PreviewPath     string `json:"preview_path,omitempty"`
}

type ResponseFetchedVideo struct {
	URL      string `json:"url"`
	Poster   string `json:"poster"`
	MimeType string `json:"mime_type"`
	Index    uint   `json:"index"`
	Width    uint   `json:"width"`
	Height   uint   `json:"height"`
	Duration uint   `json:"duration"`
}

type ResponseFetchedUgoiraMeta struct {
	Data  shared.UgoiraMetaData `json:"data"`
	Index uint                  `json:"index"`
}

func fetchArtworkResponse(
	cacheID string,
	art *entity.CachedArtwork,
	serv *service.Service,
	existing *entity.Artwork,
	deleted *entity.DeletedRecord,
) *ResponseFetchArtwork {
	publishStatus := "unposted"
	existingID := ""
	deletedAt := ""

	if existing != nil {
		publishStatus = "posted"
		existingID = existing.ID.Hex()
	} else if art.Status == shared.ArtworkStatusPosting {
		publishStatus = "posting"
	} else if deleted != nil {
		publishStatus = "deleted"
		deletedAt = deleted.DeletedAt.UTC().Format(time.RFC3339)
	} else if art.Status == shared.ArtworkStatusPosted {
		publishStatus = "posted"
	}

	var cachedPics []*entity.CachedPicture
	if data := art.Artwork.Data(); data != nil {
		cachedPics = data.Pictures
	}

	pics := make([]*ResponseFetchedPicture, 0, len(art.GetPictures()))
	for i, pic := range art.GetPictures() {
		width, height := pic.GetSize()
		var promo bool
		if i < len(cachedPics) {
			promo = service.IsSuspiciousPromoPicture(cachedPics[i])
		}
		pics = append(pics, &ResponseFetchedPicture{
			Width:           width,
			Height:          height,
			Index:           pic.GetIndex(),
			Thumbnail:       pic.GetThumbnail(),
			Original:        pic.GetOriginal(),
			FileName:        serv.PrettyFileName(art, pic),
			SuspiciousPromo: promo,
			PreviewPath:     fmt.Sprintf("/api/v1/admin/artworks/cache/%s/picture/%d", cacheID, i),
		})
	}
	ugoiraMetas := make([]*ResponseFetchedUgoiraMeta, 0, len(art.GetUgoiraMetas()))
	for _, meta := range art.GetUgoiraMetas() {
		ugoiraMetas = append(ugoiraMetas, &ResponseFetchedUgoiraMeta{
			Data:  meta.GetData(),
			Index: meta.GetIndex(),
		})
	}
	videos := make([]*ResponseFetchedVideo, 0, len(art.GetVideos()))
	for _, video := range art.GetVideos() {
		videos = append(videos, &ResponseFetchedVideo{
			URL:      video.GetURL(),
			Poster:   video.GetPoster(),
			MimeType: video.GetMimeType(),
			Index:    video.GetIndex(),
			Width:    video.GetWidth(),
			Height:   video.GetHeight(),
			Duration: video.GetDuration(),
		})
	}
	return &ResponseFetchArtwork{
		CacheID:           cacheID,
		PublishStatus:     publishStatus,
		ExistingArtworkID: existingID,
		DeletedAt:         deletedAt,
		Title:             art.GetTitle(),
		Description:       art.GetDescription(),
		SourceURL:         art.GetSourceURL(),
		R18:               art.GetR18(),
		Tags:              art.GetTags(),
		Artist: &ResponseFetchedArtist{
			Name:     art.GetArtist().GetName(),
			Username: art.GetArtist().GetUserName(),
			UID:      art.GetArtist().GetUID(),
		},
		SourceType:  art.GetType(),
		Pictures:    pics,
		Videos:      videos,
		UgoiraMetas: ugoiraMetas,
	}
}

func HandleFetchArtwork(ctx fiber.Ctx) error {
	requestCtx := ctx.RequestCtx()
	safeCtx := ctx.Context()
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)

	req := new(RequestFetchArtwork)
	if err := ctx.Bind().All(req); err != nil {
		return err
	}
	sourceURL := serv.FindSourceURL(req.URL)
	if sourceURL == "" {
		return common.NewError(fiber.StatusBadRequest, "no valid source url found")
	}
	if req.Refresh {
		keyEnt := common.GetAuthenticatedAPIKey(ctx)
		if keyEnt == nil || !keyEnt.HasPermission(shared.PermissionEditArtwork) {
			return common.NewError(fiber.StatusForbidden, "refresh=true requires permission: "+shared.PermissionEditArtwork.String())
		}
	}
	if err := common.ConsumeAPIKeyQuota(ctx); err != nil {
		return err
	}

	if req.Refresh {
		if err := serv.DeleteCachedArtworkByURL(requestCtx, sourceURL); err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
			if errors.Is(err, errs.ErrArtworkPosting) {
				return common.NewErrorWithData(fiber.StatusConflict, "artwork is currently being published", map[string]any{"code": "already_posting"})
			}
			return err
		}
	}
	artwork, err := serv.GetOrFetchCachedArtwork(safeCtx, sourceURL)
	if err != nil {
		return err
	}

	var existing *entity.Artwork
	if aw, err := serv.GetArtworkByURL(requestCtx, artwork.GetSourceURL()); err == nil {
		existing = aw
	} else if !errors.Is(err, errs.ErrRecordNotFound) {
		return err
	}
	var deleted *entity.DeletedRecord
	if existing == nil {
		if rec, err := serv.GetDeletedByURL(requestCtx, artwork.GetSourceURL()); err == nil {
			deleted = rec
		} else if !errors.Is(err, errs.ErrRecordNotFound) {
			return err
		}
	}

	cacheID := ouid.New().Hex()
	store := common.MustGetState[kvstor.KVStore](ctx, common.StateKeyKVStore)
	if err := store.Set(requestCtx, fetchCacheKVKey(cacheID), artwork.GetSourceURL(), fetchCacheIDTTL); err != nil {
		log.Warn("failed to set cacheid", "data", artwork.GetSourceURL(), "err", err)
	}
	resp := fetchArtworkResponse(cacheID, artwork, serv, existing, deleted)
	return ctx.JSON(common.NewSuccess(resp))
}
