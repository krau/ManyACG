package handlers

import (
	"fmt"
	"strings"
	"time"

	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/telegram/handlers/utils"
	"github.com/krau/ManyACG/internal/shared"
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
		artwork = filtered
	}

	if err := serv.UpdateCachedArtworkStatusByURL(ctx, sourceURL, shared.ArtworkStatusPosting); err != nil {
		log.Errorf("更新缓存作品状态失败: %s", err)
		return oops.Wrapf(err, "failed to update cached artwork status")
	}
	log.Info("posting artwork", "url", sourceURL, "selected_pics", len(artwork.Pictures), "total_pics", totalPics)

	captionPrefix := fmt.Sprintf("正在发布: %s", artwork.SourceURL)
	if totalPics > 0 && len(artwork.Pictures) < totalPics {
		captionPrefix = fmt.Sprintf("正在发布 (%d/%d): %s", len(artwork.Pictures), totalPics, artwork.SourceURL)
	}
	ctx.Bot().EditMessageCaption(ctx, &telego.EditMessageCaptionParams{
		ChatID:      telegoutil.ID(query.Message.GetChat().ID),
		MessageID:   query.Message.GetMessageID(),
		Caption:     captionPrefix,
		ReplyMarkup: nil,
	})
	if err := serv.CancelDeletedByURL(ctx, sourceURL); err != nil {
		log.Errorf("取消删除记录失败: %s", err)
		ctx.Bot().EditMessageCaption(ctx, &telego.EditMessageCaptionParams{
			ChatID:    telegoutil.ID(query.Message.GetChat().ID),
			MessageID: query.Message.GetMessageID(),
			Caption:   "取消删除记录失败: " + err.Error(),
		})
		return nil
	}
	if reverseR18 {
		artwork.R18 = !artwork.R18
	}
	meta, err := requireMeta(ctx)
	if err != nil {
		return err
	}
	if meta.ChannelAvailable() {
		if err := utils.PostAndCreateArtwork(ctx, ctx.Bot(), serv, meta, store, artwork, query.Message.GetChat().ChatID(), meta.ChannelChatID(), query.Message.GetMessageID()); err != nil {
			log.Errorf("failed to post and create artwork: %s", err)
			ctx.Bot().EditMessageCaption(ctx, &telego.EditMessageCaptionParams{
				ChatID:    telegoutil.ID(query.Message.GetChat().ID),
				MessageID: query.Message.GetMessageID(),
				Caption:   "发布失败: " + err.Error() + "\n" + time.Now().Format("2006-01-02 15:04:05"),
			})
			if err := serv.UpdateCachedArtworkStatusByURL(ctx, sourceURL, shared.ArtworkStatusCached); err != nil {
				// log.Warnf("更新缓存作品状态失败: %s", err)
				log.Error("failed to update cached artwork status", "err", err)
			}
			return nil
		}
		utils.DeleteExcludedPictures(ctx, store, dataID)
		awEnt, err := serv.GetArtworkByURL(ctx, sourceURL)
		if err != nil {
			return oops.Wrapf(err, "failed to get created artwork by url")
		}
		doneCaption := fmt.Sprintf("发布成功: %s / %s\n%s", awEnt.Title, awEnt.GetSourceURL(), time.Now().Format("2006-01-02 15:04:05"))
		if totalPics > 0 && len(artwork.Pictures) < totalPics {
			doneCaption = fmt.Sprintf("发布成功 (%d/%d): %s / %s\n%s", len(artwork.Pictures), totalPics, awEnt.Title, awEnt.GetSourceURL(), time.Now().Format("2006-01-02 15:04:05"))
		}
		_, err = ctx.Bot().EditMessageCaption(ctx, &telego.EditMessageCaptionParams{
			ChatID:      telegoutil.ID(query.Message.GetChat().ID),
			MessageID:   query.Message.GetMessageID(),
			Caption:     doneCaption,
			ReplyMarkup: telegoutil.InlineKeyboard(utils.GetPostedArtworkInlineKeyboardButton(awEnt, meta)),
		})
		return err
	}
	return nil
}

