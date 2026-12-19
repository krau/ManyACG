package utils

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/telegram/metautil"
	"github.com/krau/ManyACG/internal/model/entity"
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
	norm := NormalizeExcluded(excluded, total)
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

// NormalizeExcluded filters out-of-range indexes and returns a sorted deduplicated slice.
func NormalizeExcluded(excluded []int, total int) []int {
	if len(excluded) == 0 || total <= 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(excluded))
	out := make([]int, 0, len(excluded))
	for _, idx := range excluded {
		if idx < 0 || idx >= total {
			continue
		}
		if _, ok := seen[idx]; ok {
			continue
		}
		seen[idx] = struct{}{}
		out = append(out, idx)
	}
	slices.Sort(out)
	return out
}

func excludedSet(excluded []int, total int) map[int]struct{} {
	norm := NormalizeExcluded(excluded, total)
	m := make(map[int]struct{}, len(norm))
	for _, idx := range norm {
		m[idx] = struct{}{}
	}
	return m
}

func SelectedPictureCount(total int, excluded []int) int {
	if total <= 0 {
		return 0
	}
	return total - len(NormalizeExcluded(excluded, total))
}

// ToggleExcludedPicture flips whether 0-based index idx is excluded.
func ToggleExcludedPicture(excluded []int, total, idx int) []int {
	if idx < 0 || idx >= total {
		return NormalizeExcluded(excluded, total)
	}
	set := excludedSet(excluded, total)
	if _, ok := set[idx]; ok {
		delete(set, idx)
	} else {
		set[idx] = struct{}{}
	}
	out := make([]int, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// DropLastSelectedPicture excludes the last currently-selected picture (highest index not yet excluded).
// Returns the updated excluded slice and the 1-based dropped picture number (0 if none left).
func DropLastSelectedPicture(excluded []int, total int) ([]int, int) {
	set := excludedSet(excluded, total)
	for i := total - 1; i >= 0; i-- {
		if _, isExcl := set[i]; !isExcl {
			set[i] = struct{}{}
			out := make([]int, 0, len(set))
			for k := range set {
				out = append(out, k)
			}
			slices.Sort(out)
			return out, i + 1
		}
	}
	return NormalizeExcluded(excluded, total), 0
}

// InvertExcludedPictures swaps selected and excluded pictures.
func InvertExcludedPictures(excluded []int, total int) []int {
	set := excludedSet(excluded, total)
	out := make([]int, 0, total-len(set))
	for i := range total {
		if _, isExcl := set[i]; !isExcl {
			out = append(out, i)
		}
	}
	return out
}

// ExcludeAllExceptFirst keeps only picture 1 (index 0).
func ExcludeAllExceptFirst(total int) []int {
	if total <= 1 {
		return nil
	}
	out := make([]int, 0, total-1)
	for i := 1; i < total; i++ {
		out = append(out, i)
	}
	return out
}

// ExcludeAllPictures excludes every picture so the user can pick a few from scratch.
func ExcludeAllPictures(total int) []int {
	if total <= 0 {
		return nil
	}
	out := make([]int, total)
	for i := range total {
		out[i] = i
	}
	return out
}

// IsSuspiciousPromoPicture heuristically flags ultra-tall promotional posters (e.g. comic market/fanbox banners).
func IsSuspiciousPromoPicture(pic *entity.CachedPicture) bool {
	if pic == nil || pic.Width == 0 || pic.Height == 0 {
		return false
	}
	return float64(pic.Height)/float64(pic.Width) > 2.5
}

// FilterCachedArtworkPictures returns a shallow copy of artwork containing only non-excluded pictures
// with contiguous OrderIndex values, leaving the original cached artwork untouched.
func FilterCachedArtworkPictures(artwork *entity.CachedArtworkData, excluded []int) (*entity.CachedArtworkData, error) {
	if artwork == nil {
		return nil, fmt.Errorf("artwork is nil")
	}
	total := len(artwork.Pictures)
	if total == 0 {
		return artwork, nil
	}
	set := excludedSet(excluded, total)
	if len(set) == 0 {
		return artwork, nil
	}
	if len(set) >= total {
		return nil, fmt.Errorf("请至少保留 1 张图片")
	}
	cp := *artwork
	filtered := make([]*entity.CachedPicture, 0, total-len(set))
	for i, pic := range artwork.Pictures {
		if _, skip := set[i]; skip {
			continue
		}
		if pic == nil {
			continue
		}
		pcp := *pic
		pcp.OrderIndex = uint(len(filtered))
		filtered = append(filtered, &pcp)
	}
	if len(filtered) == 0 {
		return nil, fmt.Errorf("请至少保留 1 张图片")
	}
	cp.Pictures = filtered
	return &cp, nil
}

// FormatExcludedSummary builds a concise Toast-safe summary (<= 200 runes) of current selection state.
func FormatExcludedSummary(total int, excluded []int) string {
	norm := NormalizeExcluded(excluded, total)
	selected := total - len(norm)
	if len(norm) == 0 {
		return fmt.Sprintf("已全选 (%d/%d)", selected, total)
	}
	if selected == 0 {
		return fmt.Sprintf("已清空 (0/%d)，请勾选要发布的图片", total)
	}
	ranges := formatOneBasedRanges(norm)
	summary := fmt.Sprintf("已选 %d/%d（已排除: %s）", selected, total, ranges)
	if len([]rune(summary)) > 180 {
		return fmt.Sprintf("已选 %d/%d（已排除 %d 张）", selected, total, len(norm))
	}
	return summary
}

func formatOneBasedRanges(sortedZeroBased []int) string {
	if len(sortedZeroBased) == 0 {
		return ""
	}
	var parts []string
	start := sortedZeroBased[0] + 1
	end := start
	flush := func() {
		if start == end {
			parts = append(parts, strconv.Itoa(start))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", start, end))
		}
	}
	for _, idx := range sortedZeroBased[1:] {
		n := idx + 1
		if n == end+1 {
			end = n
		} else {
			flush()
			start, end = n, n
		}
	}
	flush()
	return strings.Join(parts, ", ")
}

// ParsePostSelectionArgs parses /post selection tokens (after removing the optional URL token).
// Supported syntax (1-based):
//   - Exclude mode: -3, -3-5, -3..5, -last, -last2, -0
//   - Include mode: 1, 1-3, 1..3
//   - R18 toggle:   r18, -r18, --r18
func ParsePostSelectionArgs(args []string, total int) (excluded []int, reverseR18 bool, err error) {
	var includeMode, excludeMode bool
	included := map[int]struct{}{}
	excludedMap := map[int]struct{}{}

	parseRange := func(spec string) (int, int, error) {
		var aStr, bStr string
		if strings.Contains(spec, "..") {
			parts := strings.Split(spec, "..")
			if len(parts) != 2 {
				return 0, 0, fmt.Errorf("无效的序号范围: %q", spec)
			}
			aStr, bStr = parts[0], parts[1]
		} else if idx := strings.IndexByte(spec, '-'); idx >= 0 {
			aStr, bStr = spec[:idx], spec[idx+1:]
		} else {
			n, convErr := strconv.Atoi(spec)
			if convErr != nil {
				return 0, 0, fmt.Errorf("无效的图片序号: %q", spec)
			}
			if n < 1 || n > total {
				return 0, 0, fmt.Errorf("图片序号 %d 越界（共 %d 张）", n, total)
			}
			return n, n, nil
		}
		a, err1 := strconv.Atoi(aStr)
		b, err2 := strconv.Atoi(bStr)
		if err1 != nil || err2 != nil {
			return 0, 0, fmt.Errorf("无效的序号范围: %q", spec)
		}
		if a > b {
			a, b = b, a
		}
		if a < 1 || b > total {
			return 0, 0, fmt.Errorf("图片序号范围 %d-%d 越界（共 %d 张）", a, b, total)
		}
		return a, b, nil
	}

	for _, raw := range args {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		lower := strings.ToLower(tok)
		if lower == "r18" || lower == "-r18" || lower == "--r18" {
			reverseR18 = true
			continue
		}
		if total <= 0 {
			return nil, false, fmt.Errorf("该作品没有可选择的图片")
		}
		if strings.HasPrefix(lower, "-") {
			excludeMode = true
			body := lower[1:]
			if body == "last" || body == "0" {
				excludedMap[total-1] = struct{}{}
				continue
			}
			if strings.HasPrefix(body, "last") {
				n, convErr := strconv.Atoi(strings.TrimPrefix(body, "last"))
				if convErr != nil || n <= 0 {
					return nil, false, fmt.Errorf("无效的尾图排除参数: %q", raw)
				}
				if n >= total {
					return nil, false, fmt.Errorf("不能排除最后 %d 张（共 %d 张，至少保留 1 张）", n, total)
				}
				for i := total - n; i < total; i++ {
					excludedMap[i] = struct{}{}
				}
				continue
			}
			a, b, rErr := parseRange(body)
			if rErr != nil {
				return nil, false, rErr
			}
			for i := a - 1; i < b; i++ {
				excludedMap[i] = struct{}{}
			}
			continue
		}
		includeMode = true
		a, b, rErr := parseRange(lower)
		if rErr != nil {
			return nil, false, rErr
		}
		for i := a - 1; i < b; i++ {
			included[i] = struct{}{}
		}
	}

	if includeMode && excludeMode {
		return nil, false, fmt.Errorf("不能同时混用保留序号（如 1-3）和排除序号（如 -4）")
	}
	if excludeMode {
		if len(excludedMap) >= total {
			return nil, false, fmt.Errorf("不能排除全部 %d 张图片，至少需要保留 1 张", total)
		}
		out := make([]int, 0, len(excludedMap))
		for k := range excludedMap {
			out = append(out, k)
		}
		slices.Sort(out)
		return out, reverseR18, nil
	}
	if includeMode {
		if len(included) == 0 {
			return nil, false, fmt.Errorf("至少需要选择 1 张图片")
		}
		out := make([]int, 0, total-len(included))
		for i := range total {
			if _, keep := included[i]; !keep {
				out = append(out, i)
			}
		}
		return out, reverseR18, nil
	}
	return nil, reverseR18, nil
}

// ArtworkPostKeyboardWithSelection renders the main preview keyboard, optionally adding a
// "选图" button for multi-picture artworks and displaying the active selection count.
func ArtworkPostKeyboardWithSelection(meta *metautil.MetaData, cbId string, totalPics int, excluded []int) [][]telego.InlineKeyboardButton {
	norm := NormalizeExcluded(excluded, totalPics)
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

	set := excludedSet(excluded, total)
	selected := total - len(set)

	start := page * PictureSelectionPageSize
	end := min(start+PictureSelectionPageSize, total)

	rows := make([][]telego.InlineKeyboardButton, 0, 7)
	var curRow []telego.InlineKeyboardButton
	for i := start; i < end; i++ {
		var label string
		if _, isExcl := set[i]; isExcl {
			label = fmt.Sprintf("❌ %d", i+1)
		} else if IsSuspiciousPromoPicture(pictures[i]) {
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
