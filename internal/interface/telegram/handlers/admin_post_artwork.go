package handlers

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/telegram/handlers/utils"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegohandler"
	"github.com/mymmrac/telego/telegoutil"
	"github.com/samber/oops"
)

func PostArtworkCallbackQuery(ctx *telegohandler.Context, query telego.CallbackQuery) error {
	serv, err := requireService(ctx)
	if err != nil {
		return err
	}
	store, err := requireKVStore(ctx)
	if err != nil {
		return err
	}
	if !utils.CheckPermissionForQuery(ctx, serv, query, shared.PermissionPostArtwork) {
		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
			CallbackQueryID: query.ID,
			Text:            "你没有发布作品的权限",
			ShowAlert:       true,
			CacheTime:       60,
		})
		return nil
	}
	queryDataSlice := strings.Split(query.Data, " ")
	reverseR18 := queryDataSlice[0] == "post_artwork_r18"
	dataID := queryDataSlice[1]
	sourceURL, err := kvstor.Get[string](ctx, store, dataID)
	if err != nil {
		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
			CallbackQueryID: query.ID,
			Text:            "获取回调数据失败",
			ShowAlert:       true,
			CacheTime:       60,
		})
		return nil
	}
	cachedArtwork, err := serv.GetOrFetchCachedArtwork(ctx, sourceURL)
	if err != nil {
		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
			CallbackQueryID: query.ID,
			Text:            "获取作品信息失败 " + err.Error(),
			ShowAlert:       true,
			CacheTime:       60,
		})
		return nil
	}
	if cachedArtwork.Status == shared.ArtworkStatusPosting {
		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
			CallbackQueryID: query.ID,
			Text:            "该作品正在发布中",
			ShowAlert:       true,
			CacheTime:       60,
		})
		return nil
	}

	artwork := cachedArtwork.Artwork.Data()
	totalPics := len(artwork.Pictures)
	excluded, _ := utils.LoadExcludedPictures(ctx, store, dataID)
	excluded = utils.NormalizeExcluded(excluded, totalPics)
	selectedCount := totalPics
	if totalPics > 0 && len(excluded) > 0 {
		filtered, filterErr := utils.FilterCachedArtworkPictures(artwork, excluded)
		if filterErr != nil {
			ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
				CallbackQueryID: query.ID,
				Text:            filterErr.Error(),
				ShowAlert:       true,
			})
			return nil
		}
		selectedCount = len(filtered.Pictures)
	}

	meta, err := requireMeta(ctx)
	if err != nil {
		return err
	}
	if !meta.ChannelAvailable() {
		return nil
	}

	log.Info("posting artwork", "url", sourceURL, "selected_pics", selectedCount, "total_pics", totalPics)

	captionPrefix := fmt.Sprintf("正在发布: %s", artwork.SourceURL)
	if totalPics > 0 && selectedCount < totalPics {
		captionPrefix = fmt.Sprintf("正在发布 (%d/%d): %s", selectedCount, totalPics, artwork.SourceURL)
	}
	ctx.Bot().EditMessageCaption(ctx, &telego.EditMessageCaptionParams{
		ChatID:      telegoutil.ID(query.Message.GetChat().ID),
		MessageID:   query.Message.GetMessageID(),
		Caption:     captionPrefix,
		ReplyMarkup: nil,
	})

	res, err := utils.PublishArtworkWithTelegramFeedback(
		ctx,
		ctx.Bot(),
		serv,
		meta,
		service.PublishArtworkRequest{
			SourceURL:             sourceURL,
			ExcludePictureIndexes: excluded,
			ReverseR18:            reverseR18,
			ForceUndelete:         true,
			DedupPolicy:           service.DedupPolicyWarn,
		},
		query.Message.GetChat().ChatID(),
		query.Message.GetMessageID(),
		query.Message.GetMessageID(),
	)
	if err != nil {
		log.Errorf("failed to post and create artwork: %s", err)
		ctx.Bot().EditMessageCaption(ctx, &telego.EditMessageCaptionParams{
			ChatID:    telegoutil.ID(query.Message.GetChat().ID),
			MessageID: query.Message.GetMessageID(),
			Caption:   "发布失败: " + err.Error() + "\n" + time.Now().Format("2006-01-02 15:04:05"),
		})
		return nil
	}

	utils.DeleteExcludedPictures(ctx, store, dataID)
	awEnt := res.Artwork
	doneCaption := fmt.Sprintf("发布成功: %s / %s\n%s", awEnt.Title, awEnt.GetSourceURL(), time.Now().Format("2006-01-02 15:04:05"))
	if res.TotalCount > 0 && res.SelectedCount < res.TotalCount {
		doneCaption = fmt.Sprintf("发布成功 (%d/%d): %s / %s\n%s", res.SelectedCount, res.TotalCount, awEnt.Title, awEnt.GetSourceURL(), time.Now().Format("2006-01-02 15:04:05"))
	}
	_, err = ctx.Bot().EditMessageCaption(ctx, &telego.EditMessageCaptionParams{
		ChatID:      telegoutil.ID(query.Message.GetChat().ID),
		MessageID:   query.Message.GetMessageID(),
		Caption:     doneCaption,
		ReplyMarkup: telegoutil.InlineKeyboard(utils.GetPostedArtworkInlineKeyboardButton(awEnt, meta)),
	})
	return err
}