func PostArtworkCommand(ctx *telegohandler.Context, message telego.Message) error {
	serv, err := requireService(ctx)
	if err != nil {
		return err
	}
	store, err := requireKVStore(ctx)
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
			if found := serv.FindSourceURL(arg); found != "" {
				sourceURL = found
				continue
			}
		}
		selArgs = append(selArgs, arg)
	}
	if sourceURL == "" && message.ReplyToMessage != nil {
		sourceURL = utils.FindSourceURLInMessage(serv, message.ReplyToMessage)
	}
	if sourceURL == "" {
		utils.ReplyMessage(ctx, message, "不支持的链接")
		return nil
	}
	awEnt, _ := serv.GetArtworkByURL(ctx, sourceURL)
	if awEnt != nil {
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
	if len(excluded) > 0 {
		filtered, filterErr := utils.FilterCachedArtworkPictures(artwork, excluded)
		if filterErr != nil {
			utils.ReplyMessage(ctx, message, "选图参数错误: "+filterErr.Error())
			return nil
		}
		artwork = filtered
	}
	if reverseR18 {
		artwork.R18 = !artwork.R18
	}

	waitText := "正在发布..."
	if totalPics > 0 && len(artwork.Pictures) < totalPics {
		waitText = fmt.Sprintf("正在发布 (%d/%d)...", len(artwork.Pictures), totalPics)
	}
	msg, err := utils.ReplyMessage(ctx, message, waitText)
	if err == nil && msg != nil {
		defer ctx.Bot().DeleteMessage(ctx, telegoutil.Delete(msg.Chat.ChatID(), msg.MessageID))
	}

	meta, err := requireMeta(ctx)
	if err != nil {
		return err
	}
	if meta.ChannelAvailable() {
		if err := utils.PostAndCreateArtwork(ctx, ctx.Bot(), serv, meta, store, artwork, message.GetChat().ChatID(), meta.ChannelChatID(), message.MessageID); err != nil {
			utils.ReplyMessage(ctx, message, "发布失败: "+err.Error())
			return nil
		}
		awEnt, err := serv.GetArtworkByURL(ctx, sourceURL)
		if err != nil {
			return oops.Wrapf(err, "failed to get created artwork by url")
		}
		doneText := fmt.Sprintf("发布成功: %s / %s", awEnt.Title, awEnt.GetSourceURL())
		if totalPics > 0 && len(artwork.Pictures) < totalPics {
			doneText = fmt.Sprintf("发布成功 (%d/%d): %s / %s", len(artwork.Pictures), totalPics, awEnt.Title, awEnt.GetSourceURL())
		}
		_, _ = ctx.Bot().SendMessage(ctx, telegoutil.Message(message.Chat.ChatID(), doneText).
			WithReplyParameters(&telego.ReplyParameters{MessageID: message.MessageID}).
			WithReplyMarkup(telegoutil.InlineKeyboard(utils.GetPostedArtworkInlineKeyboardButton(awEnt, meta))))
	}
	return nil
}

// func ArtworkPreview(ctx *telegohandler.Context, query telego.CallbackQuery) error {
// 	serv := service.FromContext(ctx)
// 	if !utils.CheckPermissionForQuery(ctx, serv, query, shared.PermissionPostArtwork) {
// 		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 			CallbackQueryID: query.ID,
// 			Text:            "你没有发布作品的权限",
// 			ShowAlert:       true,
// 			CacheTime:       60,
// 		})
// 		return nil
// 	}
// 	queryDataSlice := strings.Split(query.Data, " ")
// 	dataID := queryDataSlice[1]
// 	sourceURL, err := serv.GetStringDataByID(ctx, dataID)
// 	if err != nil {
// 		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 			CallbackQueryID: query.ID,
// 			Text:            "获取回调数据失败 " + err.Error(),
// 			ShowAlert:       true,
// 			CacheTime:       60,
// 		})
// 		return nil
// 	}
// 	cachedArtworkEnt, err := serv.GetOrFetchCachedArtwork(ctx, sourceURL)
// 	if err != nil {
// 		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 			CallbackQueryID: query.ID,
// 			Text:            "获取作品信息失败 " + err.Error(),
// 			ShowAlert:       true,
// 			CacheTime:       60,
// 		})
// 		return nil
// 	}
// 	if cachedArtworkEnt.Status != shared.ArtworkStatusCached {
// 		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 			CallbackQueryID: query.ID,
// 			Text:            "该作品已发布或正在发布中",
// 			ShowAlert:       true,
// 			CacheTime:       60,
// 		})
// 		return nil
// 	}
// 	cachedArtwork := cachedArtworkEnt.Artwork.Data()
// 	var callbackMessage *telego.Message
// 	if query.Message.IsAccessible() {
// 		callbackMessage = query.Message.(*telego.Message)
// 	} else {
// 		log.Warnf("callback message is not accessible")
// 		return nil
// 	}
// 	meta := metautil.FromContext(ctx)
// 	postArtworkKeyboard := [][]telego.InlineKeyboardButton{
// 		{
// 			telegoutil.InlineKeyboardButton("发布").WithCallbackData("post_artwork " + dataID),
// 			telegoutil.InlineKeyboardButton("发布(反转R18)").WithCallbackData("post_artwork_r18 " + dataID),
// 		},
// 		{
// 			telegoutil.InlineKeyboardButton("查重").WithCallbackData("search_picture " + dataID),
// 			telegoutil.InlineKeyboardButton("预览发布").WithURL(meta.BotDeepLink("info", dataID)),
// 		},
// 	}

