package handlers

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/telegram/handlers/utils"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegohandler"
	"github.com/mymmrac/telego/telegoutil"
)

// SelectPicturesCallbackQuery handles interactive pre-post picture selection callbacks:
//   - pic_sel open <cbId> <page>
//   - pic_sel back <cbId> 0
//   - pic_sel p <cbId> <page>           (paginate)
//   - pic_sel s <cbId> <page>           (show selection summary toast)
//   - pic_sel t <cbId> <page> <idx>     (toggle 0-based picture idx)
//   - pic_sel all <cbId> <page>         (select all)
//   - pic_sel none <cbId> <page>        (clear all)
//   - pic_sel first <cbId> <page>       (keep only picture 1)
//   - pic_sel inv <cbId> <page>         (invert selection)
//   - pic_sel drop_last <cbId> <page>   (exclude last currently-selected picture)
func SelectPicturesCallbackQuery(ctx *telegohandler.Context, query telego.CallbackQuery) error {
	serv, err := requireService(ctx)
	if err != nil {
		return err
	}
	store, err := requireKVStore(ctx)
	if err != nil {
		return err
	}
	meta, err := requireMeta(ctx)
	if err != nil {
		return err
	}
	answer := func(text string, showAlert bool) {
		_ = ctx.Bot().AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
			CallbackQueryID: query.ID,
			Text:            text,
			ShowAlert:       showAlert,
		})
	}

	if !utils.CheckPermissionForQuery(ctx, serv, query, shared.PermissionPostArtwork) {
		answer("你没有发布作品的权限", true)
		return nil
	}

	parts := strings.Fields(query.Data)
	if len(parts) < 4 {
		answer("无效的选图回调参数", true)
		return nil
	}
	action := parts[1]
	cbID := parts[2]
	page, err := strconv.Atoi(parts[3])
	if err != nil {
		page = 0
	}

	sourceURL, err := kvstor.Get[string](ctx, store, cbID)
	if err != nil || sourceURL == "" {
		answer("回调数据已过期，请重新发送作品链接", true)
		return nil
	}
	cachedArtwork, err := serv.GetOrFetchCachedArtwork(ctx, sourceURL)
	if err != nil {
		answer("获取作品信息失败: "+err.Error(), true)
		return nil
	}
	if cachedArtwork.Status == shared.ArtworkStatusPosting {
		answer("该作品正在发布中", true)
		return nil
	}

	artwork := cachedArtwork.Artwork.Data()
	total := len(artwork.Pictures)
	if total <= 1 {
		answer("该作品只有 1 张图片，无需选图", false)
		return nil
	}

	excluded, err := utils.LoadExcludedPictures(ctx, store, cbID)
	if err != nil {
		excluded = nil
	}
	excluded = utils.NormalizeExcluded(excluded, total)

	if action == "back" {
		markup := telegoutil.InlineKeyboard(utils.ArtworkPostKeyboardWithSelection(meta, cbID, total, excluded)...)
		_, _ = ctx.Bot().EditMessageReplyMarkup(ctx, telegoutil.EditMessageReplyMarkup(
			query.Message.GetChat().ChatID(),
			query.Message.GetMessageID(),
			markup,
		))
		answer(utils.FormatExcludedSummary(total, excluded), false)
		return nil
	}

	toast := ""
	needSave := false
	needEdit := true

	switch action {
	case "open":
		toast = utils.FormatExcludedSummary(total, excluded)
	case "p":
		totalPages := (total + utils.PictureSelectionPageSize - 1) / utils.PictureSelectionPageSize
		if page < 0 {
			page = 0
		}
		if page >= totalPages {
			page = totalPages - 1
		}
		toast = fmt.Sprintf("第 %d/%d 页 · %s", page+1, totalPages, utils.FormatExcludedSummary(total, excluded))
	case "s":
		needEdit = false
		toast = utils.FormatExcludedSummary(total, excluded)
	case "t":
		if len(parts) < 5 {
			answer("缺少图片序号", true)
			return nil
		}
		idx, parseErr := strconv.Atoi(parts[4])
		if parseErr != nil || idx < 0 || idx >= total {
			answer("无效的图片序号", true)
			return nil
		}
		excluded = utils.ToggleExcludedPicture(excluded, total, idx)
		needSave = true
		toast = utils.FormatExcludedSummary(total, excluded)
	case "all":
		excluded = nil
		needSave = true
		toast = fmt.Sprintf("已全选 (%d/%d)", total, total)
	case "none":
		excluded = utils.ExcludeAllPictures(total)
		needSave = true
		toast = utils.FormatExcludedSummary(total, excluded)
	case "first":
		excluded = utils.ExcludeAllExceptFirst(total)
		needSave = true
		toast = utils.FormatExcludedSummary(total, excluded)
	case "inv":
		excluded = utils.InvertExcludedPictures(excluded, total)
		needSave = true
		toast = utils.FormatExcludedSummary(total, excluded)
	case "drop_last":
		var dropped int
		excluded, dropped = utils.DropLastSelectedPicture(excluded, total)
		if dropped == 0 {
			needEdit = false
			toast = "已经没有可排除的图片了"
		} else {
			needSave = true
			toast = fmt.Sprintf("已排除第 %d 张 · %s", dropped, utils.FormatExcludedSummary(total, excluded))
		}
	default:
		answer("不支持的操作", true)
		return nil
	}

	if needSave {
		if err := utils.SaveExcludedPictures(ctx, store, cbID, excluded, total); err != nil {
			answer("保存选图状态失败: "+err.Error(), true)
			return nil
		}
	}
	if needEdit {
		markup := telegoutil.InlineKeyboard(utils.PictureSelectionKeyboard(cbID, artwork.Pictures, excluded, page)...)
		_, _ = ctx.Bot().EditMessageReplyMarkup(ctx, telegoutil.EditMessageReplyMarkup(
			query.Message.GetChat().ChatID(),
			query.Message.GetMessageID(),
			markup,
		))
	}
	answer(toast, false)
	return nil
}
