package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"mime"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "github.com/gen2brain/avif"
	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/rest/common"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/unvgo/ouid"
	_ "golang.org/x/image/webp"
)

const (
	maxDedupUploadBytes = 32 << 20
	maxDedupImagePixels = 50_000_000
	maxDedupLimit       = 100
)

func resolveCachedSourceURL(ctx context.Context, serv *service.Service, store kvstor.KVStore, cacheID string) (string, error) {
	if err := ouid.Validate(cacheID); err != nil {
		return "", common.NewError(fiber.StatusBadRequest, "invalid cache_id")
	}
	resolved, err := kvstor.Get[string](ctx, store, fetchCacheKVKey(cacheID))
	if err != nil {
		if errors.Is(err, errs.ErrRecordNotFound) {
			return "", common.NewError(fiber.StatusNotFound, "cache_id not found or expired")
		}
		return "", err
	}
	if resolved == "" {
		return "", common.NewError(fiber.StatusNotFound, "cache_id not found or expired")
	}
	sourceURL := serv.FindSourceURL(resolved)
	if sourceURL == "" {
		return "", common.NewError(fiber.StatusBadRequest, "cached source url is not supported")
	}
	return sourceURL, nil
}

func resolveSourceURL(ctx context.Context, serv *service.Service, store kvstor.KVStore, rawURL, cacheID string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	cacheID = strings.TrimSpace(cacheID)
	if rawURL == "" && cacheID == "" {
		return "", common.NewError(fiber.StatusBadRequest, "source_url or cache_id is required")
	}
	if rawURL == "" && cacheID != "" {
		return resolveCachedSourceURL(ctx, serv, store, cacheID)
	}
	sourceURL := serv.FindSourceURL(rawURL)
	if sourceURL == "" {
		return "", common.NewError(fiber.StatusBadRequest, "no valid source url found")
	}
	return sourceURL, nil
}

func validateMinScore(field string, score float32) error {
	if score == 0 {
		return nil
	}
	f := float64(score)
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 1 {
		return common.NewError(fiber.StatusBadRequest, field+" must be 0 (default) or within (0, 1]")
	}
	return nil
}

func validateDedupLimit(limit int) (int, error) {
	if limit == 0 {
		return 10, nil
	}
	if limit < 0 || limit > maxDedupLimit {
		return 0, common.NewError(fiber.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", maxDedupLimit))
	}
	return limit, nil
}

func isSafeInlineRasterMIME(mimeType string) bool {
	mt, _, err := mime.ParseMediaType(mimeType)
	if err != nil {
		return false
	}
	switch strings.ToLower(mt) {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "image/avif", "image/bmp":
		return true
	default:
		return false
	}
}

func sanitizeDispositionFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return "picture"
	}
	return name
}

// HandleGetCachedArtworkPicture streams a cached artwork picture (thumb/regular/original)
// via the main node downloader so agents can visually inspect pages from referer-gated sources.
func HandleGetCachedArtworkPicture(ctx fiber.Ctx) error {
	requestCtx := ctx.RequestCtx()
	safeCtx := ctx.Context()
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	store := common.MustGetState[kvstor.KVStore](ctx, common.StateKeyKVStore)

	cacheID := strings.TrimSpace(ctx.Params("cache_id"))
	indexStr := strings.TrimSpace(ctx.Params("index"))
	if cacheID == "" || indexStr == "" {
		return common.NewError(fiber.StatusBadRequest, "cache_id and index are required")
	}
	idx, err := strconv.Atoi(indexStr)
	if err != nil || idx < 0 {
		return common.NewError(fiber.StatusBadRequest, "invalid picture index")
	}
	sourceURL, err := resolveCachedSourceURL(requestCtx, serv, store, cacheID)
	if err != nil {
		return err
	}
	cached, err := serv.GetCachedArtworkByURL(requestCtx, sourceURL)
	if err != nil {
		if errors.Is(err, errs.ErrRecordNotFound) {
			return common.NewError(fiber.StatusNotFound, "cached artwork not found")
		}
		return err
	}
	data := cached.Artwork.Data()
	if data == nil || idx >= len(data.Pictures) {
		return common.NewError(fiber.StatusNotFound, "picture index out of range")
	}
	size := strings.ToLower(strings.TrimSpace(ctx.Query("size", "regular")))
	switch size {
	case "", "thumb", "regular", "original":
	default:
		return common.NewError(fiber.StatusBadRequest, "size must be thumb, regular, or original")
	}

	reader, mimeStr, err := serv.GetCachedPicturePreviewFile(safeCtx, data.Pictures[idx], size)
	if err != nil {
		return err
	}

	dispositionType := "inline"
	if !isSafeInlineRasterMIME(mimeStr) {
		mimeStr = "application/octet-stream"
		dispositionType = "attachment"
	}
	ctx.Set("X-Content-Type-Options", "nosniff")
	ctx.Set(fiber.HeaderContentType, mimeStr)
	ctx.Set(fiber.HeaderCacheControl, "private, max-age=300")
	safeName := sanitizeDispositionFilename(serv.PrettyFileName(cached, data.Pictures[idx]))
	if disp := mime.FormatMediaType(dispositionType, map[string]string{"filename": safeName}); disp != "" {
		ctx.Set(fiber.HeaderContentDisposition, disp)
	}
	return ctx.SendStream(reader)
}