// 	currentPictureIndexStr := queryDataSlice[4]
// 	// 此处为当前图片在 cachedArtwork.Pictures 中的 Index 字段, 从0开始
// 	// 由于隐藏机制的存在, 呈递到界面的图片索引不一定连续
// 	currentPictureIndex, err := strconv.Atoi(currentPictureIndexStr)
// 	if err != nil {
// 		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 			CallbackQueryID: query.ID,
// 			Text:            "解析回调数据错误: " + err.Error(),
// 			ShowAlert:       true,
// 			CacheTime:       60,
// 		})
// 		return nil
// 	}
// 	opera := queryDataSlice[2]
// 	if opera == "delete" {
// 		if err := serv.HideCachedArtworkPicture(ctx, cachedArtworkEnt, currentPictureIndex); err != nil {
// 			ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 				CallbackQueryID: query.ID,
// 				Text:            "删除失败: " + err.Error(),
// 				ShowAlert:       true,
// 				CacheTime:       60,
// 			})
// 			return nil
// 		}
// 		cachedArtworkEnt, err = serv.GetCachedArtworkByURL(ctx, sourceURL)
// 		if err != nil {
// 			ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 				CallbackQueryID: query.ID,
// 				Text:            "已删除该图片, 但获取更新信息失败: " + err.Error(),
// 				ShowAlert:       true,
// 				CacheTime:       60,
// 			})
// 			return nil
// 		}
// 		cachedArtwork = cachedArtworkEnt.Artwork.Data()
// 		go ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 			CallbackQueryID: query.ID,
// 			Text:            "删除成功, 稍后发布作品时将不包含该图片",
// 			CacheTime:       1,
// 		})

// 		previewKeyboard := []telego.InlineKeyboardButton{}

// 		if currentPictureIndex+1 >= len(cachedArtwork.GetViewablePictures()) {
// 			// 如果删除的是最后一张图片, 则显示前一张
// 			if currentPictureIndex > 0 {
// 				currentPictureIndex -= 1
// 				currentPictureIndexStr = strconv.Itoa(currentPictureIndex)
// 			}
// 		}

// 		if len(cachedArtwork.GetViewablePictures()) > 1 {

// 			deleteButton := telegoutil.InlineKeyboardButton(fmt.Sprintf("删除这张(%d)", currentPictureIndex+1)).WithCallbackData("awpv " + dataID + " delete " + currentPictureIndexStr + " " + currentPictureIndexStr)
// 			if currentPictureIndex == 0 {
// 				previewKeyboard = append(previewKeyboard,
// 					deleteButton,
// 					telegoutil.InlineKeyboardButton("下一张").WithCallbackData("awpv "+dataID+fmt.Sprintf(" preview %d %d", currentPictureIndex+1, currentPictureIndex)),
// 				)
// 			} else if currentPictureIndex == len(cachedArtwork.Pictures)-1 {
// 				previewKeyboard = append(previewKeyboard,
// 					telegoutil.InlineKeyboardButton("上一张").WithCallbackData("awpv "+dataID+fmt.Sprintf(" preview %d %d", currentPictureIndex-1, currentPictureIndex)),
// 					deleteButton,
// 				)
// 			} else {
// 				previewKeyboard = append(previewKeyboard,
// 					telegoutil.InlineKeyboardButton("上一张").WithCallbackData("awpv "+dataID+fmt.Sprintf(" preview %d %d", currentPictureIndex-1, currentPictureIndex)),
// 					deleteButton,
// 					telegoutil.InlineKeyboardButton("下一张").WithCallbackData("awpv "+dataID+fmt.Sprintf(" preview %d %d", currentPictureIndex+1, currentPictureIndex)),
// 				)
// 			}
// 		}
// 		inputFile, err := utils.GetPicturePhotoInputFile(ctx, serv, cachedArtwork.Pictures[currentPictureIndex])
// 		if err != nil {
// 			log.Errorf("获取预览图片失败: %s", err)
// 			ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 				CallbackQueryID: query.ID,
// 				Text:            "获取预览图片失败: " + err.Error(),
// 				ShowAlert:       true,
// 				CacheTime:       60,
// 			})
// 			return nil
// 		}
// 		postArtworkKeyboard = append(postArtworkKeyboard, previewKeyboard)
// 		_, err = ctx.Bot().EditMessageMedia(ctx, &telego.EditMessageMediaParams{
// 			ChatID:      callbackMessage.Chat.ChatID(),
// 			MessageID:   callbackMessage.MessageID,
// 			ReplyMarkup: telegoutil.InlineKeyboard(postArtworkKeyboard...),
// 			Media: telegoutil.MediaPhoto(inputFile).
// 				WithCaption(utils.ArtworkHTMLCaption(meta, cachedArtwork) + fmt.Sprintf("\n<i>当前作品有 %d 张图片</i>", len(cachedArtwork.GetPictures()))).
// 				WithParseMode(telego.ModeHTML),
// 		})
// 		if err != nil {
// 			log.Errorf("编辑预览消息失败: %s", err)
// 		}
// 		return nil
// 	}

