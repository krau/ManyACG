package handlers

import (
	"context"
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/rest/common"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
)

type RequestSendArtworkInfoByTelegramBot struct {
	SourceURL     string `json:"source_url" query:"source_url" form:"source_url" validate:"required"`
	ChatID        int64  `json:"chat_id" query:"chat_id" form:"chat_id" validate:"required"`
	AppendCaption string `json:"append_caption" query:"append_caption" form:"append_caption"`
}

func HandleSendArtworkInfoByTelegramBot(ctx fiber.Ctx) error {
	bot, ok := common.GetState[common.TelegramBot](ctx, common.StateKeyTelegramBot)
	if !ok {
		return common.NewError(fiber.StatusServiceUnavailable, "telegram bot is not enabled on this node")
	}
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	req := new(RequestSendArtworkInfoByTelegramBot)
	if err := ctx.Bind().All(req); err != nil {
		return err
	}
	sourceURL := serv.FindSourceURLInText(ctx.RequestCtx(), req.SourceURL)
	if sourceURL == "" {
		return common.NewError(fiber.StatusBadRequest, "no valid source url found")
	}
	// current implement of SendArtworkInfo use a buffered channel, so it will return immediately and run in the background.
	// thus we should use context.Background() here.
	go bot.SendArtworkInfo(context.Background(), sourceURL, req.ChatID, req.AppendCaption)
	return ctx.JSON(common.NewSuccess("ok"))
}

type RequestAdminSendArtworkInfoByTelegramBot struct {
	SourceURL     string `json:"source_url" query:"source_url" form:"source_url"`
	CacheID       string `json:"cache_id" query:"cache_id" form:"cache_id"`
	ChatID        int64  `json:"chat_id" query:"chat_id" form:"chat_id"`
	AppendCaption string `json:"append_caption" query:"append_caption" form:"append_caption"`
	Async         bool   `json:"async" query:"async" form:"async"`
}

type ResponseAdminSendArtworkInfo struct {
	SourceURL string `json:"source_url"`
	ChatID    int64  `json:"chat_id"`
	MessageID int    `json:"message_id,omitempty"`
	Queued    bool   `json:"queued,omitempty"`
}

func HandleAdminSendArtworkInfoByTelegramBot(ctx fiber.Ctx) error {
	bot, ok := common.GetState[common.TelegramBot](ctx, common.StateKeyTelegramBot)
	if !ok {
		return common.NewError(fiber.StatusServiceUnavailable, "telegram bot is not enabled on this node")
	}
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	store := common.MustGetState[kvstor.KVStore](ctx, common.StateKeyKVStore)

	req := new(RequestAdminSendArtworkInfoByTelegramBot)
	if len(ctx.Body()) > 0 {
		if err := ctx.Bind().JSON(req); err != nil {
			return common.NewError(fiber.StatusBadRequest, "invalid JSON request body")
		}
	} else {
		if err := ctx.Bind().All(req); err != nil {
			return err
		}
	}
	if req.ChatID == 0 {
		return common.NewError(fiber.StatusBadRequest, "chat_id is required")
	}
	var sourceURL string
	var err error
	if trimmedURL := strings.TrimSpace(req.SourceURL); trimmedURL != "" {
		sourceURL = serv.FindSourceURLInText(ctx.RequestCtx(), trimmedURL)
		if sourceURL == "" {
			return common.NewError(fiber.StatusBadRequest, "no valid source url found")
		}
	} else {
		sourceURL, err = resolveSourceURL(ctx.RequestCtx(), serv, store, req.SourceURL, req.CacheID)
		if err != nil {
			return err
		}
	}

	if req.Async {
		go bot.SendArtworkInfo(context.Background(), sourceURL, req.ChatID, req.AppendCaption)
		return ctx.Status(fiber.StatusAccepted).JSON(&common.Response[*ResponseAdminSendArtworkInfo]{
			Status:  fiber.StatusAccepted,
			Message: "accepted",
			Data: &ResponseAdminSendArtworkInfo{
				SourceURL: sourceURL,
				ChatID:    req.ChatID,
				Queued:    true,
			},
		})
	}

	msgID, err := bot.SendArtworkInfoSync(ctx.Context(), sourceURL, req.ChatID, req.AppendCaption)
	if err != nil {
		log.Warn("telegram send_artwork_info failed", "chat_id", req.ChatID, "url", sourceURL, "err", err)
		return common.NewErrorWithData(
			fiber.StatusBadGateway,
			service.SanitizeUpstreamError("telegram send artwork info failed", err),
			map[string]any{"code": "telegram_api_failed", "stage": service.PublishStageTelegramSending},
		)
	}
	return ctx.JSON(common.NewSuccess(&ResponseAdminSendArtworkInfo{
		SourceURL: sourceURL,
		ChatID:    req.ChatID,
		MessageID: msgID,
	}))
}