type RequestDedupArtwork struct {
	SourceURL      string   `json:"source_url"`
	CacheID        string   `json:"cache_id"`
	UploadIDs      []string `json:"upload_ids"`
	PictureIndexes []int    `json:"picture_indexes"`
	All            bool     `json:"all"`
	Limit          int      `json:"limit"`
	MinScore       float32  `json:"min_score"`
}

type ResponseDedupPictureResult struct {
	PictureIndex int                         `json:"picture_index"`
	Hits         []service.SimilarPictureHit `json:"hits"`
}

type ResponseDedupArtwork struct {
	SourceURL string                       `json:"source_url,omitempty"`
	Results   []ResponseDedupPictureResult `json:"results"`
}

// HandleDedupArtwork performs pre-publish visual/phash duplicate checking for either
// a source_url/cache_id (JSON) or an uploaded image file (multipart/form-data "file").
func HandleDedupArtwork(ctx fiber.Ctx) error {
	requestCtx := ctx.RequestCtx()
	safeCtx := ctx.Context()
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	store := common.MustGetState[kvstor.KVStore](ctx, common.StateKeyKVStore)

	// Multipart upload mode.
	if strings.HasPrefix(strings.ToLower(ctx.Get(fiber.HeaderContentType)), "multipart/form-data") {
		if keyEnt := common.GetAuthenticatedAPIKey(ctx); keyEnt != nil && !keyEnt.HasPermission(shared.PermissionFetchArtwork) && !keyEnt.HasPermission(shared.PermissionPostArtwork) {
			return common.NewError(fiber.StatusForbidden, "api key does not have permission: fetch_artwork or post_artwork")
		}
		fh, err := ctx.FormFile("file")
		if err != nil {
			return common.NewError(fiber.StatusBadRequest, "file field is required for multipart dedup")
		}
		if fh.Size > maxDedupUploadBytes {
			return common.NewError(fiber.StatusRequestEntityTooLarge, "uploaded file exceeds 32 MiB limit")
		}
		var limit int
		if rawLimit := strings.TrimSpace(ctx.FormValue("limit")); rawLimit != "" {
			parsedLimit, parseErr := strconv.Atoi(rawLimit)
			if parseErr != nil {
				return common.NewError(fiber.StatusBadRequest, "invalid limit parameter")
			}
			limit = parsedLimit
		}
		limit, err = validateDedupLimit(limit)
		if err != nil {
			return err
		}
		var minScore float32
		if rawScore := strings.TrimSpace(ctx.FormValue("min_score")); rawScore != "" {
			v, parseErr := strconv.ParseFloat(rawScore, 32)
			if parseErr != nil {
				return common.NewError(fiber.StatusBadRequest, "invalid min_score parameter")
			}
			minScore = float32(v)
		}
		if err := validateMinScore("min_score", minScore); err != nil {
			return err
		}
		if minScore == 0 {
			minScore = service.DefaultDedupMinScore
		}

		file, err := fh.Open()
		if err != nil {
			return err
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, maxDedupUploadBytes+1))
		if err != nil {
			return err
		}
		if len(raw) > maxDedupUploadBytes {
			return common.NewError(fiber.StatusRequestEntityTooLarge, "uploaded file exceeds 32 MiB limit")
		}
		imgCfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return common.NewError(fiber.StatusBadRequest, "uploaded file is not a valid supported image")
		}
		if imgCfg.Width <= 0 || imgCfg.Height <= 0 || uint64(imgCfg.Width)*uint64(imgCfg.Height) > maxDedupImagePixels {
			return common.NewError(fiber.StatusBadRequest, "uploaded image dimensions exceed maximum allowed pixel count")
		}

		rawHits, err := serv.SearchPicturesByPhashOrImage(safeCtx, raw, "", 10, limit, minScore)
		if err != nil {
			return err
		}
		pub := serv.ChannelPublisher()
		hits := make([]service.SimilarPictureHit, 0, len(rawHits))
		for _, h := range rawHits {
			if h.Picture == nil || h.Picture.Artwork == nil {
				continue
			}
			item := service.SimilarPictureHit{
				SourcePictureIndex:    0,
				PublishedPictureIndex: 0,
				MatchedArtworkID:      h.Picture.ArtworkID.Hex(),
				MatchedPictureID:      h.Picture.ID.Hex(),
				MatchedTitle:          h.Picture.Artwork.Title,
				MatchedSourceURL:      h.Picture.Artwork.SourceURL,
				MatchedOrderIndex:     h.Picture.OrderIndex,
				Score:                 h.Score,
				Source:                h.Source,
			}
			if pub != nil && pub.Available() {
				if msgID := h.Picture.TelegramInfo.Data().MessageID(pub.ChannelID()); msgID != 0 {
					item.Telegram = &service.TelegramSimilarPictureRef{
						MessageID:  msgID,
						MessageURL: pub.ChannelMessageURL(msgID),
					}
				}
			}
			hits = append(hits, item)
		}
		return ctx.JSON(common.NewSuccess(&ResponseDedupArtwork{
			Results: []ResponseDedupPictureResult{{PictureIndex: 0, Hits: hits}},
		}))
	}

	req := new(RequestDedupArtwork)
	if err := ctx.Bind().JSON(req); err != nil {
		return common.NewError(fiber.StatusBadRequest, "invalid JSON request body")
	}
	limit, err := validateDedupLimit(req.Limit)
	if err != nil {
		return err
	}
	if err := validateMinScore("min_score", req.MinScore); err != nil {
		return err
	}

	if len(req.UploadIDs) > 0 {
		if keyEnt := common.GetAuthenticatedAPIKey(ctx); keyEnt != nil && !keyEnt.HasPermission(shared.PermissionPostArtwork) {
			return common.NewError(fiber.StatusForbidden, "dedup with upload_ids requires permission: "+shared.PermissionPostArtwork.String())
		}
		if strings.TrimSpace(req.SourceURL) != "" || strings.TrimSpace(req.CacheID) != "" {
			return common.NewError(fiber.StatusBadRequest, "upload_ids cannot be combined with source_url or cache_id")
		}
		hitMap, err := serv.DedupStagedUploads(safeCtx, store, req.UploadIDs, limit, req.MinScore)
		if err != nil {
			return mapUploadOrImportError(err)
		}
		indexes := make([]int, 0, len(hitMap))
		for idx := range hitMap {
			indexes = append(indexes, idx)
		}
		sort.Ints(indexes)
		results := make([]ResponseDedupPictureResult, 0, len(indexes))
		for _, idx := range indexes {
			hits := hitMap[idx]
			if hits == nil {
				hits = []service.SimilarPictureHit{}
			}
			results = append(results, ResponseDedupPictureResult{
				PictureIndex: idx,
				Hits:         hits,
			})
		}
		return ctx.JSON(common.NewSuccess(&ResponseDedupArtwork{
			Results: results,
		}))
	}

	if keyEnt := common.GetAuthenticatedAPIKey(ctx); keyEnt != nil && !keyEnt.HasPermission(shared.PermissionFetchArtwork) {
		return common.NewError(fiber.StatusForbidden, "dedup with source_url or cache_id requires permission: "+shared.PermissionFetchArtwork.String())
	}

	sourceURL, err := resolveSourceURL(requestCtx, serv, store, req.SourceURL, req.CacheID)
	if err != nil {
		return err
	}

	canonicalURL, hitMap, err := serv.DedupCachedArtwork(safeCtx, sourceURL, req.PictureIndexes, req.All, limit, req.MinScore)
	if err != nil {
		if errors.Is(err, errs.ErrInvalidPictureSelection) {
			return common.NewError(fiber.StatusBadRequest, err.Error())
		}
		return err
	}
	indexes := make([]int, 0, len(hitMap))
	for idx := range hitMap {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	results := make([]ResponseDedupPictureResult, 0, len(indexes))
	for _, idx := range indexes {
		hits := hitMap[idx]
		if hits == nil {
			hits = []service.SimilarPictureHit{}
		}
		results = append(results, ResponseDedupPictureResult{
			PictureIndex: idx,
			Hits:         hits,
		})
	}
	return ctx.JSON(common.NewSuccess(&ResponseDedupArtwork{
		SourceURL: canonicalURL,
		Results:   results,
	}))
}

