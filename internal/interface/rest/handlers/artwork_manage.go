package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"strconv"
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

type RequestDeleteArtworkOptions struct {
	RecordDeleted          *bool  `json:"record_deleted"`
	DeleteTelegramMessages *bool  `json:"delete_telegram_messages"`
	TelegramChatID         *int64 `json:"telegram_chat_id"`
}

type RequestDeleteArtworkPictureOptions struct {
	DeleteTelegramMessages *bool  `json:"delete_telegram_messages"`
	TelegramChatID         *int64 `json:"telegram_chat_id"`
}

func decodeStrictOptionalJSON(body []byte, dst any) (bool, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return false, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return true, common.NewError(fiber.StatusBadRequest, "invalid JSON request body")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return true, common.NewError(fiber.StatusBadRequest, "invalid JSON request body")
	}
	return true, nil
}

func parseOptionalBoolQuery(ctx fiber.Ctx, name string) (bool, bool, error) {
	raw := strings.TrimSpace(ctx.Query(name))
	if raw == "" {
		return false, false, nil
	}
	v, err := strconv.ParseBool(strings.ToLower(raw))
	if err != nil {
		return false, false, common.NewError(fiber.StatusBadRequest, "invalid "+name+" query parameter")
	}
	return v, true, nil
}

func parseOptionalNonZeroInt64Query(ctx fiber.Ctx, name string) (int64, bool, error) {
	raw := strings.TrimSpace(ctx.Query(name))
	if raw == "" {
		return 0, false, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false, common.NewError(fiber.StatusBadRequest, "invalid "+name+" query parameter")
	}
	if v == 0 {
		return 0, false, common.NewError(fiber.StatusBadRequest, name+" must be non-zero")
	}
	return v, true, nil
}

func stageErrorResponseData(se *service.PublishStageError) map[string]any {
	data := map[string]any{
		"code":  se.Code,
		"stage": se.Stage,
	}
	if len(se.Details) > 0 {
		maps.Copy(data, se.Details)
	}
	return data
}

func mapTelegramDeleteError(err error, logMsg string, attrs ...any) error {
	if errors.Is(err, errs.ErrChannelUnavailable) {
		return common.NewErrorWithData(
			fiber.StatusServiceUnavailable,
			"telegram bot is not enabled on this node",
			map[string]any{"code": "telegram_unavailable"},
		)
	}
	if se, ok := errors.AsType[*service.PublishStageError](err); ok {
		attrs = append(attrs, "stage", se.Stage, "code", se.Code, "reason", se.Message)
		log.Warn(logMsg, attrs...)
		return common.NewErrorWithData(
			fiber.StatusBadGateway,
			se.Message,
			stageErrorResponseData(se),
		)
	}
	return err
}

