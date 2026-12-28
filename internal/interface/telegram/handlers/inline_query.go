package handlers

import (
	"errors"
	"fmt"
	"math/rand"

	"github.com/krau/ManyACG/internal/interface/telegram/handlers/utils"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/krau/ManyACG/pkg/strutil"
	"github.com/samber/oops"
	"github.com/unvgo/ouid"

	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegohandler"
	"github.com/mymmrac/telego/telegoutil"
)

func InlineQuery(ctx *telegohandler.Context, inlineQuery telego.InlineQuery) error {
	queryText := inlineQuery.Query
	serv, err := requireService(ctx)
	if err != nil {
		return err
	}
	meta, err := requireMeta(ctx)
	if err != nil {
		return err
	}
	if url := serv.FindSourceURLInText(ctx, queryText); url != "" {
		var artwork shared.ArtworkLike
		if published, err := serv.GetArtworkByURL(ctx, url); err == nil && published != nil {
			artwork = published
		} else if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
			ctx.Bot().AnswerInlineQuery(ctx, telegoutil.InlineQuery(inlineQuery.ID, telegoutil.ResultArticle(ouid.New().Hex(), "获取作品失败", telegoutil.TextMessage(url))))
			return nil
		} else {
			cached, err := serv.GetOrFetchCachedArtwork(ctx, url)
			if err != nil {
				ctx.Bot().AnswerInlineQuery(ctx, telegoutil.InlineQuery(inlineQuery.ID, telegoutil.ResultArticle(ouid.New().Hex(), "获取作品失败", telegoutil.TextMessage(url))))
				return nil
			}
			artwork = cached
		}
		pics := artwork.GetPictures()
		results := make([]telego.InlineQueryResult, 0, min(len(pics), 48))
		caption := utils.ArtworkHTMLCaption(artwork)
		for _, picture := range pics {
			if picFileId := picture.GetTelegramInfo().FileID(meta.BotID(), shared.TelegramMediaTypePhoto); picFileId != "" {
				result := telegoutil.ResultCachedPhoto(ouid.New().Hex(), picFileId).WithCaption(caption).WithParseMode(telego.ModeHTML)
				results = append(results, result)
				continue
			}
			w, h := picture.GetSize()
			photoURL := utils.TelegramPhotoProxyURL(picture.GetOriginal(), w, h)
			if photoURL == "" {
				continue
			}
			result := telegoutil.ResultPhoto(ouid.New().Hex(),
				photoURL, picture.GetThumbnail()).WithCaption(caption).WithParseMode(telego.ModeHTML)
			results = append(results, result)
		}
		if err := ctx.Bot().AnswerInlineQuery(ctx, &telego.AnswerInlineQueryParams{
			InlineQueryID: inlineQuery.ID,
			Results:       results,
			CacheTime:     10,
		}); err != nil {
			return oops.Wrapf(err, "failed to answer inline query")
		}
		return nil
	}
	texts := strutil.ParseTo2DArray(queryText, "|", " ")
	artworks, err := queryRandomArtworks(ctx, serv, service.ArtworkQueryParams{
		R18:        int(shared.R18TypeAll),
		Keyword:    keywordParam(texts),
		Random:     true,
		HasPicture: true,
		Limit:      48,
	})
	if err != nil || len(artworks) == 0 {
		log.Errorf("获取图片失败: %s", err)
		ctx.Bot().AnswerInlineQuery(ctx, telegoutil.InlineQuery(inlineQuery.ID, telegoutil.ResultArticle(ouid.New().Hex(), "未找到相关图片", telegoutil.TextMessage(fmt.Sprintf(`
未找到相关图片 (搜索: %s)

<b>在任意聊天框中输入 @%s [关键词参数] 来查找相关图片</b>`, utils.EscapeHTML(queryText), utils.EscapeHTML(meta.BotUsername()))).WithParseMode(telego.ModeHTML))))
		return nil
	}
	results := make([]telego.InlineQueryResult, 0)
	for _, artwork := range artworks {
		if len(artwork.Pictures) == 0 {
			continue
		}
		pictureIndex := rand.Intn(len(artwork.Pictures))
		picture := artwork.Pictures[pictureIndex]
		if picture.TelegramInfo.Data().FileID(meta.BotID(), shared.TelegramMediaTypePhoto) == "" {
			continue
		}
		result := telegoutil.
			ResultCachedPhoto(ouid.New().Hex(),
				picture.TelegramInfo.Data().FileID(meta.BotID(), shared.TelegramMediaTypePhoto)).
			WithCaption(utils.FormatArtworkTitleHTML(artwork.SourceURL, artwork.Title)).
			WithParseMode(telego.ModeHTML).WithReplyMarkup(telegoutil.InlineKeyboard(utils.GetPostedArtworkInlineKeyboardButton(artwork, meta)))
		results = append(results, result)
	}
	if err := ctx.Bot().AnswerInlineQuery(ctx, &telego.AnswerInlineQueryParams{
		InlineQueryID: inlineQuery.ID,
		Results:       results,
		CacheTime:     1,
	}); err != nil {
		return oops.Wrapf(err, "failed to answer inline query")
	}
	return nil
}