type RequestPublishArtwork struct {
	SourceURL        string    `json:"source_url"`
	CacheID          string    `json:"cache_id"`
	IncludePictures  []int     `json:"include_pictures"`
	ExcludePictures  []int     `json:"exclude_pictures"`
	SelectionExpr    string    `json:"selection_expr"`
	AutoExcludePromo bool      `json:"auto_exclude_promo"`
	Title            *string   `json:"title"`
	Description      *string   `json:"description"`
	R18              *bool     `json:"r18"`
	ReverseR18       bool      `json:"reverse_r18"`
	Tags             *[]string `json:"tags"`
	AddTags          []string  `json:"add_tags"`
	ExtraTags        []string  `json:"extra_tags"` // alias for add_tags
	RemoveTags       []string  `json:"remove_tags"`
	ForceUndelete    bool      `json:"force_undelete"`
	SkipTagging      bool      `json:"skip_tagging"`
	SkipTelegram     bool      `json:"skip_telegram"`
	SkipDedup        bool      `json:"skip_dedup"`
	DedupPolicy      string    `json:"dedup_policy"`
	DedupMinScore    float32   `json:"dedup_min_score"`
	DryRun           bool      `json:"dry_run"`
	Async            bool      `json:"async"`
}

type ResponsePublishArtwork struct {
	Artwork           *ResponseArtworkItem         `json:"artwork,omitempty"`
	SourceURL         string                       `json:"source_url"`
	PublishStatus     string                         `json:"publish_status,omitempty"`
	WouldConflict     *bool                          `json:"would_conflict,omitempty"`
	ConflictCode      string                         `json:"conflict_code,omitempty"`
	ExistingArtworkID string                       `json:"existing_artwork_id,omitempty"`
	DeletedAt         string                       `json:"deleted_at,omitempty"`
	SelectedCount     int                          `json:"selected_count"`
	TotalCount        int                          `json:"total_count"`
	SelectedIndexes   []int                        `json:"selected_indexes,omitempty"`
	ExcludedIndexes   []int                        `json:"excluded_indexes,omitempty"`
	PredictedTags     []string                       `json:"predicted_tags,omitempty"`
	Telegram          *service.TelegramPublishResult `json:"telegram,omitempty"`
	SimilarPictures   []service.SimilarPictureHit    `json:"similar_pictures,omitempty"`
	Warnings          []string                     `json:"warnings,omitempty"`
	DryRun            bool                         `json:"dry_run,omitempty"`
}

