package handlers

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/rest/common"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/unvgo/ouid"
)

type RequestPatchArtwork struct {
	Title       *string   `json:"title"`
	Description *string   `json:"description"`
	R18         *bool     `json:"r18"`
	Tags        *[]string `json:"tags"`
	AddTags     []string  `json:"add_tags"`
	RemoveTags  []string  `json:"remove_tags"`
}

type ResponseManageArtwork struct {
	Artwork  *ResponseArtworkItem `json:"artwork,omitempty"`
	Warnings []string             `json:"warnings,omitempty"`
}

func parseArtworkIDParam(ctx fiber.Ctx, name string) (ouid.OUID, error) {
	raw := strings.TrimSpace(ctx.Params(name))
	if raw == "" {
		return ouid.OUID{}, common.NewError(fiber.StatusBadRequest, name+" is required")
	}
	id, err := ouid.FromObjectIDHex(raw)
	if err != nil {
		return ouid.OUID{}, common.NewError(fiber.StatusBadRequest, "invalid "+name)
	}
	return id, nil
}

func HandlePatchArtwork(ctx fiber.Ctx) error {
	id, err := parseArtworkIDParam(ctx, "id")
	if err != nil {
		return err
	}
	req := new(RequestPatchArtwork)
	if err := ctx.Bind().JSON(req); err != nil {
		return common.NewError(fiber.StatusBadRequest, "invalid JSON request body")
	}
	if req.Title == nil && req.Description == nil && req.R18 == nil && req.Tags == nil && len(req.AddTags) == 0 && len(req.RemoveTags) == 0 {
		return common.NewError(fiber.StatusBadRequest, "at least one field to update is required")
	}

	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	cfg := common.MustGetState[runtimecfg.RestConfig](ctx, common.StateKeyConfig)
	if _, err := serv.GetArtworkByID(ctx.RequestCtx(), id); err != nil {
		return err
	}
	if err := common.ConsumeAPIKeyQuota(ctx); err != nil {
		return err
	}

	res, err := serv.PatchArtwork(ctx.Context(), id, service.ArtworkPatchRequest{
		Title:       req.Title,
		Description: req.Description,
		R18:         req.R18,
		Tags:        req.Tags,
		AddTags:     req.AddTags,
		RemoveTags:  req.RemoveTags,
	})
	if err != nil {
		return err
	}

	resp := &ResponseManageArtwork{
		Artwork:  artworkResponseFromEntity(ctx, res.Artwork, cfg, serv, false),
		Warnings: res.Warnings,
	}
	return ctx.JSON(common.NewSuccess(resp))
}

func HandleDeleteArtwork(ctx fiber.Ctx) error {
	id, err := parseArtworkIDParam(ctx, "id")
	if err != nil {
		return err
	}
	recordDeleted := true
	if raw := strings.TrimSpace(ctx.Query("record_deleted")); raw != "" {
		recordDeleted = !strings.EqualFold(raw, "false") && raw != "0"
	}

	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	if _, err := serv.GetArtworkByID(ctx.RequestCtx(), id); err != nil {
		return err
	}
	if err := common.ConsumeAPIKeyQuota(ctx); err != nil {
		return err
	}

	warnings, err := serv.DeleteArtworkWithFiles(ctx.Context(), id, recordDeleted)
	if err != nil {
		return err
	}
	return ctx.JSON(common.NewSuccess(map[string]any{
		"deleted":        true,
		"artwork_id":     id.Hex(),
		"record_deleted": recordDeleted,
		"warnings":       warnings,
	}))
}

func HandleDeleteArtworkPicture(ctx fiber.Ctx) error {
	artworkID, err := parseArtworkIDParam(ctx, "id")
	if err != nil {
		return err
	}
	pictureID, err := parseArtworkIDParam(ctx, "picture_id")
	if err != nil {
		return err
	}

	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	pic, err := serv.GetPictureByID(ctx.RequestCtx(), pictureID)
	if err != nil {
		return err
	}
	if pic.ArtworkID != artworkID {
		return common.NewError(fiber.StatusNotFound, "picture not found in artwork")
	}
	if err := common.ConsumeAPIKeyQuota(ctx); err != nil {
		return err
	}

	warnings, err := serv.DeleteArtworkPictureWithFiles(ctx.Context(), artworkID, pictureID)
	if err != nil {
		return err
	}
	return ctx.JSON(common.NewSuccess(map[string]any{
		"deleted":    true,
		"artwork_id": artworkID.Hex(),
		"picture_id": pictureID.Hex(),
		"warnings":   warnings,
	}))
}