// 	pictureIndex, err := strconv.Atoi(queryDataSlice[3])
// 	if err != nil {
// 		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 			CallbackQueryID: query.ID,
// 			Text:            "解析回调数据错误: " + err.Error(),
// 			ShowAlert:       true,
// 			CacheTime:       60,
// 		})
// 		return nil
// 	}

// 	inputFile, err := utils.GetPicturePhotoInputFile(ctx, serv, cachedArtwork.Pictures[pictureIndex])
// 	if err != nil {
// 		log.Errorf("获取预览图片失败: %s", err)
// 		ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
// 			CallbackQueryID: query.ID,
// 			Text:            "获取预览图片失败: " + err.Error(),
// 			ShowAlert:       true,
// 			CacheTime:       3,
// 		})
// 		return nil
// 	}
// 	previewKeyboard := []telego.InlineKeyboardButton{}
// 	if len(cachedArtwork.Pictures) > 1 {
// 		deleteButton := telegoutil.InlineKeyboardButton(fmt.Sprintf("删除这张(%d)", pictureIndex+1)).WithCallbackData("awpv " + dataID + " delete " + strconv.Itoa(pictureIndex) + " " + strconv.Itoa(pictureIndex))
// 		if pictureIndex == 0 {
// 			previewKeyboard = append(previewKeyboard,
// 				deleteButton,
// 				telegoutil.InlineKeyboardButton("下一张").WithCallbackData("awpv "+dataID+fmt.Sprintf(" preview %d %d", pictureIndex+1, pictureIndex)),
// 			)
// 		} else if pictureIndex == len(cachedArtwork.Pictures)-1 {
// 			previewKeyboard = append(previewKeyboard,
// 				telegoutil.InlineKeyboardButton("上一张").WithCallbackData("awpv "+dataID+fmt.Sprintf(" preview %d %d", pictureIndex-1, pictureIndex)),
// 				deleteButton,
// 			)
// 		} else {
// 			previewKeyboard = append(previewKeyboard,
// 				telegoutil.InlineKeyboardButton("上一张").WithCallbackData("awpv "+dataID+fmt.Sprintf(" preview %d %d", pictureIndex-1, pictureIndex)),
// 				deleteButton,
// 				telegoutil.InlineKeyboardButton("下一张").WithCallbackData("awpv "+dataID+fmt.Sprintf(" preview %d %d", pictureIndex+1, pictureIndex)),
// 			)
// 		}
// 	}
// 	postArtworkKeyboard = append(postArtworkKeyboard, previewKeyboard)
// 	msg, err := ctx.Bot().EditMessageMedia(ctx, &telego.EditMessageMediaParams{
// 		ChatID:    callbackMessage.Chat.ChatID(),
// 		MessageID: callbackMessage.MessageID,
// 		Media: telegoutil.MediaPhoto(inputFile).
// 			WithCaption(utils.ArtworkHTMLCaption(meta, cachedArtwork) + fmt.Sprintf("\n<i>当前作品有 %d 张图片</i>", len(cachedArtwork.Pictures))).
// 			WithParseMode(telego.ModeHTML),
// 		ReplyMarkup: telegoutil.InlineKeyboard(
// 			postArtworkKeyboard...,
// 		),
// 	})
// 	if err != nil {
// 		log.Errorf("编辑预览消息失败: %s", err)
// 		return nil
// 	}
// 	cachedArtwork.Pictures[pictureIndex].TelegramInfo.PhotoFileID = msg.Photo[len(msg.Photo)-1].FileID
// 	if err := serv.UpdateCachedArtwork(ctx, cachedArtwork); err != nil {
// 		log.Errorf("更新缓存作品失败: %s", err)
// 	}
// 	return nil
// }