type ResponsePublishJobSubmitted struct {
	JobID        string                   `json:"job_id"`
	SourceURL    string                   `json:"source_url"`
	Status       service.PublishJobStatus `json:"status"`
	Deduplicated bool                     `json:"deduplicated,omitempty"`
	PollURL      string                   `json:"poll_url"`
}

func HandlePublishArtwork(ctx fiber.Ctx) error {
	requestCtx := ctx.RequestCtx()
	safeCtx := ctx.Context()
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	store := common.MustGetState[kvstor.KVStore](ctx, common.StateKeyKVStore)
	cfg := common.MustGetState[runtimecfg.RestConfig](ctx, common.StateKeyConfig)

	req := new(RequestPublishArtwork)
	if err := ctx.Bind().JSON(req); err != nil {
		return common.NewError(fiber.StatusBadRequest, "invalid JSON request body")
	}
	sourceURL, err := resolveSourceURL(requestCtx, serv, store, req.SourceURL, req.CacheID)
	if err != nil {
		return err
	}
	policy, err := service.ParseDedupPolicy(req.DedupPolicy)
	if err != nil {
		return common.NewError(fiber.StatusBadRequest, err.Error())
	}
	if err := validateMinScore("dedup_min_score", req.DedupMinScore); err != nil {
		return err
	}
	if len(req.IncludePictures) > 0 && len(req.ExcludePictures) > 0 {
		return common.NewError(fiber.StatusBadRequest, "include_pictures and exclude_pictures are mutually exclusive")
	}
	if strings.TrimSpace(req.SelectionExpr) != "" && (len(req.IncludePictures) > 0 || len(req.ExcludePictures) > 0) {
		return common.NewError(fiber.StatusBadRequest, "selection_expr (1-based Telegram /post syntax) cannot be combined with include_pictures or exclude_pictures (0-based)")
	}

	addTags := append([]string{}, req.AddTags...)
	if len(req.ExtraTags) > 0 {
		addTags = append(addTags, req.ExtraTags...)
	}

	publishReq := service.PublishArtworkRequest{
		SourceURL:             sourceURL,
		IncludePictureIndexes: req.IncludePictures,
		ExcludePictureIndexes: req.ExcludePictures,
		SelectionExpr:         req.SelectionExpr,
		AutoExcludePromo:      req.AutoExcludePromo,
		Title:                 req.Title,
		Description:           req.Description,
		R18:                   req.R18,
		ReverseR18:            req.ReverseR18,
		Tags:                  req.Tags,
		AddTags:               addTags,
		RemoveTags:            req.RemoveTags,
		ForceUndelete:         req.ForceUndelete,
		SkipTagging:           req.SkipTagging,
		SkipTelegram:          req.SkipTelegram,
		SkipDedup:             req.SkipDedup,
		DedupPolicy:           policy,
		DedupMinScore:         req.DedupMinScore,
		DryRun:                req.DryRun,
	}

	// Validate Telegram publisher availability upfront before consuming quota or queuing real publish jobs.
	if !publishReq.DryRun && !publishReq.SkipTelegram && !serv.ChannelPublisherAvailable() {
		return common.NewErrorWithData(
			fiber.StatusServiceUnavailable,
			"telegram channel publisher is not available; enable telegram bot or set skip_telegram=true",
			map[string]any{"code": "telegram_unavailable"},
		)
	}

	if req.Async && !req.DryRun {
		jobMgr, ok := common.GetState[*service.PublishJobManager](ctx, common.StateKeyPublishJobs)
		if !ok || jobMgr == nil {
			return common.NewError(fiber.StatusServiceUnavailable, "async publish job manager is not enabled")
		}
		job, deduped, err := jobMgr.Submit(requestCtx, publishReq)
		if err != nil {
			return mapPublishError(err)
		}
		return ctx.Status(fiber.StatusAccepted).JSON(&common.Response[*ResponsePublishJobSubmitted]{
			Status:  fiber.StatusAccepted,
			Message: "accepted",
			Data: &ResponsePublishJobSubmitted{
				JobID:        job.ID,
				SourceURL:    job.SourceURL,
				Status:       job.Status,
				Deduplicated: deduped,
				PollURL:      fmt.Sprintf("/api/v1/admin/artworks/publish/jobs/%s", job.ID),
			},
		})
	}

	res, err := serv.PublishArtwork(safeCtx, publishReq)
	if err != nil {
		return mapPublishError(err)
	}

	resp := &ResponsePublishArtwork{
		SourceURL:         res.SourceURL,
		PublishStatus:     res.PublishStatus,
		ConflictCode:      res.ConflictCode,
		ExistingArtworkID: res.ExistingArtworkID,
		SelectedCount:     res.SelectedCount,
		TotalCount:        res.TotalCount,
		SelectedIndexes:   res.SelectedIndexes,
		ExcludedIndexes:   res.ExcludedIndexes,
		PredictedTags:     res.PredictedTags,
		Telegram:          res.Telegram,
		SimilarPictures:   res.SimilarPictures,
		Warnings:          res.Warnings,
		DryRun:            res.DryRun,
	}
	if res.DryRun {
		wc := res.WouldConflict
		resp.WouldConflict = &wc
	}
	if res.DeletedAt != nil {
		resp.DeletedAt = res.DeletedAt.UTC().Format(time.RFC3339)
	}
	if res.Artwork != nil {
		resp.Artwork = artworkResponseFromEntity(ctx, res.Artwork, cfg, serv, false)
	}
	return ctx.JSON(common.NewSuccess(resp))
}