type RequestSendtoChat struct {
	SourceURL        string `json:"source_url"`
	CacheID          string `json:"cache_id"`
	ChatID           int64  `json:"chat_id" validate:"required" message:"chat_id is required"`
	IncludePictures  []int  `json:"include_pictures"`
	ExcludePictures  []int  `json:"exclude_pictures"`
	SelectionExpr    string `json:"selection_expr"`
	AutoExcludePromo bool   `json:"auto_exclude_promo"`
}

type ResponseSendtoChat struct {
	SourceURL     string                           `json:"source_url"`
	ChatID        int64                            `json:"chat_id"`
	SelectedCount int                              `json:"selected_count"`
	TotalCount    int                              `json:"total_count"`
	Messages      []service.TelegramPublishedMedia `json:"messages"`
}

func HandleSendtoChatByTelegramBot(ctx fiber.Ctx) error {
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	store := common.MustGetState[kvstor.KVStore](ctx, common.StateKeyKVStore)
	pub := serv.ChannelPublisher()
	if pub == nil {
		return common.NewError(fiber.StatusServiceUnavailable, "telegram bot is not enabled on this node")
	}
	req := new(RequestSendtoChat)
	if err := ctx.Bind().JSON(req); err != nil {
		return common.NewError(fiber.StatusBadRequest, "invalid JSON request body")
	}
	if req.ChatID == 0 {
		return common.NewError(fiber.StatusBadRequest, "chat_id is required")
	}
	sourceURL, err := resolveSourceURL(ctx.RequestCtx(), serv, store, req.SourceURL, req.CacheID)
	if err != nil {
		return err
	}
	cached, err := serv.GetOrFetchCachedArtwork(ctx.Context(), sourceURL)
	if err != nil {
		return err
	}
	data := cached.Artwork.Data()
	if data == nil {
		return common.NewError(fiber.StatusInternalServerError, "cached artwork data is empty")
	}
	total := len(data.Pictures)
	excluded, _, err := service.ResolvePictureSelection(data.Pictures, req.IncludePictures, req.ExcludePictures, req.SelectionExpr, req.AutoExcludePromo)
	if err != nil {
		if errors.Is(err, errs.ErrInvalidPictureSelection) {
			return common.NewError(fiber.StatusBadRequest, err.Error())
		}
		return err
	}
	var sendTarget shared.ArtworkLike = data
	selected := total
	partial := false
	if len(excluded) > 0 && total > 0 {
		filtered, err := service.FilterCachedArtworkPictures(data, excluded)
		if err != nil {
			return common.NewError(fiber.StatusBadRequest, err.Error())
		}
		sendTarget = filtered
		selected = len(filtered.Pictures)
		partial = selected < total
	} else {
		// If the artwork is already published and sent in full, use the canonical Artwork entity
		// so caption links reference the real Artwork ID rather than the cache row PK.
		existing, err := serv.GetArtworkByURL(ctx.RequestCtx(), cached.GetSourceURL())
		if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
			return err
		}
		if existing != nil {
			sendTarget = existing
		}
	}

	metas, err := pub.SendToChat(ctx.Context(), req.ChatID, sendTarget)
	if err != nil {
		log.Warn("telegram sendto failed", "chat_id", req.ChatID, "url", cached.GetSourceURL(), "err", err)
		return common.NewErrorWithData(
			fiber.StatusBadGateway,
			service.SanitizeUpstreamError("telegram send failed", err),
			map[string]any{"code": "telegram_api_failed", "stage": service.PublishStageTelegramSending},
		)
	}
	if !partial {
		if err := serv.MergeCachedArtworkTelegramFileIDs(ctx.Context(), cached.GetSourceURL(), pub.BotID(), metas); err != nil {
			log.Warn("failed to persist telegram file_ids after sendto", "url", cached.GetSourceURL(), "err", err)
		}
	}
	return ctx.JSON(common.NewSuccess(&ResponseSendtoChat{
		SourceURL:     cached.GetSourceURL(),
		ChatID:        req.ChatID,
		SelectedCount: selected,
		TotalCount:    total,
		Messages:      metas,
	}))
}