func HandleDeleteArtwork(ctx fiber.Ctx) error {
	id, err := parseArtworkIDParam(ctx, "id")
	if err != nil {
		return err
	}
	recordDeleted := true
	deleteTelegramMessages := false
	var telegramChatID int64
	hasTelegramChatID := false

	req := new(RequestDeleteArtworkOptions)
	if hasBody, err := decodeStrictOptionalJSON(ctx.Body(), req); err != nil {
		return err
	} else if hasBody {
		if req.RecordDeleted != nil {
			recordDeleted = *req.RecordDeleted
		}
		if req.DeleteTelegramMessages != nil {
			deleteTelegramMessages = *req.DeleteTelegramMessages
		}
		if req.TelegramChatID != nil {
			if *req.TelegramChatID == 0 {
				return common.NewError(fiber.StatusBadRequest, "telegram_chat_id must be non-zero")
			}
			telegramChatID = *req.TelegramChatID
			hasTelegramChatID = true
		}
	}
	if v, ok, err := parseOptionalBoolQuery(ctx, "record_deleted"); err != nil {
		return err
	} else if ok {
		recordDeleted = v
	}
	if v, ok, err := parseOptionalBoolQuery(ctx, "delete_telegram_messages"); err != nil {
		return err
	} else if ok {
		deleteTelegramMessages = v
	}
	if v, ok, err := parseOptionalNonZeroInt64Query(ctx, "telegram_chat_id"); err != nil {
		return err
	} else if ok {
		telegramChatID = v
		hasTelegramChatID = true
	}
	if hasTelegramChatID && !deleteTelegramMessages {
		return common.NewError(fiber.StatusBadRequest, "telegram_chat_id requires delete_telegram_messages=true")
	}

	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	res, err := serv.DeleteArtworkWithFiles(ctx.Context(), id, recordDeleted, deleteTelegramMessages, telegramChatID)
	if err != nil {
		return mapTelegramDeleteError(err, "delete artwork telegram messages failed", "artwork_id", id.Hex())
	}
	payload := map[string]any{
		"deleted":        true,
		"artwork_id":     id.Hex(),
		"record_deleted": recordDeleted,
		"warnings":       res.Warnings,
	}
	if res.Telegram != nil {
		payload["telegram"] = res.Telegram
	}
	return ctx.JSON(common.NewSuccess(payload))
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
	deleteTelegramMessages := false
	var telegramChatID int64
	hasTelegramChatID := false

	req := new(RequestDeleteArtworkPictureOptions)
	if hasBody, err := decodeStrictOptionalJSON(ctx.Body(), req); err != nil {
		return err
	} else if hasBody {
		if req.DeleteTelegramMessages != nil {
			deleteTelegramMessages = *req.DeleteTelegramMessages
		}
		if req.TelegramChatID != nil {
			if *req.TelegramChatID == 0 {
				return common.NewError(fiber.StatusBadRequest, "telegram_chat_id must be non-zero")
			}
			telegramChatID = *req.TelegramChatID
			hasTelegramChatID = true
		}
	}
	if v, ok, err := parseOptionalBoolQuery(ctx, "delete_telegram_messages"); err != nil {
		return err
	} else if ok {
		deleteTelegramMessages = v
	}
	if v, ok, err := parseOptionalNonZeroInt64Query(ctx, "telegram_chat_id"); err != nil {
		return err
	} else if ok {
		telegramChatID = v
		hasTelegramChatID = true
	}
	if hasTelegramChatID && !deleteTelegramMessages {
		return common.NewError(fiber.StatusBadRequest, "telegram_chat_id requires delete_telegram_messages=true")
	}

	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	res, err := serv.DeleteArtworkPictureWithFiles(ctx.Context(), artworkID, pictureID, deleteTelegramMessages, telegramChatID)
	if err != nil {
		return mapTelegramDeleteError(err, "delete artwork picture telegram message failed", "artwork_id", artworkID.Hex(), "picture_id", pictureID.Hex())
	}
	payload := map[string]any{
		"deleted":         true,
		"artwork_id":      artworkID.Hex(),
		"picture_id":      pictureID.Hex(),
		"artwork_deleted": res.ArtworkDeleted,
		"warnings":        res.Warnings,
	}
	if res.Telegram != nil {
		payload["telegram"] = res.Telegram
	}
	return ctx.JSON(common.NewSuccess(payload))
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

type RequestTelegramChatFilter struct {
	ChatID *int64 `json:"chat_id"`
}

func parseOptionalTelegramChatFilter(ctx fiber.Ctx) (int64, error) {
	var chatID int64
	req := new(RequestTelegramChatFilter)
	if hasBody, err := decodeStrictOptionalJSON(ctx.Body(), req); err != nil {
		return 0, err
	} else if hasBody && req.ChatID != nil {
		if *req.ChatID == 0 {
			return 0, common.NewError(fiber.StatusBadRequest, "chat_id must be non-zero")
		}
		chatID = *req.ChatID
	}
	if v, ok, err := parseOptionalNonZeroInt64Query(ctx, "chat_id"); err != nil {
		return 0, err
	} else if ok {
		chatID = v
	}
	return chatID, nil
}

func HandleRecaptionArtwork(ctx fiber.Ctx) error {
	id, err := parseArtworkIDParam(ctx, "id")
	if err != nil {
		return err
	}
	chatID, err := parseOptionalTelegramChatFilter(ctx)
	if err != nil {
		return err
	}
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	if serv.ChannelPublisher() == nil {
		return common.NewErrorWithData(
			fiber.StatusServiceUnavailable,
			"telegram bot is not enabled on this node",
			map[string]any{"code": "telegram_unavailable"},
		)
	}

	res, warnings, err := serv.RecaptionArtwork(ctx.Context(), id, chatID)
	if err != nil {
		switch {
		case errors.Is(err, errs.ErrChannelUnavailable):
			return common.NewErrorWithData(
				fiber.StatusServiceUnavailable,
				"telegram bot is not enabled on this node",
				map[string]any{"code": "telegram_unavailable"},
			)
		case errors.Is(err, errs.ErrArtworkNotInChannel):
			return common.NewError(fiber.StatusConflict, "artwork has no recorded telegram messages")
		case errors.Is(err, errs.ErrRecordNotFound):
			return err
		default:
			if se, ok := errors.AsType[*service.PublishStageError](err); ok {
				log.Warn("recaption telegram message failed", "artwork_id", id.Hex(), "stage", se.Stage, "code", se.Code, "reason", se.Message)
				return common.NewErrorWithData(
					fiber.StatusBadGateway,
					se.Message,
					stageErrorResponseData(se),
				)
			}
			sanitized := service.SanitizeUpstreamError("recaption telegram message failed", err)
			log.Warn("recaption telegram message failed", "artwork_id", id.Hex(), "reason", sanitized)
			return common.NewErrorWithData(
				fiber.StatusBadGateway,
				sanitized,
				map[string]any{"code": "telegram_api_failed", "stage": service.PublishStageTelegramRecaptioning},
			)
		}
	}
	payload := map[string]any{
		"recaptioned": true,
		"artwork_id":  id.Hex(),
		"telegram":    res,
	}
	if len(warnings) > 0 {
		payload["warnings"] = warnings
	}
	return ctx.JSON(common.NewSuccess(payload))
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