func PostArtworkCommand(ctx *telegohandler.Context, message telego.Message) error {
	serv, err := requireService(ctx)
	if err != nil {
		return err
	}
	if !utils.CheckPermissionInGroup(ctx, serv, message, shared.PermissionPostArtwork) {
		return oops.Errorf("user %d has no permission to post artwork", message.From.ID)
	}
	_, _, args := telegoutil.ParseCommand(message.Text)
	if len(args) == 0 && message.ReplyToMessage == nil {
		utils.ReplyMessage(ctx, message, "请提供作品链接, 或回复一条消息\n支持选图示例: /post -3 | /post -last | /post -21-30 | /post 1-3 5 | /post r18 -last")
		return nil
	}
	var sourceURL string
	var selArgs []string
	for _, arg := range args {
		if sourceURL == "" {
			if found := serv.FindSourceURLInText(ctx, arg); found != "" {
				sourceURL = found
				continue
			}
		}
		selArgs = append(selArgs, arg)
	}
	if sourceURL == "" && message.ReplyToMessage != nil {
		sourceURL = utils.FindSourceURLInMessage(ctx, serv, message.ReplyToMessage)
	}
	if sourceURL == "" {
		utils.ReplyMessage(ctx, message, "不支持的链接")
		return nil
	}
	if awEnt, _ := serv.GetArtworkByURL(ctx, sourceURL); awEnt != nil {
		utils.ReplyMessage(ctx, message, "作品已存在")
		return nil
	}
	cachedArtwork, err := serv.GetOrFetchCachedArtwork(ctx, sourceURL)
	if err != nil {
		log.Errorf("failed to get or fetch cached artwork: %s", err)
		utils.ReplyMessage(ctx, message, "获取作品信息失败: "+err.Error())
		return nil
	}
	if cachedArtwork.Status != shared.ArtworkStatusCached {
		utils.ReplyMessage(ctx, message, "该作品已发布或正在发布中")
		return nil
	}
	artwork := cachedArtwork.Artwork.Data()
	totalPics := len(artwork.Pictures)
	excluded, reverseR18, err := utils.ParsePostSelectionArgs(selArgs, totalPics)
	if err != nil {
		utils.ReplyMessage(ctx, message, "选图参数错误: "+err.Error())
		return nil
	}
	selectedCount := totalPics - len(excluded)

	meta, err := requireMeta(ctx)
	if err != nil {
		return err
	}
	if !meta.ChannelAvailable() {
		return nil
	}

	waitText := "正在发布..."
	if totalPics > 0 && selectedCount < totalPics {
		waitText = fmt.Sprintf("正在发布 (%d/%d)...", selectedCount, totalPics)
	}
	var waitMsgID int
	msg, err := utils.ReplyMessage(ctx, message, waitText)
	if err == nil && msg != nil {
		waitMsgID = msg.MessageID
		defer ctx.Bot().DeleteMessage(ctx, telegoutil.Delete(msg.Chat.ChatID(), msg.MessageID))
	}

	res, err := utils.PublishArtworkWithTelegramFeedback(
		ctx,
		ctx.Bot(),
		serv,
		meta,
		service.PublishArtworkRequest{
			SourceURL:             sourceURL,
			ExcludePictureIndexes: excluded,
			ReverseR18:            reverseR18,
			DedupPolicy:           service.DedupPolicyWarn,
		},
		message.GetChat().ChatID(),
		waitMsgID,
		message.MessageID,
	)
	if err != nil {
		switch {
		case errors.Is(err, errs.ErrArtworkAlreadyExist):
			utils.ReplyMessage(ctx, message, "作品已存在")
		case errors.Is(err, errs.ErrArtworkPosting):
			utils.ReplyMessage(ctx, message, "该作品正在发布中")
		default:
			utils.ReplyMessage(ctx, message, "发布失败: "+err.Error())
		}
		return nil
	}

	awEnt := res.Artwork
	doneText := fmt.Sprintf("发布成功: %s / %s", awEnt.Title, awEnt.GetSourceURL())
	if res.TotalCount > 0 && res.SelectedCount < res.TotalCount {
		doneText = fmt.Sprintf("发布成功 (%d/%d): %s / %s", res.SelectedCount, res.TotalCount, awEnt.Title, awEnt.GetSourceURL())
	}
	_, _ = ctx.Bot().SendMessage(ctx, telegoutil.Message(message.Chat.ChatID(), doneText).
		WithReplyParameters(&telego.ReplyParameters{MessageID: message.MessageID}).
		WithReplyMarkup(telegoutil.InlineKeyboard(utils.GetPostedArtworkInlineKeyboardButton(awEnt, meta))))
	return nil
}