const maxDeleteTelegramMessages = 10

type RequestDeleteTelegramMessages struct {
	ChatID     int64 `json:"chat_id"`
	MessageIDs []int `json:"message_ids"`
}

func HandleDeleteTelegramMessages(ctx fiber.Ctx) error {
	req := new(RequestDeleteTelegramMessages)
	hasBody, err := decodeStrictOptionalJSON(ctx.Body(), req)
	if err != nil {
		return err
	}
	if !hasBody {
		return common.NewError(fiber.StatusBadRequest, "JSON request body is required")
	}
	if req.ChatID == 0 {
		return common.NewError(fiber.StatusBadRequest, "chat_id is required")
	}
	if len(req.MessageIDs) == 0 {
		return common.NewError(fiber.StatusBadRequest, "message_ids is required")
	}
	if len(req.MessageIDs) > maxDeleteTelegramMessages {
		return common.NewError(fiber.StatusBadRequest, "message_ids must contain at most 10 items")
	}
	for _, mid := range req.MessageIDs {
		if mid <= 0 {
			return common.NewError(fiber.StatusBadRequest, "message_ids must contain only positive integers")
		}
	}

	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	if serv.ChannelPublisher() == nil {
		return common.NewErrorWithData(
			fiber.StatusServiceUnavailable,
			"telegram bot is not enabled on this node",
			map[string]any{"code": "telegram_unavailable"},
		)
	}

	res, err := serv.DeleteTelegramMessages(ctx.Context(), req.ChatID, req.MessageIDs)
	if err != nil {
		switch {
		case errors.Is(err, errs.ErrChannelUnavailable):
			return common.NewErrorWithData(
				fiber.StatusServiceUnavailable,
				"telegram bot is not enabled on this node",
				map[string]any{"code": "telegram_unavailable"},
			)
		default:
			if se, ok := errors.AsType[*service.PublishStageError](err); ok {
				log.Warn("delete telegram messages failed", "chat_id", req.ChatID, "stage", se.Stage, "code", se.Code, "reason", se.Message)
				return common.NewErrorWithData(
					fiber.StatusBadGateway,
					se.Message,
					stageErrorResponseData(se),
				)
			}
			return err
		}
	}
	keyID := ""
	if keyEnt := common.GetAuthenticatedAPIKey(ctx); keyEnt != nil {
		keyID = keyEnt.ID.Hex()
	}
	log.Info("deleted telegram messages via admin api", "api_key_id", keyID, "chat_id", res.ChatID, "message_ids", res.DeletedMessageIDs)
	return ctx.JSON(common.NewSuccess(map[string]any{
		"deleted":             true,
		"chat_id":             res.ChatID,
		"deleted_message_ids": res.DeletedMessageIDs,
	}))
}

func HandleDeleteArtworkTelegramMessages(ctx fiber.Ctx) error {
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

	res, warnings, err := serv.DeleteArtworkTelegramMessages(ctx.Context(), id, chatID)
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
				log.Warn("delete artwork telegram messages failed", "artwork_id", id.Hex(), "stage", se.Stage, "code", se.Code, "reason", se.Message)
				return common.NewErrorWithData(
					fiber.StatusBadGateway,
					se.Message,
					stageErrorResponseData(se),
				)
			}
			return err
		}
	}
	payload := map[string]any{
		"deleted":    true,
		"artwork_id": id.Hex(),
		"telegram":   res,
	}
	if len(warnings) > 0 {
		payload["warnings"] = warnings
	}
	return ctx.JSON(common.NewSuccess(payload))
}
