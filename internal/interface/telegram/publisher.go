package telegram

import (
	"context"
	"slices"
	"strings"

	"github.com/krau/ManyACG/internal/interface/telegram/handlers/utils"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoutil"
	"github.com/samber/oops"
)

var _ service.ChannelPublisher = (*BotApp)(nil)

func (b *BotApp) Available() bool {
	return b != nil && b.bot != nil && b.meta != nil && b.meta.ChannelAvailable()
}

func (b *BotApp) ChannelID() int64 {
	if b == nil || b.meta == nil {
		return 0
	}
	return b.meta.ChannelChatID().ID
}

func (b *BotApp) BotID() int64 {
	if b == nil || b.meta == nil {
		return 0
	}
	return b.meta.BotID()
}

func (b *BotApp) ChannelMessageURL(messageID int) string {
	if b == nil || b.meta == nil || messageID == 0 {
		return ""
	}
	return b.meta.ChannelMessageURL(messageID)
}

func (b *BotApp) PublishArtwork(ctx context.Context, artwork *entity.CachedArtworkData) ([]service.TelegramPublishedMedia, error) {
	if !b.Available() {
		return nil, oops.New("telegram channel publisher is not available")
	}
	caption := utils.ChannelArtworkCaption(ctx, b.store, artwork)
	results, err := utils.SendArtworkMediaGroupWithCaption(ctx, b.bot, b.serv, b.meta, b.meta.ChannelChatID(), artwork, caption)
	if err != nil {
		return nil, err
	}
	return b.convertMediaGroupResults(b.meta.ChannelChatID().ID, results), nil
}

func (b *BotApp) RefreshCaption(ctx context.Context, artwork *entity.Artwork) error {
	if b == nil || b.bot == nil || b.meta == nil {
		return errs.ErrChannelUnavailable
	}
	if artwork == nil {
		return errs.ErrArtworkNotInChannel
	}
	first := artwork.FirstMedia()
	if first == nil {
		return errs.ErrArtworkNotInChannel
	}
	var chatIDs []int64
	for chatID, msg := range first.GetTelegramInfo().Messages {
		if chatID != 0 && msg.MessageID > 0 {
			chatIDs = append(chatIDs, chatID)
		}
	}
	if len(chatIDs) == 0 {
		return errs.ErrArtworkNotInChannel
	}
	slices.Sort(chatIDs)
	for _, chatID := range chatIDs {
		if err := b.RefreshCaptionInChat(ctx, chatID, artwork); err != nil {
			return err
		}
	}
	return nil
}

func (b *BotApp) RefreshCaptionInChat(ctx context.Context, chatID int64, artwork *entity.Artwork) error {
	if b == nil || b.bot == nil || b.meta == nil {
		return errs.ErrChannelUnavailable
	}
	if chatID == 0 || artwork == nil {
		return errs.ErrArtworkNotInChannel
	}
	first := artwork.FirstMedia()
	if first == nil {
		return errs.ErrArtworkNotInChannel
	}
	msgID := first.GetTelegramInfo().MessageID(chatID)
	if msgID == 0 {
		return errs.ErrArtworkNotInChannel
	}
	caption := utils.ChannelArtworkCaption(ctx, b.store, artwork)
	_, err := b.bot.EditMessageCaption(ctx, telegoutil.
		EditMessageCaption(telegoutil.ID(chatID), msgID, caption).
		WithParseMode(telego.ModeHTML))
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "message is not modified") {
		return nil
	}
	return err
}

func (b *BotApp) SendToChat(ctx context.Context, chatID int64, artwork shared.ArtworkLike) ([]service.TelegramPublishedMedia, error) {
	if b == nil || b.bot == nil || b.meta == nil {
		return nil, oops.New("telegram bot is not available")
	}
	caption := utils.ChannelArtworkCaption(ctx, b.store, artwork)
	results, err := utils.SendArtworkMediaGroupWithCaption(ctx, b.bot, b.serv, b.meta, telegoutil.ID(chatID), artwork, caption)
	if err != nil {
		return nil, err
	}
	return b.convertMediaGroupResults(chatID, results), nil
}

func (b *BotApp) DeleteMessages(ctx context.Context, chatID int64, messageIDs []int) error {
	if b == nil || b.bot == nil {
		return errs.ErrChannelUnavailable
	}
	if chatID == 0 {
		return oops.New("chat_id is required")
	}
	cleaned := make([]int, 0, len(messageIDs))
	for _, id := range messageIDs {
		if id > 0 {
			cleaned = append(cleaned, id)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	slices.Sort(cleaned)
	cleaned = slices.Compact(cleaned)

	target := telegoutil.ID(chatID)
	const maxBatch = 100
	for start := 0; start < len(cleaned); start += maxBatch {
		end := min(start+maxBatch, len(cleaned))
		if err := b.bot.DeleteMessages(ctx, &telego.DeleteMessagesParams{
			ChatID:     target,
			MessageIDs: cleaned[start:end],
		}); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "message to delete not found") {
				continue
			}
			return err
		}
	}
	return nil
}

func (b *BotApp) convertMediaGroupResults(chatID int64, results []utils.MediaGroupResultMessage) []service.TelegramPublishedMedia {
	out := make([]service.TelegramPublishedMedia, 0, len(results))
	isMainChannel := b.meta != nil && chatID == b.meta.ChannelChatID().ID
	for _, r := range results {
		var mt service.PublishedMediaType
		switch r.Type {
		case utils.MediaResultTypePhoto:
			mt = service.PublishedMediaTypePhoto
		case utils.MediaResultTypeUgoira:
			mt = service.PublishedMediaTypeUgoira
		case utils.MediaResultTypeVideo:
			mt = service.PublishedMediaTypeVideo
		default:
			continue
		}
		meta := service.TelegramPublishedMedia{
			MediaType:    mt,
			Index:        r.Index,
			ChatID:       chatID,
			MessageID:    r.Message.MessageID,
			MediaGroupID: r.Message.MediaGroupID,
			FileID:       r.FileID,
		}
		if isMainChannel && r.Message.MessageID != 0 {
			meta.MessageURL = b.meta.ChannelMessageURL(r.Message.MessageID)
		}
		out = append(out, meta)
	}
	return out
}
