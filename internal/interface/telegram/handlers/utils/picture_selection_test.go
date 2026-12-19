package utils

import (
	"slices"
	"strings"
	"testing"

	"github.com/krau/ManyACG/internal/model/entity"
)

func TestParsePostSelectionArgs(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		total    int
		wantExcl []int
		wantR18  bool
		wantErr  bool
	}{
		{name: "empty", args: nil, total: 5, wantExcl: nil},
		{name: "r18 only", args: []string{"r18"}, total: 5, wantExcl: nil, wantR18: true},
		{name: "exclude single", args: []string{"-3"}, total: 5, wantExcl: []int{2}},
		{name: "exclude last", args: []string{"-last"}, total: 5, wantExcl: []int{4}},
		{name: "exclude last3 with r18", args: []string{"--r18", "-last3"}, total: 10, wantExcl: []int{7, 8, 9}, wantR18: true},
		{name: "exclude range dash", args: []string{"-3-5"}, total: 6, wantExcl: []int{2, 3, 4}},
		{name: "exclude range dots", args: []string{"-2..4", "-6"}, total: 6, wantExcl: []int{1, 2, 3, 5}},
		{name: "include list and range", args: []string{"1-3", "5"}, total: 6, wantExcl: []int{3, 5}},
		{name: "mixed include and exclude error", args: []string{"1-3", "-4"}, total: 6, wantErr: true},
		{name: "exclude all error", args: []string{"-1-3"}, total: 3, wantErr: true},
		{name: "out of range error", args: []string{"-7"}, total: 6, wantErr: true},
		{name: "invalid lastN error", args: []string{"-last5"}, total: 5, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			excl, r18, err := ParsePostSelectionArgs(tc.args, tc.total)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (excl=%v)", excl)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r18 != tc.wantR18 {
				t.Fatalf("reverseR18 = %v, want %v", r18, tc.wantR18)
			}
			if !slices.Equal(excl, tc.wantExcl) {
				t.Fatalf("excluded = %v, want %v", excl, tc.wantExcl)
			}
		})
	}
}

func TestSelectionOperationsAndFilter(t *testing.T) {
	// DropLastSelectedPicture repeatedly drops from the end.
	excl, dropped := DropLastSelectedPicture(nil, 5)
	if dropped != 5 || !slices.Equal(excl, []int{4}) {
		t.Fatalf("drop1: dropped=%d excl=%v", dropped, excl)
	}
	excl, dropped = DropLastSelectedPicture(excl, 5)
	if dropped != 4 || !slices.Equal(excl, []int{3, 4}) {
		t.Fatalf("drop2: dropped=%d excl=%v", dropped, excl)
	}

	// Invert swaps selected and excluded.
	inv := InvertExcludedPictures(excl, 5)
	if !slices.Equal(inv, []int{0, 1, 2}) {
		t.Fatalf("invert: got %v", inv)
	}

	// FilterCachedArtworkPictures keeps contiguous OrderIndex and does not mutate original.
	orig := &entity.CachedArtworkData{
		Title: "sample",
		Pictures: []*entity.CachedPicture{
			{Original: "p1", OrderIndex: 0},
			{Original: "p2", OrderIndex: 1},
			{Original: "p3", OrderIndex: 2},
			{Original: "p4", OrderIndex: 3},
		},
	}
	filtered, err := FilterCachedArtworkPictures(orig, []int{1, 3})
	if err != nil {
		t.Fatalf("FilterCachedArtworkPictures: %v", err)
	}
	if len(filtered.Pictures) != 2 || filtered.Pictures[0].Original != "p1" || filtered.Pictures[1].Original != "p3" {
		t.Fatalf("unexpected filtered pictures: %+v", filtered.Pictures)
	}
	if filtered.Pictures[0].OrderIndex != 0 || filtered.Pictures[1].OrderIndex != 1 {
		t.Fatalf("expected contiguous OrderIndex 0,1; got %d,%d", filtered.Pictures[0].OrderIndex, filtered.Pictures[1].OrderIndex)
	}
	if orig.Pictures[2].OrderIndex != 2 {
		t.Fatalf("original picture OrderIndex was mutated: %d", orig.Pictures[2].OrderIndex)
	}

	if _, err := FilterCachedArtworkPictures(orig, []int{0, 1, 2, 3}); err == nil {
		t.Fatal("expected error when excluding all pictures")
	}
}

func TestPictureSelectionKeyboardPaginationAndCallbackSize(t *testing.T) {
	pics := make([]*entity.CachedPicture, 45)
	for i := range pics {
		pics[i] = &entity.CachedPicture{Width: 1000, Height: 1400}
	}
	// Last picture is an ultra-tall promo poster (800x3101).
	pics[44] = &entity.CachedPicture{Width: 800, Height: 3101}

	cbID := "676fc1e0d64cc78883735caf"
	rows := PictureSelectionKeyboard(cbID, pics, []int{0, 1, 2}, 2)
	if len(rows) == 0 {
		t.Fatal("expected non-empty keyboard")
	}
	foundPromoWarning := false
	for _, row := range rows {
		for _, btn := range row {
			if len(btn.CallbackData) > 64 {
				t.Fatalf("callback data exceeds Telegram 64-byte limit (%d): %q", len(btn.CallbackData), btn.CallbackData)
			}
			if btn.Text == "⚠️ 45" {
				foundPromoWarning = true
			}
		}
	}
	if !foundPromoWarning {
		t.Fatal("expected ultra-tall picture #45 to display ⚠️ warning badge")
	}

	summary := FormatExcludedSummary(45, []int{0, 1, 2, 44})
	if !strings.Contains(summary, "41/45") || !strings.Contains(summary, "1-3, 45") {
		t.Fatalf("unexpected summary: %s", summary)
	}
}
