package service

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/shared/errs"
)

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
		return nil, fmt.Errorf("%w: artwork is nil", errs.ErrInvalidPictureSelection)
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
		return nil, fmt.Errorf("%w: 请至少保留 1 张图片", errs.ErrInvalidPictureSelection)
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
		return nil, fmt.Errorf("%w: 请至少保留 1 张图片", errs.ErrInvalidPictureSelection)
	}
	cp.Pictures = filtered
	return &cp, nil
}

// FormatExcludedSummary builds a concise summary (<= 200 runes) of current selection state.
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
				return 0, 0, fmt.Errorf("%w: 无效的序号范围: %q", errs.ErrInvalidPictureSelection, spec)
			}
			aStr, bStr = parts[0], parts[1]
		} else if before, after, ok := strings.Cut(spec, "-"); ok {
			aStr, bStr = before, after
		} else {
			n, convErr := strconv.Atoi(spec)
			if convErr != nil {
				return 0, 0, fmt.Errorf("%w: 无效的图片序号: %q", errs.ErrInvalidPictureSelection, spec)
			}
			if n < 1 || n > total {
				return 0, 0, fmt.Errorf("%w: 图片序号 %d 越界（共 %d 张）", errs.ErrInvalidPictureSelection, n, total)
			}
			return n, n, nil
		}
		a, err1 := strconv.Atoi(aStr)
		b, err2 := strconv.Atoi(bStr)
		if err1 != nil || err2 != nil {
			return 0, 0, fmt.Errorf("%w: 无效的序号范围: %q", errs.ErrInvalidPictureSelection, spec)
		}
		if a > b {
			a, b = b, a
		}
		if a < 1 || b > total {
			return 0, 0, fmt.Errorf("%w: 图片序号范围 %d-%d 越界（共 %d 张）", errs.ErrInvalidPictureSelection, a, b, total)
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
			return nil, false, fmt.Errorf("%w: 该作品没有可选择的图片", errs.ErrInvalidPictureSelection)
		}
		if strings.HasPrefix(lower, "-") {
			excludeMode = true
			body := lower[1:]
			if body == "last" || body == "0" {
				excludedMap[total-1] = struct{}{}
				continue
			}
			if after, ok := strings.CutPrefix(body, "last"); ok {
				n, convErr := strconv.Atoi(after)
				if convErr != nil || n <= 0 {
					return nil, false, fmt.Errorf("%w: 无效的尾图排除参数: %q", errs.ErrInvalidPictureSelection, raw)
				}
				if n >= total {
					return nil, false, fmt.Errorf("%w: 不能排除最后 %d 张（共 %d 张，至少保留 1 张）", errs.ErrInvalidPictureSelection, n, total)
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
		return nil, false, fmt.Errorf("%w: 不能同时混用保留序号（如 1-3）和排除序号（如 -4）", errs.ErrInvalidPictureSelection)
	}
	if excludeMode {
		if len(excludedMap) >= total {
			return nil, false, fmt.Errorf("%w: 不能排除全部 %d 张图片，至少需要保留 1 张", errs.ErrInvalidPictureSelection, total)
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
			return nil, false, fmt.Errorf("%w: 至少需要选择 1 张图片", errs.ErrInvalidPictureSelection)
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

// ResolvePictureSelection resolves 0-based include/exclude slices, optional selection expression,
// and autoExcludePromo into a normalized 0-based excluded slice.
func ResolvePictureSelection(
	pics []*entity.CachedPicture,
	includeIndexes []int,
	excludeIndexes []int,
	selectionExpr string,
	autoExcludePromo bool,
) (excluded []int, reverseR18 bool, err error) {
	total := len(pics)
	hasInclude := len(includeIndexes) > 0
	hasExclude := len(excludeIndexes) > 0
	hasExpr := strings.TrimSpace(selectionExpr) != ""

	if hasInclude && hasExclude {
		return nil, false, fmt.Errorf("%w: include_pictures and exclude_pictures are mutually exclusive", errs.ErrInvalidPictureSelection)
	}
	if hasExpr && (hasInclude || hasExclude) {
		return nil, false, fmt.Errorf("%w: selection_expr (1-based Telegram /post syntax) cannot be combined with include_pictures or exclude_pictures (0-based)", errs.ErrInvalidPictureSelection)
	}

	if hasExpr {
		excluded, reverseR18, err = ParsePostSelectionArgs(strings.Fields(selectionExpr), total)
		if err != nil {
			return nil, false, err
		}
	} else if hasInclude {
		if total == 0 {
			return nil, false, fmt.Errorf("%w: artwork has no pictures to select", errs.ErrInvalidPictureSelection)
		}
		keepSet := make(map[int]struct{}, len(includeIndexes))
		for _, idx := range includeIndexes {
			if idx < 0 || idx >= total {
				return nil, false, fmt.Errorf("%w: picture index %d out of range [0, %d)", errs.ErrInvalidPictureSelection, idx, total)
			}
			keepSet[idx] = struct{}{}
		}
		if len(keepSet) == 0 {
			return nil, false, fmt.Errorf("%w: at least one picture must be selected", errs.ErrInvalidPictureSelection)
		}
		for i := range total {
			if _, ok := keepSet[i]; !ok {
				excluded = append(excluded, i)
			}
		}
	} else if hasExclude {
		if total == 0 {
			return nil, false, fmt.Errorf("%w: artwork has no pictures to exclude", errs.ErrInvalidPictureSelection)
		}
		exclSet := make(map[int]struct{}, len(excludeIndexes))
		for _, idx := range excludeIndexes {
			if idx < 0 || idx >= total {
				return nil, false, fmt.Errorf("%w: picture index %d out of range [0, %d)", errs.ErrInvalidPictureSelection, idx, total)
			}
			exclSet[idx] = struct{}{}
		}
		if len(exclSet) >= total {
			return nil, false, fmt.Errorf("%w: cannot exclude all %d pictures", errs.ErrInvalidPictureSelection, total)
		}
		for idx := range exclSet {
			excluded = append(excluded, idx)
		}
		slices.Sort(excluded)
	}

	if autoExcludePromo && total > 1 {
		set := excludedSet(excluded, total)
		promoCandidates := make([]int, 0)
		for i, pic := range pics {
			if _, already := set[i]; already {
				continue
			}
			if IsSuspiciousPromoPicture(pic) {
				promoCandidates = append(promoCandidates, i)
			}
		}
		// Only auto-exclude promo pictures if at least one non-promo picture remains.
		if len(promoCandidates) > 0 && len(set)+len(promoCandidates) < total {
			for _, idx := range promoCandidates {
				set[idx] = struct{}{}
			}
			excluded = make([]int, 0, len(set))
			for idx := range set {
				excluded = append(excluded, idx)
			}
			slices.Sort(excluded)
		}
	}

	return excluded, reverseR18, nil
}
