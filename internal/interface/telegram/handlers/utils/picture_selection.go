package utils

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/telegram/metautil"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoutil"
)

const (
	PictureSelectionPageSize  = 20
	pictureSelectionKeyPrefix = "post_sel:"
	pictureSelectionTTL       = time.Hour * 24 * 7
)

func pictureSelectionKey(cbID string) string {
	return pictureSelectionKeyPrefix + cbID
}

// LoadExcludedPictures reads the 0-based excluded picture indexes for a preview callback ID.
func LoadExcludedPictures(ctx context.Context, store kvstor.KVStore, cbID string) ([]int, error) {
	if store == nil || cbID == "" {
		return nil, nil
	}
	excluded, err := kvstor.Get[[]int](ctx, store, pictureSelectionKey(cbID))
	if err != nil {
		if errors.Is(err, errs.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return excluded, nil
}

// SaveExcludedPictures persists normalized 0-based excluded picture indexes.
func SaveExcludedPictures(ctx context.Context, store kvstor.KVStore, cbID string, excluded []int, total int) error {
	if store == nil || cbID == "" {
		return nil
	}
	norm := service.NormalizeExcluded(excluded, total)
	if len(norm) == 0 {
		_ = store.Delete(ctx, pictureSelectionKey(cbID))
		return nil
	}
	return store.Set(ctx, pictureSelectionKey(cbID), norm, pictureSelectionTTL)
}

func DeleteExcludedPictures(ctx context.Context, store kvstor.KVStore, cbID string) {
	if store == nil || cbID == "" {
		return
	}
	_ = store.Delete(ctx, pictureSelectionKey(cbID))
}

func NormalizeExcluded(excluded []int, total int) []int {
	return service.NormalizeExcluded(excluded, total)
}

func SelectedPictureCount(total int, excluded []int) int {
	return service.SelectedPictureCount(total, excluded)
}

func ToggleExcludedPicture(excluded []int, total, idx int) []int {
	return service.ToggleExcludedPicture(excluded, total, idx)
}

func DropLastSelectedPicture(excluded []int, total int) ([]int, int) {
	return service.DropLastSelectedPicture(excluded, total)
}

func InvertExcludedPictures(excluded []int, total int) []int {
	return service.InvertExcludedPictures(excluded, total)
}

func ExcludeAllExceptFirst(total int) []int {
	return service.ExcludeAllExceptFirst(total)
}

func ExcludeAllPictures(total int) []int {
	return service.ExcludeAllPictures(total)
}

func IsSuspiciousPromoPicture(pic *entity.CachedPicture) bool {
	return service.IsSuspiciousPromoPicture(pic)
}

func stripSelectionErrorPrefix(err error) error {
	if err == nil {
		return nil
	}
	prefix := errs.ErrInvalidPictureSelection.Error() + ": "
	if trimmed, ok := strings.CutPrefix(err.Error(), prefix); ok && trimmed != "" {
		return errors.New(trimmed)
	}
	return err
}

func FilterCachedArtworkPictures(artwork *entity.CachedArtworkData, excluded []int) (*entity.CachedArtworkData, error) {
	res, err := service.FilterCachedArtworkPictures(artwork, excluded)
	return res, stripSelectionErrorPrefix(err)
}

func FormatExcludedSummary(total int, excluded []int) string {
	return service.FormatExcludedSummary(total, excluded)
}

func ParsePostSelectionArgs(args []string, total int) ([]int, bool, error) {
	excl, rev, err := service.ParsePostSelectionArgs(args, total)
	return excl, rev, stripSelectionErrorPrefix(err)
}

// ArtworkPostKeyboardWithSelection renders the main preview keyboard, optionally adding a
// "选图" button for multi-picture artworks and displaying the active selection count.
func ArtworkPostKeyboardWithSelection(meta *metautil.MetaData, cbId string, totalPics int, excluded []int) [][]telego.InlineKeyboardButton {
	norm := service.NormalizeExcluded(excluded, totalPics)
	selected := totalPics - len(norm)

	postLabel := "发布"
	r18Label := "发布(反转R18)"
	if totalPics > 1 && len(norm) > 0 {
		postLabel = fmt.Sprintf("发布 (%d/%d)", selected, totalPics)
		r18Label = fmt.Sprintf("反转R18 (%d/%d)", selected, totalPics)
	}

	row2 := []telego.InlineKeyboardButton{
		telegoutil.InlineKeyboardButton("查重").WithCallbackData(fmt.Sprintf("search_picture %s", cbId)),
		telegoutil.InlineKeyboardButton("预览").WithURL(meta.BotDeepLink("info", cbId)),
	}
	if totalPics > 1 {
		selLabel := fmt.Sprintf("选图 (%dP)", totalPics)
		if len(norm) > 0 {
			selLabel = fmt.Sprintf("选图 (%d/%d)", selected, totalPics)
		}
		row2 = append(row2, telegoutil.InlineKeyboardButton(selLabel).WithCallbackData(fmt.Sprintf("pic_sel open %s 0", cbId)))
	}

	base := [][]telego.InlineKeyboardButton{
		{
			telegoutil.InlineKeyboardButton(postLabel).WithCallbackData(fmt.Sprintf("post_artwork %s", cbId)),
			telegoutil.InlineKeyboardButton(r18Label).WithCallbackData(fmt.Sprintf("post_artwork_r18 %s", cbId)),
		},
		row2,
	}
	if extra := runtimecfg.Get().Telegram.ExtraTarget; len(extra) > 0 {
		row := []telego.InlineKeyboardButton{}
		for _, target := range extra {
			btn := telegoutil.InlineKeyboardButton(fmt.Sprintf("发到 %s", target.Title))
			btn = btn.WithCallbackData(fmt.Sprintf("sendto %s %d", cbId, target.ChatID))
			row = append(row, btn)
			if len(row) >= 2 {
				base = append(base, row)
				row = []telego.InlineKeyboardButton{}
			}
		}
		if len(row) > 0 {
			base = append(base, row)
		}
	}
	return base
}

// PictureSelectionKeyboard builds a paginated 4x5 picture-toggle keyboard for pre-post selection.
func PictureSelectionKeyboard(cbID string, pictures []*entity.CachedPicture, excluded []int, page int) [][]telego.InlineKeyboardButton {
	total := len(pictures)
	if total == 0 {
		return nil
	}
	totalPages := (total + PictureSelectionPageSize - 1) / PictureSelectionPageSize
	if page < 0 {
		page = 0
	}
	if page >= totalPages {
		page = totalPages - 1
	}

	norm := service.NormalizeExcluded(excluded, total)
	set := make(map[int]struct{}, len(norm))
	for _, idx := range norm {
		set[idx] = struct{}{}
	}
	selected := total - len(set)

	start := page * PictureSelectionPageSize
	end := min(start+PictureSelectionPageSize, total)

	rows := make([][]telego.InlineKeyboardButton, 0, 7)
	var curRow []telego.InlineKeyboardButton
	for i := start; i < end; i++ {
		var label string
		if _, isExcl := set[i]; isExcl {
			label = fmt.Sprintf("❌ %d", i+1)
		} else if service.IsSuspiciousPromoPicture(pictures[i]) {
			label = fmt.Sprintf("⚠️ %d", i+1)
		} else {
			label = fmt.Sprintf("✅ %d", i+1)
		}
		curRow = append(curRow, telegoutil.InlineKeyboardButton(label).WithCallbackData(fmt.Sprintf("pic_sel t %s %d %d", cbID, page, i)))
		if len(curRow) == 5 {
			rows = append(rows, curRow)
			curRow = nil
		}
	}
	if len(curRow) > 0 {
		rows = append(rows, curRow)
	}

	if totalPages > 1 {
		prevPage := (page - 1 + totalPages) % totalPages
		nextPage := (page + 1) % totalPages
		rows = append(rows, []telego.InlineKeyboardButton{
			telegoutil.InlineKeyboardButton("⬅️ 上页").WithCallbackData(fmt.Sprintf("pic_sel p %s %d", cbID, prevPage)),
			telegoutil.InlineKeyboardButton(fmt.Sprintf("%d/%d (%d-%d)", page+1, totalPages, start+1, end)).WithCallbackData(fmt.Sprintf("pic_sel s %s %d", cbID, page)),
			telegoutil.InlineKeyboardButton("下页 ➡️").WithCallbackData(fmt.Sprintf("pic_sel p %s %d", cbID, nextPage)),
		})
	}

	rows = append(rows, []telego.InlineKeyboardButton{
		telegoutil.InlineKeyboardButton("全选").WithCallbackData(fmt.Sprintf("pic_sel all %s %d", cbID, page)),
		telegoutil.InlineKeyboardButton("去尾P").WithCallbackData(fmt.Sprintf("pic_sel drop_last %s %d", cbID, page)),
		telegoutil.InlineKeyboardButton("仅1P").WithCallbackData(fmt.Sprintf("pic_sel first %s %d", cbID, page)),
		telegoutil.InlineKeyboardButton("反选").WithCallbackData(fmt.Sprintf("pic_sel inv %s %d", cbID, page)),
		telegoutil.InlineKeyboardButton("清空").WithCallbackData(fmt.Sprintf("pic_sel none %s %d", cbID, page)),
	})

	rows = append(rows, []telego.InlineKeyboardButton{
		telegoutil.InlineKeyboardButton(fmt.Sprintf("发布 (%d/%d)", selected, total)).WithCallbackData(fmt.Sprintf("post_artwork %s", cbID)),
		telegoutil.InlineKeyboardButton(fmt.Sprintf("反转R18 (%d/%d)", selected, total)).WithCallbackData(fmt.Sprintf("post_artwork_r18 %s", cbID)),
		telegoutil.InlineKeyboardButton("↩️ 返回").WithCallbackData(fmt.Sprintf("pic_sel back %s 0", cbID)),
	})

	return rows
}
