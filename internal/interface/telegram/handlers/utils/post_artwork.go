package utils

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/krau/ManyACG/internal/interface/telegram/metautil"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoutil"
)

const telegramNotifyTimeout = 30 * time.Second

// PublishArtworkWithTelegramFeedback delegates publishing to serv.PublishArtwork while streaming
// stage progress to editMessageID's inline keyboard and sending duplicate alerts replying to replyToMessageID.
func PublishArtworkWithTelegramFeedback(
	ctx context.Context,
	bot *telego.Bot,
	serv *service.Service,
	meta *metautil.MetaData,
	req service.PublishArtworkRequest,
	fromChatID telego.ChatID,
	editMessageID int,
	replyToMessageID int,
) (*service.PublishArtworkResult, error) {
	showProgress := fromChatID.ID != 0 || fromChatID.Username != ""

	editReplyMarkupText := func(text string) {
		if !showProgress || editMessageID == 0 || bot == nil {
			return
		}
		_, err := bot.EditMessageReplyMarkup(ctx, telegoutil.EditMessageReplyMarkup(
			fromChatID,
			editMessageID,
			telegoutil.InlineKeyboard([]telego.InlineKeyboardButton{
				telegoutil.InlineKeyboardButton(text).WithCallbackData("noop"),
			}),
		))
		if err != nil {
			log.Warn("failed to edit reply markup", "err", err)
		}
	}

	origHooks := req.Hooks
	req.Hooks = &service.PublishHooks{
		OnStage: func(stage service.PublishStage, detail string) {
			if origHooks != nil && origHooks.OnStage != nil {
				origHooks.OnStage(stage, detail)
			}
			if detail != "" {
				editReplyMarkupText(detail)
			}
		},
	}

	res, err := serv.PublishArtwork(ctx, req)
	if err != nil {
		return res, err
	}

	if showProgress && res != nil && res.Artwork != nil && len(res.SimilarPictures) > 0 {
		NotifySimilarPicturesToChat(ctx, bot, meta, fromChatID, replyToMessageID, res)
	}
	if showProgress && bot != nil && res != nil && len(res.Warnings) > 0 {
		var sb strings.Builder
		sb.WriteString("⚠️ 作品已发布，但有以下提示：")
		for _, w := range res.Warnings {
			sb.WriteString("\n• ")
			sb.WriteString(EscapeHTML(w))
		}
		warnText := sb.String()
		go func() {
			sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), telegramNotifyTimeout)
			defer cancel()
			msg := telegoutil.Message(fromChatID, warnText).WithParseMode(telego.ModeHTML)
			if replyToMessageID != 0 {
				msg = msg.WithReplyParameters(&telego.ReplyParameters{MessageID: replyToMessageID})
			}
			if _, sendErr := bot.SendMessage(sendCtx, msg); sendErr != nil {
				log.Warn("failed to send publish warnings", "err", sendErr)
			}
		}()
	}
	return res, nil
}

// NotifySimilarPicturesToChat sends HTML duplicate-picture notifications to chatID with a bounded timeout.
func NotifySimilarPicturesToChat(
	ctx context.Context,
	bot *telego.Bot,
	meta *metautil.MetaData,
	chatID telego.ChatID,
	replyToMessageID int,
	res *service.PublishArtworkResult,
) {
	if bot == nil || res == nil || res.Artwork == nil || len(res.SimilarPictures) == 0 {
		return
	}
	if chatID.ID == 0 && chatID.Username == "" {
		return
	}
	send := func(text string) {
		go func() {
			sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), telegramNotifyTimeout)
			defer cancel()
			msg := telegoutil.Message(chatID, text).WithParseMode(telego.ModeHTML)
			if replyToMessageID != 0 {
				msg = msg.WithReplyParameters(&telego.ReplyParameters{MessageID: replyToMessageID})
			}
			if _, err := bot.SendMessage(sendCtx, msg); err != nil {
				log.Warn("failed to send similar picture alert", "err", err)
			}
		}()
	}

	ent := res.Artwork
	byIndex := make(map[uint][]service.SimilarPictureHit)
	order := make([]uint, 0)
	for _, hit := range res.SimilarPictures {
		idx := hit.PublishedPictureIndex
		if _, exists := byIndex[idx]; !exists {
			order = append(order, idx)
		}
		byIndex[idx] = append(byIndex[idx], hit)
	}

	for _, idx := range order {
		sims := byIndex[idx]
		picURL := ent.SourceURL
		if meta != nil && meta.ChannelAvailable() {
			for _, pic := range ent.Pictures {
				if pic.OrderIndex == idx {
					if msgID := pic.TelegramInfo.Data().MessageID(meta.ChannelChatID().ID); msgID != 0 {
						picURL = meta.ChannelMessageURL(msgID)
					}
					break
				}
			}
		}
		var text strings.Builder
		text.WriteString(fmt.Sprintf("检测到 %d 张与作品 <a href='%s'>%s 第 %d 张图片</a>相似的图片", len(sims), picURL, EscapeHTML(ent.Title), idx))
		for j, sim := range sims {
			simURL := sim.MatchedSourceURL
			if sim.Telegram != nil && sim.Telegram.MessageURL != "" {
				simURL = sim.Telegram.MessageURL
			}
			text.WriteString(fmt.Sprintf("\n\n%d - <a href='%s'>%s_%d</a>", j+1, simURL, EscapeHTML(sim.MatchedTitle), sim.MatchedOrderIndex))
		}
		send(text.String())
	}
}