func HandleAutoTagArtwork(ctx fiber.Ctx) error {
	id, err := parseArtworkIDParam(ctx, "id")
	if err != nil {
		return err
	}
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	cfg := common.MustGetState[runtimecfg.RestConfig](ctx, common.StateKeyConfig)
	if serv.Tagger() == nil {
		return common.NewError(fiber.StatusServiceUnavailable, "tagging service is not enabled")
	}
	if _, err := serv.GetArtworkByID(ctx.RequestCtx(), id); err != nil {
		return err
	}
	if err := common.ConsumeAPIKeyQuota(ctx); err != nil {
		return err
	}

	res, err := serv.AutoTagArtworkAndSync(ctx.Context(), id)
	if err != nil {
		if errors.Is(err, errs.ErrTaggingNotEnabled) {
			return common.NewError(fiber.StatusServiceUnavailable, "tagging service is not enabled")
		}
		return err
	}
	resp := &ResponseManageArtwork{
		Artwork:  artworkResponseFromEntity(ctx, res.Artwork, cfg, serv, false),
		Warnings: res.Warnings,
	}
	return ctx.JSON(common.NewSuccess(resp))
}

func HandleReindexArtwork(ctx fiber.Ctx) error {
	id, err := parseArtworkIDParam(ctx, "id")
	if err != nil {
		return err
	}
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	if !serv.SearchIndexerAvailable() {
		return common.NewError(fiber.StatusServiceUnavailable, "search engine is not enabled")
	}
	if _, err := serv.GetArtworkByID(ctx.RequestCtx(), id); err != nil {
		return err
	}
	if err := common.ConsumeAPIKeyQuota(ctx); err != nil {
		return err
	}

	if err := serv.ReIndexArtworks(ctx.Context(), []ouid.OUID{id}); err != nil {
		if errors.Is(err, errs.ErrSearchEngineNotEnabled) {
			return common.NewError(fiber.StatusServiceUnavailable, "search engine is not enabled")
		}
		return err
	}
	return ctx.JSON(common.NewSuccess(map[string]any{
		"reindexed":  true,
		"artwork_id": id.Hex(),
	}))
}

func HandleRecaptionArtwork(ctx fiber.Ctx) error {
	id, err := parseArtworkIDParam(ctx, "id")
	if err != nil {
		return err
	}
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	if !serv.ChannelPublisherAvailable() {
		return common.NewError(fiber.StatusServiceUnavailable, "telegram channel publisher is not available")
	}
	if _, err := serv.GetArtworkByID(ctx.RequestCtx(), id); err != nil {
		return err
	}
	if err := common.ConsumeAPIKeyQuota(ctx); err != nil {
		return err
	}

	if err := serv.RecaptionArtwork(ctx.Context(), id); err != nil {
		switch {
		case errors.Is(err, errs.ErrChannelUnavailable):
			return common.NewError(fiber.StatusServiceUnavailable, "telegram channel publisher is not available")
		case errors.Is(err, errs.ErrArtworkNotInChannel):
			return common.NewError(fiber.StatusConflict, "artwork has not been posted to channel")
		case errors.Is(err, errs.ErrRecordNotFound):
			return err
		default:
			log.Warn("recaption channel message failed", "artwork_id", id.Hex(), "err", err)
			return common.NewErrorWithData(
				fiber.StatusBadGateway,
				service.SanitizeUpstreamError("recaption channel message failed", err),
				map[string]any{"code": "telegram_api_failed"},
			)
		}
	}
	return ctx.JSON(common.NewSuccess(map[string]any{
		"recaptioned": true,
		"artwork_id":  id.Hex(),
	}))
}

type RequestRefreshArtworkCache struct {
	SourceURL            string `json:"source_url" query:"source_url"`
	CacheID              string `json:"cache_id" query:"cache_id"`
	ClearTelegramFileIDs bool   `json:"clear_telegram_file_ids" query:"clear_telegram_file_ids"`
}

func HandleRefreshArtworkCache(ctx fiber.Ctx) error {
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	store := common.MustGetState[kvstor.KVStore](ctx, common.StateKeyKVStore)

	req := new(RequestRefreshArtworkCache)
	if len(ctx.Body()) > 0 {
		if err := ctx.Bind().JSON(req); err != nil {
			return common.NewError(fiber.StatusBadRequest, "invalid JSON request body")
		}
	} else {
		if err := ctx.Bind().Query(req); err != nil {
			return common.NewError(fiber.StatusBadRequest, "invalid query parameters")
		}
	}
	sourceURL, err := resolveSourceURL(ctx.RequestCtx(), serv, store, req.SourceURL, req.CacheID)
	if err != nil {
		return err
	}
	if err := common.ConsumeAPIKeyQuota(ctx); err != nil {
		return err
	}

	if err := serv.RefreshArtworkCache(ctx.Context(), sourceURL, req.ClearTelegramFileIDs); err != nil {
		if errors.Is(err, errs.ErrArtworkPosting) {
			return common.NewErrorWithData(fiber.StatusConflict, "artwork is currently being published", map[string]any{"code": "already_posting"})
		}
		return err
	}
	return ctx.JSON(common.NewSuccess(map[string]any{
		"refreshed":  true,
		"source_url": sourceURL,
	}))
}
