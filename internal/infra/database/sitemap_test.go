package database

import (
	"context"
	"testing"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/unvgo/ouid"
)

func TestPopularTagsAndSitemapQueries(t *testing.T) {
	db := newArtworkQueryTestDB(t)
	ctx := context.Background()
	id := func(n int) ouid.OUID { return artworkQueryTestID(t, n) }

	artistA := &entity.Artist{ID: id(10), Name: "Artist A", Type: "pixiv", UID: "10", Username: "a"}
	artistB := &entity.Artist{ID: id(11), Name: "Artist B", Type: "pixiv", UID: "11", Username: "b"}
	artistR18Only := &entity.Artist{ID: id(12), Name: "Artist R18", Type: "pixiv", UID: "12", Username: "r18"}
	artworkQueryTestInsert(t, db, artistA)
	artworkQueryTestInsert(t, db, artistB)
	artworkQueryTestInsert(t, db, artistR18Only)

	tagMiku := &entity.Tag{ID: id(20), Name: "初音未来"}
	tagJK := &entity.Tag{ID: id(21), Name: "JK"}
	tagR18 := &entity.Tag{ID: id(22), Name: "R18Only"}
	artworkQueryTestInsert(t, db, tagMiku)
	artworkQueryTestInsert(t, db, tagJK)
	artworkQueryTestInsert(t, db, tagR18)

	// 2 SFW artworks by Artist A with pics, 1 SFW by Artist B with pic, 1 SFW without pic, 1 R18 with pic
	art1 := &entity.Artwork{
		ID: id(1), Title: "Art 1", SourceType: "pixiv", SourceURL: "https://example.com/1",
		ArtistID: artistA.ID, R18: false, CreatedAt: artworkQueryTestTime(1), UpdatedAt: artworkQueryTestTime(10),
		Tags:     []*entity.Tag{tagMiku, tagJK},
		Pictures: []*entity.Picture{{ID: id(101), ArtworkID: id(1), OrderIndex: 0, Thumbnail: "https://img/1.jpg"}},
	}
	art2 := &entity.Artwork{
		ID: id(2), Title: "Art 2", SourceType: "pixiv", SourceURL: "https://example.com/2",
		ArtistID: artistA.ID, R18: false, CreatedAt: artworkQueryTestTime(2), UpdatedAt: artworkQueryTestTime(20),
		Tags:     []*entity.Tag{tagMiku},
		Pictures: []*entity.Picture{{ID: id(102), ArtworkID: id(2), OrderIndex: 0, Thumbnail: "https://img/2.jpg"}},
	}
	art3 := &entity.Artwork{
		ID: id(3), Title: "Art 3", SourceType: "pixiv", SourceURL: "https://example.com/3",
		ArtistID: artistB.ID, R18: false, CreatedAt: artworkQueryTestTime(3), UpdatedAt: artworkQueryTestTime(30),
		Tags:     []*entity.Tag{tagMiku},
		Pictures: []*entity.Picture{{ID: id(103), ArtworkID: id(3), OrderIndex: 0, Thumbnail: "https://img/3.jpg"}},
	}
	artNoPic := &entity.Artwork{
		ID: id(4), Title: "No Pic", SourceType: "pixiv", SourceURL: "https://example.com/4",
		ArtistID: artistB.ID, R18: false, CreatedAt: artworkQueryTestTime(4), UpdatedAt: artworkQueryTestTime(40),
		Tags: []*entity.Tag{tagJK},
	}
	artR18 := &entity.Artwork{
		ID: id(5), Title: "R18 Art", SourceType: "pixiv", SourceURL: "https://example.com/5",
		ArtistID: artistR18Only.ID, R18: true, CreatedAt: artworkQueryTestTime(5), UpdatedAt: artworkQueryTestTime(50),
		Tags:     []*entity.Tag{tagR18},
		Pictures: []*entity.Picture{{ID: id(105), ArtworkID: id(5), OrderIndex: 0, Thumbnail: "https://img/5.jpg"}},
	}
	for _, art := range []*entity.Artwork{art1, art2, art3, artNoPic, artR18} {
		artworkQueryTestInsert(t, db, art)
	}

	// PopularTags (SFW, minCount=1)
	popTags, err := db.PopularTags(ctx, shared.R18TypeNone, 1, 10)
	if err != nil {
		t.Fatalf("PopularTags error: %v", err)
	}
	if len(popTags) != 2 {
		t.Fatalf("expected 2 SFW tags, got %d", len(popTags))
	}
	if popTags[0].Name != "初音未来" || popTags[0].Count != 3 {
		t.Fatalf("expected top tag 初音未来(3), got %s(%d)", popTags[0].Name, popTags[0].Count)
	}
	if popTags[1].Name != "JK" || popTags[1].Count != 1 {
		t.Fatalf("expected second tag JK(1), got %s(%d)", popTags[1].Name, popTags[1].Count)
	}

	tagCountMin2, err := db.CountPopularTags(ctx, shared.R18TypeNone, 2)
	if err != nil {
		t.Fatalf("CountPopularTags error: %v", err)
	}
	if tagCountMin2 != 1 {
		t.Fatalf("expected 1 tag with minCount=2, got %d", tagCountMin2)
	}

	// QuerySitemapArtworks (only SFW with pictures, ordered by created_at DESC)
	sitemapArts, err := db.QuerySitemapArtworks(ctx, 0, 10)
	if err != nil {
		t.Fatalf("QuerySitemapArtworks error: %v", err)
	}
	if len(sitemapArts) != 3 {
		t.Fatalf("expected 3 sitemap artworks, got %d", len(sitemapArts))
	}
	if sitemapArts[0].ID != art3.ID || len(sitemapArts[0].Pictures) != 1 || sitemapArts[0].Pictures[0].Thumbnail != "https://img/3.jpg" {
		t.Fatalf("unexpected first sitemap artwork: %+v", sitemapArts[0])
	}

	// QuerySitemapArtists & CountSitemapArtists
	artistTotal, err := db.CountSitemapArtists(ctx)
	if err != nil {
		t.Fatalf("CountSitemapArtists error: %v", err)
	}
	if artistTotal != 2 {
		t.Fatalf("expected 2 sitemap artists, got %d", artistTotal)
	}

	sitemapArtists, err := db.QuerySitemapArtists(ctx, 0, 10)
	if err != nil {
		t.Fatalf("QuerySitemapArtists error: %v", err)
	}
	if len(sitemapArtists) != 2 {
		t.Fatalf("expected 2 sitemap artists, got %d", len(sitemapArtists))
	}
	if sitemapArtists[0].ID != artistA.ID || sitemapArtists[0].Count != 2 {
		t.Fatalf("expected artistA(2) first, got %+v", sitemapArtists[0])
	}
	if sitemapArtists[0].UpdatedAt.IsZero() {
		t.Fatalf("expected non-zero updated_at for artistA")
	}
}
