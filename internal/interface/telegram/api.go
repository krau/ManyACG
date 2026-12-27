package telegram

import (
	"context"

	"github.com/krau/ManyACG/internal/interface/telegram/handlers/utils"
	"github.com/krau/ManyACG/internal/service"
	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoutil"
)

// NotifyAdminSimilarPictures sends duplicate-picture alerts for background publishes (e.g. scheduler)
// to the primary configured Telegram admin.
func (b *BotApp) NotifyAdminSimilarPictures(ctx context.Context, res *service.PublishArtworkResult) {
	if b == nil || b.bot == nil || res == nil || len(res.SimilarPictures) == 0 {
		return
	}
	var adminID telego.ChatID
	if len(b.cfg.Admins) > 0 {
		adminID = telegoutil.ID(b.cfg.Admins[0])
	} else {
		adminIDs, _ := b.serv.GetAdminUserIDs(ctx)
		if len(adminIDs) > 0 {
			adminID = telegoutil.ID(adminIDs[0])
		}
	}
	utils.NotifySimilarPicturesToChat(ctx, b.bot, b.meta, adminID, 0, res)
}

type artworkInfoTask struct {
	ctx           context.Context
	sourceUrl     string
	chatID        int64
	appendCaption string
}

func (b *BotApp) SendArtworkInfo(ctx context.Context, sourceUrl string, chatID int64, appendCaption string) {
	b.artworkInfoQueue <- artworkInfoTask{
		ctx:           ctx,
		sourceUrl:     sourceUrl,
		chatID:        chatID,
		appendCaption: appendCaption,
	}
}

// SendArtworkInfoSync sends the artwork info card synchronously and returns the sent Telegram message ID.
func (b *BotApp) SendArtworkInfoSync(ctx context.Context, sourceUrl string, chatID int64, appendCaption string) (int, error) {
	msg, err := utils.SendArtworkInfoWithResult(
		ctx,
		b.store,
		b.bot,
		b.meta,
		b.serv,
		sourceUrl,
		telegoutil.ID(chatID),
		utils.SendArtworkInfoOptions{
			AppendCaption: appendCaption,
			HasPermission: true,
		},
	)
	if err != nil {
		if msg != nil {
			return msg.MessageID, err
		}
		return 0, err
	}
	if msg == nil {
		return 0, nil
	}
	return msg.MessageID, nil
}
