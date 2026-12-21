package twitter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/imroc/req/v3"
	"github.com/krau/ManyACG/internal/shared"
)

func TestGetArtworkInfo_FxTwitterSuccessSkipsVxTwitter(t *testing.T) {
	vxCalled := false
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_/status/123456" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"code": 200,
			"message": "OK",
			"tweet": {
				"id": "123456",
				"text": "hello #art",
				"possibly_sensitive": false,
				"author": {
					"id": "998877",
					"name": "Artist Name",
					"screen_name": "artist_handle"
				},
				"media": {
					"photos": [{
						"type": "photo",
						"url": "https://pbs.twimg.com/media/abc.jpg?format=jpg",
						"width": 1200,
						"height": 800
					}]
				}
			}
		}`))
	}))
	defer fxServer.Close()

	vxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vxCalled = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer vxServer.Close()

	tw := &Twitter{
		reqClient: req.C(),
		fxBaseURL: fxServer.URL,
		vxBaseURL: vxServer.URL,
	}

	art, err := tw.GetArtworkInfo(context.Background(), "https://x.com/artist_handle/status/123456")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if vxCalled {
		t.Fatal("expected vxtwitter not to be called when fxtwitter succeeds")
	}
	if art.Artist.UID != "998877" || art.Artist.Username != "artist_handle" {
		t.Fatalf("unexpected artist: %+v", art.Artist)
	}
	if len(art.Pictures) != 1 || art.Pictures[0].Original != "https://pbs.twimg.com/media/abc.jpg?name=orig" {
		t.Fatalf("unexpected pictures: %+v", art.Pictures)
	}
}

func TestGetArtworkInfo_FallbackToVxTwitterForR18PhotoAndVideo(t *testing.T) {
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":404,"message":"NOT_FOUND","tweet":null}`))
	}))
	defer fxServer.Close()

	vxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/_/status/2132814048152686966":
			_, _ = w.Write([]byte(`{
				"tweetID": "2132814048152686966",
				"tweetURL": "https://twitter.com/Akatsuki_2013/status/2132814048152686966",
				"text": "NIKKE illustration #NIKKE",
				"user_name": "Akatsuki",
				"user_screen_name": "Akatsuki_2013",
				"possibly_sensitive": true,
				"media_extended": [
					{
						"type": "image",
						"url": "https://pbs.twimg.com/media/HZlG-HGaUAA6u_L.jpg?format=jpg",
						"thumbnail_url": "https://pbs.twimg.com/media/HZlG-HGaUAA6u_L.jpg",
						"size": {"width": 2000, "height": 1414}
					},
					{
						"type": "video",
						"url": "https://video.twimg.com/ext_tw_video/1/vid/1280x720/a.mp4?tag=12",
						"thumbnail_url": "https://pbs.twimg.com/ext_tw_video_thumb/1/img/a.jpg?name=orig",
						"duration_millis": 12500,
						"size": {"width": 1280, "height": 720}
					},
					{
						"type": "gif",
						"url": "https://video.twimg.com/tweet_video/b.mp4",
						"thumbnail_url": "https://pbs.twimg.com/tweet_video_thumb/b.jpg",
						"duration_millis": 0,
						"size": {"width": 640, "height": 480}
					}
				]
			}`))
		case "/Akatsuki_2013":
			_, _ = w.Write([]byte(`{"id": 969235160, "screen_name": "Akatsuki_2013"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer vxServer.Close()

	tw := &Twitter{
		reqClient: req.C(),
		fxBaseURL: fxServer.URL,
		vxBaseURL: vxServer.URL,
	}

	art, err := tw.GetArtworkInfo(context.Background(), "https://x.com/Akatsuki_2013/status/2132814048152686966")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !art.R18 {
		t.Fatal("expected R18 to be true")
	}
	if art.SourceType != shared.SourceTypeTwitter || art.SourceURL != "https://x.com/Akatsuki_2013/status/2132814048152686966" {
		t.Fatalf("unexpected source: %s %s", art.SourceType, art.SourceURL)
	}
	if art.Artist.UID != "969235160" || art.Artist.Username != "Akatsuki_2013" || art.Artist.Name != "Akatsuki" {
		t.Fatalf("unexpected artist: %+v", art.Artist)
	}
	if len(art.Pictures) != 1 {
		t.Fatalf("expected 1 picture, got %d", len(art.Pictures))
	}
	if art.Pictures[0].Original != "https://pbs.twimg.com/media/HZlG-HGaUAA6u_L.jpg?name=orig" ||
		art.Pictures[0].Thumbnail != "https://pbs.twimg.com/media/HZlG-HGaUAA6u_L.jpg?name=medium" ||
		art.Pictures[0].Width != 2000 || art.Pictures[0].Height != 1414 {
		t.Fatalf("unexpected picture: %+v", art.Pictures[0])
	}
	if len(art.Videos) != 2 {
		t.Fatalf("expected 2 videos, got %d", len(art.Videos))
	}
	if art.Videos[0].URL != "https://video.twimg.com/ext_tw_video/1/vid/1280x720/a.mp4" ||
		art.Videos[0].Poster != "https://pbs.twimg.com/ext_tw_video_thumb/1/img/a.jpg" ||
		art.Videos[0].Duration != 12500 || art.Videos[0].MimeType != "video/mp4" {
		t.Fatalf("unexpected video[0]: %+v", art.Videos[0])
	}
	if art.Videos[1].MimeType != "image/gif" || art.Videos[1].Index != 1 {
		t.Fatalf("unexpected video[1]: %+v", art.Videos[1])
	}
}

func TestVxTwitterStripsBareMediaTCOLink(t *testing.T) {
	resp := &VxTwitterApiResp{
		TweetID:           "2134982219689271384",
		Text:              "https://t.co/Et2WpQ4pvO",
		UserName:          "ふみひこ",
		UserScreenName:    "Fu_MiHi_Ko",
		PossiblySensitive: true,
		MediaExtended: []VxTwitterMedia{{
			Type: "image",
			URL:  "https://pbs.twimg.com/media/HaC276HawAAcQe9.jpg",
			Size: VxTwitterMediaSize{Width: 848, Height: 1200},
		}},
	}
	art, err := resp.ToArtwork("983317821823172608")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if art.Description != "" {
		t.Fatalf("expected empty description, got %q", art.Description)
	}
	if art.Title != "Fu_MiHi_Ko/2134982219689271384" {
		t.Fatalf("expected fallback title, got %q", art.Title)
	}
}

func TestGetArtworkInfo_AgeRestrictedProfileFallsBackToScreenNameUID(t *testing.T) {
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":404,"message":"NOT_FOUND","tweet":null}`))
	}))
	defer fxServer.Close()

	vxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/_/status/1908487339116261533":
			_, _ = w.Write([]byte(`{
				"tweetID": "1908487339116261533",
				"text": "r18 clip",
				"user_name": "Malcony",
				"user_screen_name": "Malcony999",
				"possibly_sensitive": true,
				"media_extended": [{
					"type": "video",
					"url": "https://video.twimg.com/ext_tw_video/1/vid/1080x1920/v.mp4",
					"thumbnail_url": "https://pbs.twimg.com/ext_tw_video_thumb/1/img/v.jpg",
					"duration_millis": 5000,
					"size": {"width": 1080, "height": 1920}
				}]
			}`))
		case "/Malcony999":
			_, _ = w.Write([]byte(`{"error": "User is age-restricted"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer vxServer.Close()

	tw := &Twitter{
		reqClient: req.C(),
		fxBaseURL: fxServer.URL,
		vxBaseURL: vxServer.URL,
	}

	art, err := tw.GetArtworkInfo(context.Background(), "https://x.com/Malcony999/status/1908487339116261533")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if art.Artist.UID != "malcony999" {
		t.Fatalf("expected lowercased screen_name uid, got %q", art.Artist.UID)
	}
}

func TestGetArtworkInfo_BothFailReturnsRequestFailed(t *testing.T) {
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":404,"message":"NOT_FOUND","tweet":null}`))
	}))
	defer fxServer.Close()

	vxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><body>Failed to scan your link!</body></html>`))
	}))
	defer vxServer.Close()

	tw := &Twitter{
		reqClient: req.C(),
		fxBaseURL: fxServer.URL,
		vxBaseURL: vxServer.URL,
	}

	_, err := tw.GetArtworkInfo(context.Background(), "https://x.com/nobody/status/999999999999")
	if !errors.Is(err, ErrRequestFailed) {
		t.Fatalf("expected ErrRequestFailed, got %v", err)
	}
}

func TestGetArtworkInfo_FxTwitterNoMediaDoesNotFallback(t *testing.T) {
	vxCalled := false
	fxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"code": 200,
			"message": "OK",
			"tweet": {
				"id": "123456",
				"text": "text only tweet",
				"author": {"id": "1", "name": "User", "screen_name": "user"}
			}
		}`))
	}))
	defer fxServer.Close()

	vxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vxCalled = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer vxServer.Close()

	tw := &Twitter{
		reqClient: req.C(),
		fxBaseURL: fxServer.URL,
		vxBaseURL: vxServer.URL,
	}

	_, err := tw.GetArtworkInfo(context.Background(), "https://x.com/user/status/123456")
	if !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL, got %v", err)
	}
	if vxCalled {
		t.Fatal("expected vxtwitter not to be called for valid text-only tweet")
	}
}