func HandleGetPublishJob(ctx fiber.Ctx) error {
	jobMgr, ok := common.GetState[*service.PublishJobManager](ctx, common.StateKeyPublishJobs)
	if !ok || jobMgr == nil {
		return common.NewError(fiber.StatusServiceUnavailable, "publish job manager is not enabled")
	}
	jobID := strings.TrimSpace(ctx.Params("job_id"))
	if jobID == "" {
		return common.NewError(fiber.StatusBadRequest, "job_id is required")
	}
	if err := ouid.Validate(jobID); err != nil {
		return common.NewError(fiber.StatusBadRequest, "invalid job_id")
	}
	job, err := jobMgr.Get(ctx.RequestCtx(), jobID)
	if err != nil {
		if errors.Is(err, errs.ErrRecordNotFound) {
			return common.NewError(fiber.StatusNotFound, "publish job not found")
		}
		return err
	}
	return ctx.JSON(common.NewSuccess(job))
}

func mapPublishError(err error) error {
	if se, ok := errors.AsType[*service.PublishStageError](err); ok {
		log.Warn("publish stage failed", "stage", se.Stage, "code", se.Code, "reason", se.Message)
		return common.NewErrorWithData(fiber.StatusBadGateway, se.Message, stageErrorResponseData(se))
	}
	if ae, ok := errors.AsType[*service.AlreadyExistsError](err); ok {
		data := map[string]any{"code": "already_exists"}
		if ae.Artwork != nil {
			data["existing_artwork_id"] = ae.Artwork.ID.Hex()
			data["source_url"] = ae.Artwork.SourceURL
		}
		return common.NewErrorWithData(fiber.StatusConflict, "artwork already exists", data)
	}
	if de, ok := errors.AsType[*service.DeletedArtworkError](err); ok {
		data := map[string]any{"code": "deleted"}
		if de.Record != nil {
			data["source_url"] = de.Record.SourceURL
			data["deleted_at"] = de.Record.DeletedAt.UTC().Format(time.RFC3339)
		}
		return common.NewErrorWithData(fiber.StatusConflict, "artwork has been deleted; set force_undelete=true to republish", data)
	}
	if dup, ok := errors.AsType[*service.DuplicateRejectError](err); ok {
		return common.NewErrorWithData(fiber.StatusConflict, "duplicate picture detected", map[string]any{
			"code":             "duplicate_rejected",
			"similar_pictures": dup.Hits,
		})
	}
	switch {
	case errors.Is(err, errs.ErrArtworkAlreadyExist):
		return common.NewErrorWithData(fiber.StatusConflict, "artwork already exists", map[string]any{"code": "already_exists"})
	case errors.Is(err, errs.ErrArtworkPosting):
		return common.NewErrorWithData(fiber.StatusConflict, "artwork is currently being published", map[string]any{"code": "already_posting"})
	case errors.Is(err, errs.ErrArtworkDeleted):
		return common.NewErrorWithData(fiber.StatusConflict, "artwork has been deleted", map[string]any{"code": "deleted"})
	case errors.Is(err, errs.ErrChannelUnavailable):
		return common.NewErrorWithData(
			fiber.StatusServiceUnavailable,
			"telegram channel publisher is not available; enable telegram bot or set skip_telegram=true",
			map[string]any{"code": "telegram_unavailable"},
		)
	case errors.Is(err, errs.ErrInvalidPictureSelection), errors.Is(err, errs.ErrUnsupportedSource):
		return common.NewError(fiber.StatusBadRequest, err.Error())
	default:
		return err
	}
}
