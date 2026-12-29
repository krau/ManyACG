package nhentai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/imroc/req/v3"
	"github.com/krau/ManyACG/internal/shared"
)

func TestGetArtworkInfo_V2API(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/galleries/677429" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": 677429,
			"media_id": "4150998",
			"title": {
				"english": "[Mothman (henreader)] Sample English",
				"japanese": "[もすまん (へんりいだ)] サンプル",
				"pretty": "Sample Pretty"
			},
			"tags": [
				{"type": "category", "name": "doujinshi"},
				{"type": "tag", "name": "glasses"},
				{"type": "tag", "name": "sole female"},
				{"type": "artist", "name": "henreader"}
			],
			"pages": [
				{"number": 2, "path": "galleries/4150998/2.webp", "width": 1280, "height": 1808, "thumbnail": "galleries/4150998/2t.webp.webp", "thumbnail_width": 200, "thumbnail_height": 282},
				{"number": 1, "path": "galleries/4150998/1.webp", "width": 1280, "height": 960, "thumbnail": "galleries/4150998/1t.webp", "thumbnail_width": 200, "thumbnail_height": 150}
			]
		}`))
	}))
	defer srv.Close()

	nh := &Nhentai{
		reqClient:  req.C(),
		apiBaseURL: srv.URL,
	}

	art, err := nh.GetArtworkInfo(context.Background(), "https://nhentai.net/g/677429/")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if art.Title != "Sample Pretty" {
		t.Fatalf("unexpected title: %q", art.Title)
	}
	if art.Description != "[Mothman (henreader)] Sample English [もすまん (へんりいだ)] サンプル" {
		t.Fatalf("unexpected description: %q", art.Description)
	}
	if art.SourceURL != "https://nhentai.net/g/677429" || art.SourceType != shared.SourceTypeNhentai || !art.R18 {
		t.Fatalf("unexpected source metadata: url=%q type=%q r18=%v", art.SourceURL, art.SourceType, art.R18)
	}
	if art.Artist == nil || art.Artist.Name != "henreader" || art.Artist.UID != "henreader" || art.Artist.Type != shared.SourceTypeNhentai {
		t.Fatalf("unexpected artist: %+v", art.Artist)
	}
	if len(art.Tags) != 2 || art.Tags[0] != "glasses" || art.Tags[1] != "sole female" {
		t.Fatalf("unexpected tags: %v", art.Tags)
	}
	if len(art.Pictures) != 2 {
		t.Fatalf("expected 2 pictures, got %d", len(art.Pictures))
	}
	if art.Pictures[0].Index != 0 ||
		!strings.HasSuffix(art.Pictures[0].Original, "/galleries/4150998/1.webp") ||
		!strings.HasSuffix(art.Pictures[0].Thumbnail, "/galleries/4150998/1t.webp") ||
		art.Pictures[0].Width != 1280 || art.Pictures[0].Height != 960 {
		t.Fatalf("unexpected picture[0]: %+v", art.Pictures[0])
	}
	if art.Pictures[1].Index != 1 ||
		!strings.HasSuffix(art.Pictures[1].Original, "/galleries/4150998/2.webp") ||
		!strings.HasSuffix(art.Pictures[1].Thumbnail, "/galleries/4150998/2t.webp.webp") ||
		art.Pictures[1].Width != 1280 || art.Pictures[1].Height != 1808 {
		t.Fatalf("unexpected picture[1]: %+v", art.Pictures[1])
	}
}

func TestGetArtworkInfo_NullJapaneseTitleAndFallbackArtist(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": 100,
			"media_id": "200",
			"title": {
				"english": "Only English",
				"japanese": null,
				"pretty": ""
			},
			"tags": [],
			"pages": [
				{"number": 1, "path": "galleries/200/1.jpg", "width": 800, "height": 1200, "thumbnail": ""}
			]
		}`))
	}))
	defer srv.Close()

	nh := &Nhentai{
		reqClient:  req.C(),
		apiBaseURL: srv.URL,
	}

	art, err := nh.GetArtworkInfo(context.Background(), "https://nhentai.net/g/100")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if art.Title != "Only English" || art.Description != "Only English" {
		t.Fatalf("unexpected title/description: %q / %q", art.Title, art.Description)
	}
	if art.Artist.Name != "Nhentai" || art.Artist.UID != "1" {
		t.Fatalf("unexpected fallback artist: %+v", art.Artist)
	}
	if art.Pictures[0].Thumbnail != art.Pictures[0].Original {
		t.Fatalf("expected thumbnail to fallback to original: %+v", art.Pictures[0])
	}
}

func TestGetArtworkInfo_Errors(t *testing.T) {
	t.Run("empty pages", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":1,"media_id":"1","title":{"english":"t","pretty":"t"},"tags":[],"pages":[]}`))
		}))
		defer srv.Close()

		nh := &Nhentai{reqClient: req.C(), apiBaseURL: srv.URL}
		_, err := nh.GetArtworkInfo(context.Background(), "https://nhentai.net/g/1")
		if !errors.Is(err, ErrNhentaiResponseError) {
			t.Fatalf("expected ErrNhentaiResponseError, got %v", err)
		}
	})

	t.Run("http error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		nh := &Nhentai{reqClient: req.C(), apiBaseURL: srv.URL}
		_, err := nh.GetArtworkInfo(context.Background(), "https://nhentai.net/g/99999999")
		if !errors.Is(err, ErrNhentaiResponseError) {
			t.Fatalf("expected ErrNhentaiResponseError, got %v", err)
		}
	})
}
