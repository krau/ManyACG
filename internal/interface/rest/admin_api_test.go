package rest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/database"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/infra/source"
	"github.com/krau/ManyACG/internal/infra/storage"
	"github.com/krau/ManyACG/internal/interface/rest"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var restTestCache string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "manyacg-rest-test-*")
	if err != nil {
		panic(err)
	}
	restTestCache = filepath.Join(dir, "cache")
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(fmt.Sprintf("[storage]\ncache_dir = %q\n", restTestCache)), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}
	origWD, _ := os.Getwd()
	_ = os.Chdir(dir)
	_ = runtimecfg.Get()
	if origWD != "" {
		_ = os.Chdir(origWD)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type testNamer struct{}

func (testNamer) MatchesSourceURL(text string) (string, bool) {
	for tok := range strings.FieldsSeq(text) {
		if strings.HasPrefix(tok, "https://pixiv.test/artworks/") {
			return tok, true
		}
	}
	return "", false
}

func (testNamer) PrettyFileName(_ shared.ArtworkLike, pic shared.PictureLike) string {
	return fmt.Sprintf("img_%d.png", pic.GetIndex())
}

type testFetcher struct {
	artworks map[string]*dto.FetchedArtwork
}

func (f *testFetcher) GetArtworkInfo(_ context.Context, sourceURL string) (*dto.FetchedArtwork, error) {
	aw, ok := f.artworks[sourceURL]
	if !ok {
		return nil, errs.ErrRecordNotFound
	}
	return aw, nil
}

type testStorage struct{ dir string }

func (s *testStorage) Init(context.Context) error { return nil }
func (s *testStorage) Save(_ context.Context, r io.Reader, relPath string) (*shared.StorageDetail, error) {
	full := filepath.Join(s.dir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(full, data, 0o600); err != nil {
		return nil, err
	}
	return &shared.StorageDetail{Type: shared.StorageTypeLocal, Path: relPath, Mime: "image/png"}, nil
}
func (s *testStorage) GetFile(_ context.Context, detail shared.StorageDetail) (io.ReadCloser, error) {
	return os.Open(filepath.Join(s.dir, filepath.FromSlash(detail.Path)))
}
func (s *testStorage) Delete(_ context.Context, detail shared.StorageDetail) error {
	err := os.Remove(filepath.Join(s.dir, filepath.FromSlash(detail.Path)))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

type deletedMsgCall struct {
	chatID     int64
	messageIDs []int
}

type testChannelPub struct {
	available        *bool
	nextID           int
	publishErr       error
	refreshErr       error
	refreshErrByChat map[int64]error
	sendErr          error
	deleteErr        error
	deleteErrByChat  map[int64]error
	refreshCalls     int
	refreshedChats   []int64
	deletedCalls     []deletedMsgCall
}

func (p *testChannelPub) Available() bool {
	if p.available != nil {
		return *p.available
	}
	return true
}
func (p *testChannelPub) ChannelID() int64 { return -100999 }
func (p *testChannelPub) BotID() int64     { return 123 }
func (p *testChannelPub) ChannelMessageURL(messageID int) string {
	return fmt.Sprintf("https://t.me/c/999/%d", messageID)
}
func (p *testChannelPub) PublishArtwork(_ context.Context, aw *entity.CachedArtworkData) ([]service.TelegramPublishedMedia, error) {
	if p.publishErr != nil {
		return nil, p.publishErr
	}
	out := make([]service.TelegramPublishedMedia, 0, len(aw.Pictures)+len(aw.Videos))
	for i := range aw.Pictures {
		p.nextID++
		out = append(out, service.TelegramPublishedMedia{
			MediaType:  service.PublishedMediaTypePhoto,
			Index:      i,
			ChatID:     p.ChannelID(),
			MessageID:  p.nextID,
			FileID:     fmt.Sprintf("f%d", p.nextID),
			MessageURL: p.ChannelMessageURL(p.nextID),
		})
	}
	for i := range aw.Videos {
		p.nextID++
		out = append(out, service.TelegramPublishedMedia{
			MediaType:  service.PublishedMediaTypeVideo,
			Index:      i,
			ChatID:     p.ChannelID(),
			MessageID:  p.nextID,
			FileID:     fmt.Sprintf("v%d", p.nextID),
			MessageURL: p.ChannelMessageURL(p.nextID),
		})
	}
	return out, nil
}
func (p *testChannelPub) RefreshCaption(context.Context, *entity.Artwork) error {
	p.refreshCalls++
	return p.refreshErr
}
func (p *testChannelPub) RefreshCaptionInChat(_ context.Context, chatID int64, _ *entity.Artwork) error {
	p.refreshCalls++
	p.refreshedChats = append(p.refreshedChats, chatID)
	if p.refreshErrByChat != nil {
		if err := p.refreshErrByChat[chatID]; err != nil {
			return err
		}
	}
	return p.refreshErr
}
func (p *testChannelPub) SendToChat(_ context.Context, chatID int64, _ shared.ArtworkLike) ([]service.TelegramPublishedMedia, error) {
	if p.sendErr != nil {
		return nil, p.sendErr
	}
	p.nextID++
	return []service.TelegramPublishedMedia{{MediaType: service.PublishedMediaTypePhoto, Index: 0, ChatID: chatID, MessageID: p.nextID}}, nil
}
func (p *testChannelPub) DeleteMessages(_ context.Context, chatID int64, messageIDs []int) error {
	if p.deleteErrByChat != nil {
		if err := p.deleteErrByChat[chatID]; err != nil {
			return err
		}
	}
	if p.deleteErr != nil {
		return p.deleteErr
	}
	cp := append([]int(nil), messageIDs...)
	p.deletedCalls = append(p.deletedCalls, deletedMsgCall{chatID: chatID, messageIDs: cp})
	return nil
}

type testTelegramBot struct {
	nextMsgID  int
	syncErr    error
	asyncCalls int
}

func (b *testTelegramBot) SendArtworkInfo(_ context.Context, _ string, _ int64, _ string) {
	b.asyncCalls++
}

func (b *testTelegramBot) SendArtworkInfoSync(_ context.Context, _ string, _ int64, _ string) (int, error) {
	if b.syncErr != nil {
		return 0, b.syncErr
	}
	b.nextMsgID++
	return b.nextMsgID, nil
}

func makePNGBytes(t *testing.T, w, h int, seed byte) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: seed + byte(x*3), G: byte(y * 5), B: byte((x ^ y) * 7), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type restTestSuite struct {
	restApp *rest.RestApp
	serv    *service.Service
	jobMgr  *service.PublishJobManager
	tgBot   *testTelegramBot
	fetcher *testFetcher
	imgSrv  *httptest.Server
	pngA    []byte
}

func newRestTestSuite(t *testing.T, restCfg runtimecfg.RestConfig, withChannel bool) *restTestSuite {
	t.Helper()
	dir := t.TempDir()
	storDir := filepath.Join(dir, "storage")

	gdb, err := gorm.Open(gormlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := gdb.AutoMigrate(
		&entity.Artist{}, &entity.Tag{}, &entity.TagAlias{}, &entity.Artwork{},
		&entity.Picture{}, &entity.Video{}, &entity.UgoiraMeta{},
		&entity.CachedArtwork{}, &entity.DeletedRecord{}, &entity.ApiKey{},
		&entity.PictureVisionResult{},
	); err != nil {
		t.Fatal(err)
	}
	db := database.NewFromGorm(gdb)

	kv, err := kvstor.Open(runtimecfg.KVDBConfig{
		Type: "bbolt", Path: filepath.Join(dir, "kv.bbolt"),
		Bucket: "manyacg", TTLBucket: "manyacg_ttl", TTLBatchLimit: 100, TTLSweepPeriod: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kv.Close() })

	pngA := makePNGBytes(t, 48, 48, 20)
	pngPromo := makePNGBytes(t, 32, 120, 90)
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		switch r.URL.Path {
		case "/a.png":
			_, _ = w.Write(pngA)
		case "/promo.png":
			_, _ = w.Write(pngPromo)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(imgSrv.Close)

	fetcher := &testFetcher{artworks: make(map[string]*dto.FetchedArtwork)}
	var opts []service.Option
	opts = append(opts, service.WithArtworkFetcher(fetcher))
	if withChannel {
		opts = append(opts, service.WithChannelPublisher(&testChannelPub{}))
	}
	serv := service.NewService(
		db, nil, nil,
		map[shared.StorageType]storage.Storage{shared.StorageTypeLocal: &testStorage{dir: storDir}},
		map[shared.SourceType]source.ArtworkNamer{shared.SourceTypePixiv: testNamer{}},
		runtimecfg.StorageConfig{OriginalType: string(shared.StorageTypeLocal), CacheDir: restTestCache},
		opts...,
	)
	jobMgr := service.NewPublishJobManager(serv, kv)

	appCfg := runtimecfg.AppConfig{
		Role:         runtimecfg.RoleMain,
		Capabilities: runtimecfg.Capabilities{runtimecfg.CapabilityRead},
	}
	var restOpts []rest.RestAppOption
	restOpts = append(restOpts, rest.WithPublishJobManager(jobMgr))
	var tgBot *testTelegramBot
	if withChannel {
		tgBot = &testTelegramBot{}
		restOpts = append(restOpts, rest.WithTelegramBot(tgBot))
	}
	restApp, err := rest.New(restCfg, appCfg, serv, kv, restOpts...)
	if err != nil {
		t.Fatal(err)
	}
	return &restTestSuite{
		restApp: restApp,
		serv:    serv,
		jobMgr:  jobMgr,
		tgBot:   tgBot,
		fetcher: fetcher,
		imgSrv:  imgSrv,
		pngA:    pngA,
	}
}

func TestRestConfigValidationAndAdminAddrIsolation(t *testing.T) {
	// Config validation: worker node cannot set admin_addr.
	if err := (runtimecfg.RestConfig{AdminAddr: "127.0.0.1:8081"}).Validate(false); err == nil {
		t.Fatal("expected error for admin_addr on worker node")
	}
	// Wildcard + loopback overlap on same port rejected.
	if err := (runtimecfg.RestConfig{Enable: true, Addr: "0.0.0.0:8080", AdminAddr: "127.0.0.1:8080"}).Validate(true); err == nil {
		t.Fatal("expected overlap error on port 8080")
	}
	// IPv6 address valid.
	if err := (runtimecfg.RestConfig{Enable: true, Addr: ":8080", AdminAddr: "[::1]:8081"}).Validate(true); err != nil {
		t.Fatalf("expected IPv6 admin_addr to be valid, got %v", err)
	}
	// Normalized equivalent wildcard addresses share main listener.
	if (runtimecfg.RestConfig{Enable: true, Addr: ":8080", AdminAddr: "0.0.0.0:8080"}).SeparateAdminListener(true) {
		t.Fatal("expected :8080 and 0.0.0.0:8080 to normalize as same listener")
	}

	// Admin-only mode (rest.enable=false, admin_addr set).
	sAdminOnly := newRestTestSuite(t, runtimecfg.RestConfig{
		Enable:    false,
		AdminAddr: "127.0.0.1:8081",
	}, true)
	if sAdminOnly.restApp.MainApp() != nil || sAdminOnly.restApp.AdminApp() == nil {
		t.Fatal("expected only AdminApp when rest.enable=false and admin_addr is set")
	}

	// Isolated mode: MainApp 404s /api/v1/admin/*, keeps legacy /api/v1/artwork/fetch;
	// AdminApp serves /api/v1/admin/* without wildcard CORS.
	sIso := newRestTestSuite(t, runtimecfg.RestConfig{
		Enable:    true,
		Addr:      "0.0.0.0:8080",
		AdminAddr: "127.0.0.1:8081",
	}, true)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/artworks/publish", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := sIso.restApp.MainApp().Test(req)
	if err != nil {
		t.Fatalf("MainApp request failed: %v", err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on MainApp for /api/v1/admin/*, got %d", resp.StatusCode)
	}
	if sIso.restApp.MainApp().Config().BodyLimit != fiber.DefaultBodyLimit {
		t.Fatalf("isolated MainApp should keep default BodyLimit (%d), got %d", fiber.DefaultBodyLimit, sIso.restApp.MainApp().Config().BodyLimit)
	}
	isoReq := httptest.NewRequest(http.MethodPost, "/api/v1/admin/artworks/publish", strings.NewReader(`{}`))
	isoReq.Header.Set("Content-Type", "application/json")
	isoReq.Header.Set("Origin", "https://evil.example")
	isoResp, err := sIso.restApp.AdminApp().Test(isoReq)
	if err != nil {
		t.Fatalf("AdminApp request failed: %v", err)
	}
	if isoResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on AdminApp, got %d", isoResp.StatusCode)
	}
	if got := isoResp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("isolated AdminApp should not send wildcard CORS header, got %q", got)
	}
}

func TestAdminAPI_AuthQuotaIsolationAndEndToEndFlow(t *testing.T) {
	suite := newRestTestSuite(t, runtimecfg.RestConfig{
		Enable:    true,
		Addr:      "0.0.0.0:8080",
		AdminAddr: "127.0.0.1:8081",
		Limit: runtimecfg.LimiterConfig{
			Enable:     true,
			Expiration: 60,
			Max:        1,
		},
	}, true)
	ctx := context.Background()

	_, err := suite.serv.CreateApiKey(ctx, "key_fetch_only", []shared.Permission{shared.PermissionFetchArtwork}, "fetch only")
	if err != nil {
		t.Fatal(err)
	}
	_, err = suite.serv.CreateApiKey(ctx, "key_post_only", []shared.Permission{shared.PermissionPostArtwork}, "post only")
	if err != nil {
		t.Fatal(err)
	}
	_, err = suite.serv.CreateApiKey(ctx, "key_sudo", []shared.Permission{shared.PermissionSudo}, "agent sudo")
	if err != nil {
		t.Fatal(err)
	}

	url1 := "https://pixiv.test/artworks/5001"
	url2 := "https://pixiv.test/artworks/5002"
	suite.fetcher.artworks[url1] = &dto.FetchedArtwork{
		Title:      "API Test Artwork",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url1,
		Tags:       []string{"anime"},
		Artist:     &dto.FetchedArtist{Name: "APIArtist", UID: "aa1"},
		Pictures: []*dto.FetchedPicture{
			{Index: 0, Width: 48, Height: 48, Original: suite.imgSrv.URL + "/a.png", Thumbnail: suite.imgSrv.URL + "/a.png"},
			{Index: 1, Width: 32, Height: 120, Original: suite.imgSrv.URL + "/promo.png", Thumbnail: suite.imgSrv.URL + "/promo.png"},
		},
	}
	suite.fetcher.artworks[url2] = &dto.FetchedArtwork{
		Title:      "API Async Artwork",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url2,
		Artist:     &dto.FetchedArtist{Name: "APIArtist", UID: "aa1"},
		Pictures: []*dto.FetchedPicture{
			{Index: 0, Width: 48, Height: 48, Original: suite.imgSrv.URL + "/a.png"},
		},
	}

	adminApp := suite.restApp.AdminApp()
	doJSON := func(app *fiber.App, method, path, apiKey string, useBearer bool, body any) (*http.Response, map[string]any) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			r = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, r)
		req.Header.Set("Content-Type", "application/json")
		if apiKey != "" {
			if useBearer {
				req.Header.Set("Authorization", "Bearer "+apiKey)
			} else {
				req.Header.Set("X-API-KEY", apiKey)
			}
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var parsed map[string]any
		_ = json.Unmarshal(raw, &parsed)
		return resp, parsed
	}

	// 1. fetch-only key cannot use refresh=true (requires edit_artwork -> 403).
	resp, _ := doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/fetch", "key_fetch_only", false, map[string]any{
		"url":     url1,
		"refresh": true,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for refresh=true with fetch-only key, got %d", resp.StatusCode)
	}

	// 1b. Admin fetch is POST-only (GET returns 405).
	getFetchReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/artworks/fetch?url="+url1, nil)
	getFetchReq.Header.Set("X-API-KEY", "key_sudo")
	getFetchResp, err := adminApp.Test(getFetchReq)
	if err != nil {
		t.Fatalf("GET admin fetch request failed: %v", err)
	}
	if getFetchResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 Method Not Allowed for GET /api/v1/admin/artworks/fetch, got %d", getFetchResp.StatusCode)
	}

	// 2. Valid fetch via Bearer auth succeeds and returns preview_path + suspicious_promo.
	resp, body := doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/fetch", "key_fetch_only", true, map[string]any{"url": url1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on fetch, got %d: %v", resp.StatusCode, body)
	}
	data := body["data"].(map[string]any)
	cacheID := data["cache_id"].(string)
	pics := data["pictures"].([]any)
	if len(pics) != 2 {
		t.Fatalf("expected 2 fetched pictures, got %d", len(pics))
	}
	pic0 := pics[0].(map[string]any)
	pic1 := pics[1].(map[string]any)
	if !strings.Contains(pic0["preview_path"].(string), cacheID+"/picture/0") {
		t.Fatalf("unexpected preview_path on pic0: %v", pic0["preview_path"])
	}
	if promo, _ := pic1["suspicious_promo"].(bool); !promo {
		t.Fatalf("expected pic1 to be flagged suspicious_promo=true, got %v", pic1)
	}

	// 3. Cross-namespace cache_id probing is rejected with 400.
	badCacheReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/artworks/cache/telegram:bot:username:1/picture/0", nil)
	badCacheReq.Header.Set("X-API-KEY", "key_sudo")
	badCacheResp, err := adminApp.Test(badCacheReq)
	if err != nil {
		t.Fatalf("bad cache_id request failed: %v", err)
	}
	if badCacheResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on non-OUID cache_id, got %d", badCacheResp.StatusCode)
	}

	// 4. Cache preview proxy returns image + nosniff header.
	imgReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/admin/artworks/cache/%s/picture/0?size=original", cacheID), nil)
	imgReq.Header.Set("X-API-KEY", "key_sudo")
	imgResp, err := adminApp.Test(imgReq)
	if err != nil {
		t.Fatal(err)
	}
	imgBytes, _ := io.ReadAll(imgResp.Body)
	_ = imgResp.Body.Close()
	if imgResp.StatusCode != http.StatusOK || !bytes.Equal(imgBytes, suite.pngA) {
		t.Fatalf("unexpected preview proxy response: status=%d len=%d", imgResp.StatusCode, len(imgBytes))
	}
	if imgResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff")
	}

	// 5. Multipart dedup rejects non-image payloads with 400 (never silent 200 []).
	var badMP bytes.Buffer
	bw := multipart.NewWriter(&badMP)
	bfw, _ := bw.CreateFormFile("file", "notimage.txt")
	_, _ = bfw.Write([]byte("definitely not an image"))
	_ = bw.Close()
	badDedupReq := httptest.NewRequest(http.MethodPost, "/api/v1/admin/artworks/dedup", &badMP)
	badDedupReq.Header.Set("Content-Type", bw.FormDataContentType())
	badDedupReq.Header.Set("X-API-KEY", "key_sudo")
	badDedupResp, err := adminApp.Test(badDedupReq)
	if err != nil {
		t.Fatalf("invalid dedup upload request failed: %v", err)
	}
	if badDedupResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid image upload, got %d", badDedupResp.StatusCode)
	}

	// 5b. Invalid query parameter on DELETE /cache returns 400 (not 500).
	badQueryReq := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/artworks/cache?source_url="+url1+"&clear_telegram_file_ids=notabool", nil)
	badQueryReq.Header.Set("X-API-KEY", "key_sudo")
	badQueryResp, err := adminApp.Test(badQueryReq)
	if err != nil {
		t.Fatalf("bad query request failed: %v", err)
	}
	if badQueryResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid clear_telegram_file_ids query param, got %d", badQueryResp.StatusCode)
	}

	// 5c. Dry-run on unpublished artwork always emits explicit would_conflict=false (never omitted).
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/publish", "key_sudo", false, map[string]any{
		"cache_id":           cacheID,
		"auto_exclude_promo": true,
		"dry_run":            true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on dry_run of new artwork, got %d: %v", resp.StatusCode, body)
	}
	dryNewData := body["data"].(map[string]any)
	if wc, exists := dryNewData["would_conflict"]; !exists || wc != false {
		t.Fatalf("expected explicit would_conflict=false in dry_run response, got exists=%v val=%v (%v)", exists, wc, dryNewData)
	}

	// 6. Sync publish (auto_exclude_promo) -> 409 already exists -> Patch -> Reindex 503 -> Delete -> 409 deleted -> force_undelete succeeds.
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/publish", "key_sudo", false, map[string]any{
		"cache_id":           cacheID,
		"auto_exclude_promo": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on publish, got %d: %v", resp.StatusCode, body)
	}
	pubData := body["data"].(map[string]any)
	if _, exists := pubData["would_conflict"]; exists {
		t.Fatalf("expected would_conflict to be omitted on non-dry-run publish, got %v", pubData)
	}
	if int(pubData["selected_count"].(float64)) != 1 || int(pubData["total_count"].(float64)) != 2 {
		t.Fatalf("expected auto_exclude_promo to select 1/2, got %v/%v", pubData["selected_count"], pubData["total_count"])
	}
	tgData, ok := pubData["telegram"].(map[string]any)
	if !ok || tgData["posted"] != true {
		t.Fatalf("expected nested telegram.posted=true in publish response, got %v", pubData)
	}
	tgMsgs := tgData["messages"].([]any)
	if len(tgMsgs) != 1 || tgMsgs[0].(map[string]any)["chat_id"] == nil {
		t.Fatalf("expected telegram.messages[0].chat_id, got %v", tgMsgs)
	}
	artworkID := pubData["artwork"].(map[string]any)["id"].(string)

	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/publish", "key_sudo", false, map[string]any{
		"source_url": url1,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 already_exists on duplicate publish, got %d: %v", resp.StatusCode, body)
	}

	// 6b. Dry-run on already-posted artwork returns 200 preview with would_conflict=true and selected_indexes.
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/publish", "key_sudo", false, map[string]any{
		"source_url":         url1,
		"auto_exclude_promo": true,
		"dry_run":            true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on dry_run of existing artwork, got %d: %v", resp.StatusCode, body)
	}
	dryData := body["data"].(map[string]any)
	if dryData["publish_status"] != "posted" || dryData["would_conflict"] != true || dryData["conflict_code"] != "already_exists" {
		t.Fatalf("unexpected dry_run conflict preview: %v", dryData)
	}
	if selIdx, ok := dryData["selected_indexes"].([]any); !ok || len(selIdx) != 1 || int(selIdx[0].(float64)) != 0 {
		t.Fatalf("expected selected_indexes=[0], got %v", dryData["selected_indexes"])
	}

	// 6c. Upstream Telegram failure returns 502 with actionable error message and stage/code.
	urlFail := "https://pixiv.test/artworks/5003"
	suite.fetcher.artworks[urlFail] = &dto.FetchedArtwork{
		Title:      "Channel Error Artwork",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  urlFail,
		Artist:     &dto.FetchedArtist{Name: "APIArtist", UID: "aa1"},
		Pictures:   []*dto.FetchedPicture{{Index: 0, Width: 48, Height: 48, Original: suite.imgSrv.URL + "/a.png"}},
	}
	suite.serv.SetChannelPublisher(&testChannelPub{
		publishErr: errors.New(`telego: sendMediaGroup: api: 400 "Bad Request: chat not found"`),
	})
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/publish", "key_sudo", false, map[string]any{
		"source_url": urlFail,
	})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on upstream telegram failure, got %d: %v", resp.StatusCode, body)
	}
	if !strings.Contains(body["message"].(string), "chat not found") {
		t.Fatalf("expected actionable telegram error message, got %v", body)
	}
	if errData, ok := body["data"].(map[string]any); !ok || errData["code"] != "telegram_publish_failed" || errData["stage"] != "telegram_posting" {
		t.Fatalf("unexpected error data: %v", body)
	}
	suite.serv.SetChannelPublisher(&testChannelPub{
		refreshErr: errors.New(`telego: editMessageCaption: api: 400 "Bad Request: message to edit not found"`),
		sendErr:    errors.New(`telego: sendPhoto: api: 400 "Bad Request: chat not found"`),
	})
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/telegram/artworks/"+artworkID+"/recaption", "key_sudo", false, nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on recaption failure, got %d: %v", resp.StatusCode, body)
	}
	if errData, ok := body["data"].(map[string]any); !ok || errData["code"] != "telegram_api_failed" || errData["stage"] != "telegram_recaptioning" {
		t.Fatalf("expected code=telegram_api_failed & stage=telegram_recaptioning on recaption 502, got %v", body)
	}
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/telegram/sendto", "key_sudo", false, map[string]any{
		"source_url": url1,
		"chat_id":    12345,
	})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on sendto failure, got %d: %v", resp.StatusCode, body)
	}
	if errData, ok := body["data"].(map[string]any); !ok || errData["code"] != "telegram_api_failed" || errData["stage"] != "telegram_sending" {
		t.Fatalf("expected code=telegram_api_failed & stage=telegram_sending on sendto 502, got %v", body)
	}
	suite.serv.SetChannelPublisher(&testChannelPub{})

	// 6d. Admin telegram/send_artwork_info runs synchronously by default (returning message_id and 502 errors) and supports async=true.
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/telegram/send_artwork_info", "key_sudo", false, map[string]any{
		"source_url": url1,
		"chat_id":    12345,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on sync send_artwork_info, got %d: %v", resp.StatusCode, body)
	}
	sendInfoData := body["data"].(map[string]any)
	if int(sendInfoData["message_id"].(float64)) != 1 || int64(sendInfoData["chat_id"].(float64)) != 12345 {
		t.Fatalf("unexpected sync send_artwork_info response: %v", sendInfoData)
	}
	suite.tgBot.syncErr = errors.New(`telego: sendPhoto: api: 400 "Bad Request: chat not found"`)
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/telegram/send_artwork_info", "key_sudo", false, map[string]any{
		"source_url": url1,
		"chat_id":    12345,
	})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on sync send_artwork_info failure, got %d: %v", resp.StatusCode, body)
	}
	if errData, ok := body["data"].(map[string]any); !ok || errData["code"] != "telegram_api_failed" || errData["stage"] != "telegram_sending" {
		t.Fatalf("expected code=telegram_api_failed & stage=telegram_sending on send_artwork_info 502, got %v", body)
	}
	suite.tgBot.syncErr = nil
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/telegram/send_artwork_info", "key_sudo", false, map[string]any{
		"source_url": url1,
		"chat_id":    12345,
		"async":      true,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 on async send_artwork_info, got %d: %v", resp.StatusCode, body)
	}
	if body["data"].(map[string]any)["queued"] != true {
		t.Fatalf("expected queued=true on async send_artwork_info, got %v", body)
	}

	resp, _ = doJSON(adminApp, http.MethodPatch, "/api/v1/admin/artworks/"+artworkID, "key_sudo", false, map[string]any{"title": "Updated"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on patch, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/"+artworkID+"/reindex", "key_sudo", false, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on reindex when search engine disabled, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(adminApp, http.MethodDelete, "/api/v1/admin/artworks/"+artworkID, "key_sudo", false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d", resp.StatusCode)
	}
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/publish", "key_sudo", false, map[string]any{
		"source_url": url1,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 deleted before force_undelete, got %d: %v", resp.StatusCode, body)
	}
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/publish", "key_sudo", false, map[string]any{
		"source_url":     url1,
		"force_undelete": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on force_undelete republish, got %d: %v", resp.StatusCode, body)
	}

	// 7. Async submit and job polling succeed with post_artwork permission.
	resp, body = doJSON(adminApp, http.MethodPost, "/api/v1/admin/artworks/publish", "key_post_only", false, map[string]any{
		"source_url": url2,
		"async":      true,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d: %v", resp.StatusCode, body)
	}
	jobID := body["data"].(map[string]any)["job_id"].(string)
	suite.jobMgr.Wait(5 * time.Second)

	resp, body = doJSON(adminApp, http.MethodGet, "/api/v1/admin/artworks/publish/jobs/"+jobID, "key_post_only", false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 polling job, got %d: %v", resp.StatusCode, body)
	}
	jobData := body["data"].(map[string]any)
	if jobData["status"] != string(service.PublishJobStatusSucceeded) || jobData["stage"] != string(service.PublishStageCompleted) {
		t.Fatalf("expected job succeeded at completed stage, got %v", body)
	}
	if _, hasDetail := jobData["stage_detail"]; hasDetail {
		t.Fatalf("expected empty stage_detail on completed job, got %v", jobData)
	}

	// 8. Public read route AND legacy API-key route are NOT rate-limit-bypassed by arbitrary X-API-KEY headers.
	for i := range 2 {
		pubReq := httptest.NewRequest(http.MethodGet, "/api/v1/artwork/count", nil)
		pubReq.Header.Set("X-API-KEY", "key_sudo")
		pubReq.Header.Set("X-Forwarded-For", "198.51.100.7")
		r, err := suite.restApp.MainApp().Test(pubReq)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if i == 1 && r.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("expected public route to still enforce rate limit (429) even with X-API-KEY, got %d", r.StatusCode)
		}
	}
	for i := range 2 {
		legacyReq := httptest.NewRequest(http.MethodGet, "/api/v1/artwork/fetch?url="+url1, nil)
		legacyReq.Header.Set("X-API-KEY", "invalid_guess_key")
		legacyReq.Header.Set("X-Forwarded-For", "198.51.100.8")
		r, err := suite.restApp.MainApp().Test(legacyReq)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if i == 1 && r.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("expected invalid X-API-KEY on legacy route to hit IP rate limit (429), got %d", r.StatusCode)
		}
	}
}

func TestAdminAPI_TelegramMessageDeletionAndSyncArtworkDelete(t *testing.T) {
	suite := newRestTestSuite(t, runtimecfg.RestConfig{
		Enable:    true,
		Addr:      "127.0.0.1:8080",
		AdminAddr: "127.0.0.1:8081",
	}, true)
	ctx := context.Background()
	if _, err := suite.serv.CreateApiKey(ctx, "key_sudo", []shared.Permission{shared.PermissionSudo}, "sudo"); err != nil {
		t.Fatal(err)
	}

	adminApp := suite.restApp.AdminApp()
	doJSON := func(method, path string, payload any) (*http.Response, map[string]any) {
		var bodyReader io.Reader
		if payload != nil {
			raw, _ := json.Marshal(payload)
			bodyReader = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, bodyReader)
		req.Header.Set("X-API-KEY", "key_sudo")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := adminApp.Test(req)
		if err != nil {
			t.Fatalf("request %s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}

	pub := &testChannelPub{}
	suite.serv.SetChannelPublisher(pub)

	// 1. Standalone DELETE /api/v1/admin/telegram/messages (validation, 502 error, success).
	resp, body := doJSON(http.MethodDelete, "/api/v1/admin/telegram/messages", map[string]any{
		"chat_id":     -100999,
		"message_ids": []int{0, -1},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on non-positive message_ids, got %d: %v", resp.StatusCode, body)
	}
	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/telegram/messages", map[string]any{
		"chat_id":     -100999,
		"message_ids": []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on >10 message_ids, got %d: %v", resp.StatusCode, body)
	}

	pub.deleteErr = errors.New(`telego: deleteMessages: api: 400 "Bad Request: message can't be deleted"`)
	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/telegram/messages", map[string]any{
		"chat_id":     -100999,
		"message_ids": []int{101, 102},
	})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on telegram deleteMessages failure, got %d: %v", resp.StatusCode, body)
	}
	if errData, ok := body["data"].(map[string]any); !ok || errData["code"] != "telegram_api_failed" || errData["stage"] != "telegram_deleting" {
		t.Fatalf("expected code=telegram_api_failed & stage=telegram_deleting, got %v", body)
	}
	pub.deleteErr = nil

	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/telegram/messages", map[string]any{
		"chat_id":     -100999,
		"message_ids": []int{102, 101, 102},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting telegram messages, got %d: %v", resp.StatusCode, body)
	}
	delMsgData := body["data"].(map[string]any)
	if delMsgData["deleted"] != true || len(delMsgData["deleted_message_ids"].([]any)) != 2 {
		t.Fatalf("unexpected telegram delete response: %v", delMsgData)
	}

	// 2. Multi-channel artwork: recorded in both configured (-100999) and historical (-100111) chats.
	// Recaption and DELETE /telegram/artworks/:id/messages operate on actual recorded chat_ids (not just config ChannelID).
	url1 := "https://pixiv.test/artworks/9001"
	suite.fetcher.artworks[url1] = &dto.FetchedArtwork{
		Title:      "Standalone TG Delete",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url1,
		Artist:     &dto.FetchedArtist{Name: "DelArtist", UID: "da1"},
		Pictures: []*dto.FetchedPicture{
			{Index: 0, Width: 48, Height: 48, Original: suite.imgSrv.URL + "/a.png"},
			{Index: 1, Width: 48, Height: 48, Original: suite.imgSrv.URL + "/a.png"},
		},
	}
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/artworks/publish", map[string]any{"source_url": url1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish url1 failed: %d %v", resp.StatusCode, body)
	}
	aw1ID := body["data"].(map[string]any)["artwork"].(map[string]any)["id"].(string)
	aw1Ent, err := suite.serv.GetArtworkByURL(ctx, url1)
	if err != nil {
		t.Fatal(err)
	}
	// Inject a second historical channel (-100111) into the artwork's pictures.
	for i, pic := range aw1Ent.Pictures {
		info := pic.TelegramInfo.Data()
		info.SetMessage(-100111, 500+i, "hist_mg")
		if err := suite.serv.UpdatePictureTelegramInfo(ctx, pic.ID, &info); err != nil {
			t.Fatal(err)
		}
	}

	// Explicit chat_id=0 is rejected with 400 (never silently widens to all chats).
	resp, _ = doJSON(http.MethodPost, "/api/v1/admin/telegram/artworks/"+aw1ID+"/recaption?chat_id=0", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on explicit chat_id=0 recaption, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(http.MethodDelete, "/api/v1/admin/telegram/artworks/"+aw1ID+"/messages", map[string]any{"chat_id": 0})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on explicit chat_id=0 delete messages, got %d", resp.StatusCode)
	}

	// Recaption without chat_id refreshes both recorded channels; if historical channel fails, active channel still succeeds with warnings.
	pub.refreshedChats = nil
	pub.refreshErrByChat = map[int64]error{-100999: nil, -100111: errors.New(`403 "Forbidden: kicked from old channel"`)}
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/telegram/artworks/"+aw1ID+"/recaption", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on partial multi-channel recaption, got %d: %v", resp.StatusCode, body)
	}
	recapTG := body["data"].(map[string]any)["telegram"].(map[string]any)
	if len(recapTG["chat_ids"].([]any)) != 1 || len(recapTG["failed_chats"].([]any)) != 1 {
		t.Fatalf("expected 1 succeeded and 1 failed chat on partial recaption, got %v", body)
	}
	pub.refreshErrByChat = nil

	pub.refreshedChats = nil
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/telegram/artworks/"+aw1ID+"/recaption", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on multi-channel recaption, got %d: %v", resp.StatusCode, body)
	}
	recapTG = body["data"].(map[string]any)["telegram"].(map[string]any)
	if len(recapTG["chat_ids"].([]any)) != 2 || len(pub.refreshedChats) != 2 {
		t.Fatalf("expected 2 recaptioned chats, got body=%v refreshed=%v", recapTG, pub.refreshedChats)
	}

	// Partial failure on multi-chat DELETE /telegram/artworks/:id/messages:
	// -100999 succeeds and clears its DB & CachedArtwork refs while -100111 fails (>48h/kicked);
	// returns 200 with both telegram.chats and telegram.failed_chats + warnings.
	pub.deleteErrByChat = map[int64]error{-100111: errors.New(`400 "Bad Request: message can't be deleted for everyone"`)}
	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/telegram/artworks/"+aw1ID+"/messages", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on partial multi-chat telegram message delete, got %d: %v", resp.StatusCode, body)
	}
	partTG := body["data"].(map[string]any)["telegram"].(map[string]any)
	if partTG["deleted"] != true || len(partTG["chats"].([]any)) != 1 || len(partTG["failed_chats"].([]any)) != 1 {
		t.Fatalf("expected 1 deleted chat and 1 failed_chat on partial delete, got %v", body)
	}
	if len(body["data"].(map[string]any)["warnings"].([]any)) == 0 {
		t.Fatalf("expected warnings on partial delete, got %v", body)
	}
	// Verify CachedArtwork had -100999 message refs and ChannelPublishFingerprint cleared.
	cached1, err := suite.serv.GetCachedArtworkByURL(ctx, url1)
	if err != nil {
		t.Fatal(err)
	}
	if cached1.Artwork.Data().ChannelPublishFingerprint != "" || cached1.Artwork.Data().Pictures[0].TelegramInfo.MessageID(-100999) != 0 {
		t.Fatalf("expected CachedArtwork fingerprint and -100999 refs to be cleared after partial delete, got %+v", cached1.Artwork.Data())
	}
	// When all remaining target chats fail on the dedicated telegram delete endpoint, it still returns 502.
	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/telegram/artworks/"+aw1ID+"/messages", nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 when all target chats fail on dedicated telegram delete endpoint, got %d: %v", resp.StatusCode, body)
	}
	if errData, ok := body["data"].(map[string]any); !ok || errData["code"] != "telegram_api_failed" || errData["stage"] != "telegram_deleting" || len(errData["failed_chats"].([]any)) != 1 {
		t.Fatalf("expected failed_chats in 502 data, got %v", body)
	}
	pub.deleteErrByChat = nil

	// Retry deletes the remaining historical channel (-100111).
	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/telegram/artworks/"+aw1ID+"/messages", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting remaining historical channel messages, got %d: %v", resp.StatusCode, body)
	}
	tgRes := body["data"].(map[string]any)["telegram"].(map[string]any)
	chats := tgRes["chats"].([]any)
	if tgRes["deleted"] != true || len(chats) != 1 || int64(chats[0].(map[string]any)["chat_id"].(float64)) != -100111 {
		t.Fatalf("expected remaining historical chat -100111 deleted, got %v", tgRes)
	}
	// Repeating the call now returns 409 because all channel message references were cleared.
	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/telegram/artworks/"+aw1ID+"/messages", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on second artwork telegram message delete, got %d: %v", resp.StatusCode, body)
	}

	// 3. DELETE /api/v1/admin/artworks/:id?delete_telegram_messages=true:
	// works on non-configured historical channel even when default publishing channel is unavailable (Available() == false);
	// upstream failure preserves DB row so caller can retry.
	url2 := "https://pixiv.test/artworks/9002"
	suite.fetcher.artworks[url2] = &dto.FetchedArtwork{
		Title:      "Sync Delete Artwork",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url2,
		Artist:     &dto.FetchedArtist{Name: "DelArtist", UID: "da1"},
		Pictures: []*dto.FetchedPicture{
			{Index: 0, Width: 48, Height: 48, Original: suite.imgSrv.URL + "/a.png"},
			{Index: 1, Width: 48, Height: 48, Original: suite.imgSrv.URL + "/a.png"},
		},
	}
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/artworks/publish", map[string]any{"source_url": url2})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish url2 failed: %d %v", resp.StatusCode, body)
	}
	aw2ID := body["data"].(map[string]any)["artwork"].(map[string]any)["id"].(string)
	aw2Ent, err := suite.serv.GetArtworkByURL(ctx, url2)
	if err != nil {
		t.Fatal(err)
	}
	// Move artwork's recorded messages entirely to a historical channel (-100777) different from config (-100999).
	for i, pic := range aw2Ent.Pictures {
		info := pic.TelegramInfo.Data()
		info.ClearMessage(-100999)
		info.SetMessage(-100777, 700+i, "old_mg")
		if err := suite.serv.UpdatePictureTelegramInfo(ctx, pic.ID, &info); err != nil {
			t.Fatal(err)
		}
	}
	noDefaultChan := false
	pub.available = &noDefaultChan

	// Invalid bool query, explicit telegram_chat_id=0, telegram_chat_id without delete_telegram_messages=true, and unknown JSON fields all return 400.
	resp, _ = doJSON(http.MethodDelete, "/api/v1/admin/artworks/"+aw2ID+"?delete_telegram_messages=notabool", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid delete_telegram_messages query, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(http.MethodDelete, "/api/v1/admin/artworks/"+aw2ID+"?delete_telegram_messages=true&telegram_chat_id=0", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on explicit telegram_chat_id=0, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(http.MethodDelete, "/api/v1/admin/artworks/"+aw2ID+"?telegram_chat_id=-100777", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on telegram_chat_id without delete_telegram_messages=true, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(http.MethodDelete, "/api/v1/admin/artworks/"+aw2ID, map[string]any{"delete_telegram_message": true})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown JSON field typo, got %d", resp.StatusCode)
	}

	// Upstream Telegram failure (e.g. >48h limit) is best-effort and MUST NOT block core artwork deletion:
	// returns 200 with artwork deleted in DB, warnings populated, and telegram.failed_chats retaining message_ids.
	pub.deleteErr = errors.New(`telego: deleteMessages: api: 400 "Bad Request: message can't be deleted for everyone"`)
	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/artworks/"+aw2ID+"?delete_telegram_messages=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 best-effort artwork delete even when telegram deletion fails, got %d: %v", resp.StatusCode, body)
	}
	delData := body["data"].(map[string]any)
	delTG, ok := delData["telegram"].(map[string]any)
	if !ok || delTG["deleted"] != false {
		t.Fatalf("expected telegram.deleted=false when telegram deletion failed, got %v", delData)
	}
	failedChats := delTG["failed_chats"].([]any)
	if len(failedChats) != 1 || int64(failedChats[0].(map[string]any)["chat_id"].(float64)) != -100777 || len(failedChats[0].(map[string]any)["message_ids"].([]any)) != 2 {
		t.Fatalf("expected failed_chats to preserve chat_id -100777 and 2 message_ids, got %v", delTG)
	}
	if len(delData["warnings"].([]any)) == 0 {
		t.Fatalf("expected warnings when telegram deletion failed, got %v", delData)
	}
	// Confirm the artwork itself was deleted from the DB.
	if _, err := suite.serv.GetArtworkByURL(ctx, url2); !errors.Is(err, errs.ErrRecordNotFound) {
		t.Fatalf("expected artwork to be deleted from DB despite telegram failure, got err=%v", err)
	}
	pub.deleteErr = nil

	// Also verify successful historical-channel deletion with Available()==false via force_undelete republish.
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/artworks/publish", map[string]any{"source_url": url2, "force_undelete": true, "skip_telegram": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("republish url2 failed: %d %v", resp.StatusCode, body)
	}
	aw2ID = body["data"].(map[string]any)["artwork"].(map[string]any)["id"].(string)
	aw2Ent, err = suite.serv.GetArtworkByURL(ctx, url2)
	if err != nil {
		t.Fatal(err)
	}
	for i, pic := range aw2Ent.Pictures {
		info := pic.TelegramInfo.Data()
		info.SetMessage(-100777, 710+i, "old_mg2")
		if err := suite.serv.UpdatePictureTelegramInfo(ctx, pic.ID, &info); err != nil {
			t.Fatal(err)
		}
	}
	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/artworks/"+aw2ID+"?delete_telegram_messages=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting artwork with historical channel messages, got %d: %v", resp.StatusCode, body)
	}
	delData = body["data"].(map[string]any)
	delTG, ok = delData["telegram"].(map[string]any)
	delChats := delTG["chats"].([]any)
	if !ok || delTG["deleted"] != true || len(delChats) != 1 || int64(delChats[0].(map[string]any)["chat_id"].(float64)) != -100777 || len(delChats[0].(map[string]any)["deleted_message_ids"].([]any)) != 2 {
		t.Fatalf("expected telegram.deleted=true on historical chat -100777 with 2 message ids, got %v", delData)
	}
	pub.available = nil

	// 4. DELETE /api/v1/admin/artworks/:id/pictures/:picture_id?delete_telegram_messages=true:
	// deleting first picture deletes its Telegram message and refreshes caption on remaining picture.
	url3 := "https://pixiv.test/artworks/9003"
	suite.fetcher.artworks[url3] = &dto.FetchedArtwork{
		Title:      "Sync Delete Picture",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url3,
		Artist:     &dto.FetchedArtist{Name: "DelArtist", UID: "da1"},
		Pictures: []*dto.FetchedPicture{
			{Index: 0, Width: 48, Height: 48, Original: suite.imgSrv.URL + "/a.png"},
			{Index: 1, Width: 48, Height: 48, Original: suite.imgSrv.URL + "/a.png"},
		},
	}
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/artworks/publish", map[string]any{"source_url": url3})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish url3 failed: %d %v", resp.StatusCode, body)
	}
	aw3 := body["data"].(map[string]any)["artwork"].(map[string]any)
	aw3ID := aw3["id"].(string)
	pics := aw3["pictures"].([]any)
	pic0ID := pics[0].(map[string]any)["id"].(string)

	refreshBefore := pub.refreshCalls
	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/artworks/"+aw3ID+"/pictures/"+pic0ID+"?delete_telegram_messages=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting picture with telegram message, got %d: %v", resp.StatusCode, body)
	}
	picDelData := body["data"].(map[string]any)
	picTG, ok := picDelData["telegram"].(map[string]any)
	picChats := picTG["chats"].([]any)
	if !ok || picTG["deleted"] != true || len(picChats) != 1 || len(picChats[0].(map[string]any)["deleted_message_ids"].([]any)) != 1 {
		t.Fatalf("expected telegram.deleted=true with 1 message id, got %v", picDelData)
	}
	if picDelData["artwork_deleted"] != false {
		t.Fatalf("expected artwork_deleted=false when remaining picture exists, got %v", picDelData)
	}
	if pub.refreshCalls <= refreshBefore {
		t.Fatalf("expected RefreshCaptionInChat to be triggered after deleting first picture from channel")
	}
	// Deleting the last remaining picture marks artwork_deleted=true, and Telegram failure does not block it.
	pic1ID := pics[1].(map[string]any)["id"].(string)
	pub.deleteErr = errors.New(`telego: deleteMessages: api: 400 "Bad Request: message can't be deleted for everyone"`)
	resp, body = doJSON(http.MethodDelete, "/api/v1/admin/artworks/"+aw3ID+"/pictures/"+pic1ID+"?delete_telegram_messages=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting last picture even when telegram delete fails, got %d: %v", resp.StatusCode, body)
	}
	lastPicData := body["data"].(map[string]any)
	if lastPicData["artwork_deleted"] != true {
		t.Fatalf("expected artwork_deleted=true when deleting last picture, got %v", body)
	}
	lastPicTG := lastPicData["telegram"].(map[string]any)
	if lastPicTG["deleted"] != false || len(lastPicTG["failed_chats"].([]any)) != 1 || len(lastPicData["warnings"].([]any)) == 0 {
		t.Fatalf("expected failed_chats + warnings on best-effort last picture delete, got %v", lastPicData)
	}
	pub.deleteErr = nil
}

func makeMinimalMP4Bytes() []byte {
	// Minimal ISO BMFF ftyp box recognized as video/mp4 by mimetype.DetectReader.
	return []byte{
		0x00, 0x00, 0x00, 0x18, // box size = 24
		'f', 't', 'y', 'p',
		'i', 's', 'o', 'm', // major brand
		0x00, 0x00, 0x02, 0x00, // minor version
		'i', 's', 'o', 'm', // compatible brand 1
		'm', 'p', '4', '1', // compatible brand 2
	}
}

func TestAdminAPI_ManualUploadAndImportFlow(t *testing.T) {
	suite := newRestTestSuite(t, runtimecfg.RestConfig{
		Enable:    true,
		Addr:      "127.0.0.1:8080",
		AdminAddr: "127.0.0.1:8081",
	}, true)
	ctx := context.Background()
	if _, err := suite.serv.CreateApiKey(ctx, "key_post", []shared.Permission{shared.PermissionFetchArtwork, shared.PermissionPostArtwork}, "importer"); err != nil {
		t.Fatal(err)
	}

	adminApp := suite.restApp.AdminApp()
	doJSON := func(method, path string, payload any) (*http.Response, map[string]any) {
		var bodyReader io.Reader
		if payload != nil {
			raw, _ := json.Marshal(payload)
			bodyReader = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, bodyReader)
		req.Header.Set("X-API-KEY", "key_post")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := adminApp.Test(req)
		if err != nil {
			t.Fatalf("request %s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}
	uploadFile := func(filename string, content []byte) (*http.Response, map[string]any) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		fw, err := w.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(content)
		_ = w.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/uploads", &buf)
		req.Header.Set("X-API-KEY", "key_post")
		req.Header.Set("Content-Type", w.FormDataContentType())
		resp, err := adminApp.Test(req)
		if err != nil {
			t.Fatalf("upload %s failed: %v", filename, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}

	// 1. Upload validation: reject non-media files, accept PNG image and MP4 video, support delete.
	resp, _ := uploadFile("bad.txt", []byte("not a valid image or video"))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported file type, got %d", resp.StatusCode)
	}

	png1 := makePNGBytes(t, 64, 48, 11)
	png2 := makePNGBytes(t, 50, 50, 77)
	mp4Bytes := makeMinimalMP4Bytes()

	resp, body := uploadFile("discard.png", png1)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 uploading discard.png, got %d: %v", resp.StatusCode, body)
	}
	discardID := body["data"].(map[string]any)["upload_id"].(string)
	resp, _ = doJSON(http.MethodDelete, "/api/v1/admin/uploads/"+discardID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting staged upload, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(http.MethodDelete, "/api/v1/admin/uploads/"+discardID, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 deleting already-deleted staged upload, got %d", resp.StatusCode)
	}

	// 2. Two-stage Fanbox import (image + video), auto-inferred source_type="fanbox", staged dedup, dry_run, then publish.
	resp, body = uploadFile("page0.png", png1)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload page0.png failed: %d %v", resp.StatusCode, body)
	}
	imgData := body["data"].(map[string]any)
	imgUploadID := imgData["upload_id"].(string)
	if imgData["kind"] != "image" || int(imgData["width"].(float64)) != 64 || int(imgData["height"].(float64)) != 48 {
		t.Fatalf("unexpected staged image metadata: %v", imgData)
	}

	resp, body = uploadFile("clip.mp4", mp4Bytes)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload clip.mp4 failed: %d %v", resp.StatusCode, body)
	}
	vidData := body["data"].(map[string]any)
	vidUploadID := vidData["upload_id"].(string)
	if vidData["kind"] != "video" || vidData["mime_type"] != "video/mp4" {
		t.Fatalf("unexpected staged video metadata: %v", vidData)
	}

	// Staged dedup endpoint works with mixed image + video upload_ids.
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/artworks/dedup", map[string]any{
		"upload_ids": []string{imgUploadID, vidUploadID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on staged upload dedup, got %d: %v", resp.StatusCode, body)
	}
	if len(body["data"].(map[string]any)["results"].([]any)) != 2 {
		t.Fatalf("expected 2 dedup result entries, got %v", body)
	}

	fanboxURL := "https://creator.fanbox.cc/posts/123456"
	// Dry-run reports explicit would_conflict=false and does not consume upload_ids.
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/artworks/import", map[string]any{
		"source_url": fanboxURL,
		"title":      "Fanbox Paid Set",
		"r18":        true,
		"tags":       []string{"fanbox", "#original"},
		"artist":     map[string]any{"name": "CreatorA", "username": "creator"},
		"upload_ids": []string{imgUploadID, vidUploadID},
		"dry_run":    true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on import dry_run, got %d: %v", resp.StatusCode, body)
	}
	dryData := body["data"].(map[string]any)
	if wc, ok := dryData["would_conflict"]; !ok || wc != false {
		t.Fatalf("expected explicit would_conflict=false on import dry_run, got %v", dryData)
	}

	// Real two-stage import succeeds, stores image & video, posts to Telegram, and consumes upload_ids.
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/artworks/import", map[string]any{
		"source_url": fanboxURL,
		"title":      "Fanbox Paid Set",
		"r18":        true,
		"tags":       []string{"fanbox", "#original"},
		"artist":     map[string]any{"name": "CreatorA", "username": "creator"},
		"upload_ids": []string{imgUploadID, vidUploadID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on fanbox import, got %d: %v", resp.StatusCode, body)
	}
	impData := body["data"].(map[string]any)
	awMap := impData["artwork"].(map[string]any)
	if awMap["source_type"] != "fanbox" || awMap["source_url"] != fanboxURL || awMap["r18"] != true {
		t.Fatalf("unexpected imported fanbox artwork: %v", awMap)
	}
	tgMap := impData["telegram"].(map[string]any)
	if tgMap["posted"] != true || len(tgMap["messages"].([]any)) != 2 {
		t.Fatalf("expected 2 telegram messages (1 photo + 1 video), got %v", tgMap)
	}
	// Verify DB entity has both picture and video persisted with storage details.
	savedFanbox, err := suite.serv.GetArtworkByURL(ctx, fanboxURL)
	if err != nil {
		t.Fatalf("failed to load imported fanbox artwork from DB: %v", err)
	}
	if len(savedFanbox.Pictures) != 1 || len(savedFanbox.Videos) != 1 || savedFanbox.Videos[0].OriginalStorage.Data().Path == "" {
		t.Fatalf("expected 1 picture and 1 stored video in DB, got pics=%d videos=%d", len(savedFanbox.Pictures), len(savedFanbox.Videos))
	}
	existingArtistID := savedFanbox.ArtistID.Hex()
	// Consumed upload_id is gone (404).
	resp, _ = doJSON(http.MethodDelete, "/api/v1/admin/uploads/"+imgUploadID, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected consumed upload_id to return 404, got %d", resp.StatusCode)
	}

	// Duplicate source_url import returns 409 already_exists.
	resp, body = uploadFile("dup.png", png2)
	dupUploadID := body["data"].(map[string]any)["upload_id"].(string)
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/artworks/import", map[string]any{
		"source_url": fanboxURL,
		"upload_ids": []string{dupUploadID},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate fanbox source_url, got %d: %v", resp.StatusCode, body)
	}

	// 3. Single-step multipart import with NO source_url and NO artist -> Unknown artist + manyacg://manual/<id>.
	doMultipartImport := func(metaJSON string, files map[string][]byte) (*http.Response, map[string]any) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		if metaJSON != "" {
			_ = w.WriteField("metadata", metaJSON)
		}
		for name, content := range files {
			fw, err := w.CreateFormFile("files", name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = fw.Write(content)
		}
		_ = w.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/artworks/import", &buf)
		req.Header.Set("X-API-KEY", "key_post")
		req.Header.Set("Content-Type", w.FormDataContentType())
		resp, err := adminApp.Test(req)
		if err != nil {
			t.Fatalf("multipart import failed: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}

	resp, body = doMultipartImport("", map[string][]byte{"mystery1.png": png1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on sourceless/artistless multipart import, got %d: %v", resp.StatusCode, body)
	}
	m1 := body["data"].(map[string]any)["artwork"].(map[string]any)
	if !strings.HasPrefix(m1["source_url"].(string), "manyacg://manual/") || m1["source_type"] != "manual" || m1["title"] != "Untitled" {
		t.Fatalf("unexpected manual artwork metadata: %v", m1)
	}
	m1Artist := m1["artist"].(map[string]any)
	if m1Artist["name"] != "Unknown" || m1Artist["uid"] != "unknown" {
		t.Fatalf("expected Unknown artist fallback, got %v", m1Artist)
	}

	// Second artistless import reuses the exact same Unknown artist record.
	resp, body = doMultipartImport(`{"title":"Second Mystery","skip_telegram":true}`, map[string][]byte{"mystery2.png": png2})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on second artistless multipart import, got %d: %v", resp.StatusCode, body)
	}
	m2Artist := body["data"].(map[string]any)["artwork"].(map[string]any)["artist"].(map[string]any)
	if m2Artist["id"] != m1Artist["id"] {
		t.Fatalf("expected both artistless imports to share one Unknown artist, got %v vs %v", m1Artist["id"], m2Artist["id"])
	}

	// 4. Async import reusing an existing artist_id (via dupUploadID that was preserved after the 409 above).
	resp, body = doJSON(http.MethodPost, "/api/v1/admin/artworks/import", map[string]any{
		"source_url": "https://fantia.jp/posts/99999",
		"title":      "Fantia Async Set",
		"artist_id":  existingArtistID,
		"upload_ids": []string{dupUploadID},
		"async":      true,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 on async import, got %d: %v", resp.StatusCode, body)
	}
	jobID := body["data"].(map[string]any)["job_id"].(string)
	suite.jobMgr.Wait(5 * time.Second)

	resp, body = doJSON(http.MethodGet, "/api/v1/admin/artworks/publish/jobs/"+jobID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 polling async import job, got %d: %v", resp.StatusCode, body)
	}
	jobData := body["data"].(map[string]any)
	if jobData["status"] != string(service.PublishJobStatusSucceeded) || jobData["stage"] != string(service.PublishStageCompleted) || jobData["artwork_id"] == "" {
		t.Fatalf("expected succeeded/completed async import job, got %v", jobData)
	}
	savedFantia, err := suite.serv.GetArtworkByURL(ctx, "https://fantia.jp/posts/99999")
	if err != nil {
		t.Fatalf("failed to load async imported fantia artwork: %v", err)
	}
	if savedFantia.SourceType != shared.SourceTypeFantia || savedFantia.ArtistID.Hex() != existingArtistID {
		t.Fatalf("expected fantia source_type and reused artist_id %s, got type=%s artist_id=%s", existingArtistID, savedFantia.SourceType, savedFantia.ArtistID.Hex())
	}

	// 5. Regression checks for Critical/High/Medium review findings:
	// 5a (H2): Reject embedded credentials and empty host; case-insensitive host dedup catches duplicate URL.
	resp, body = uploadFile("u_h2.png", png1)
	h2UploadID := body["data"].(map[string]any)["upload_id"].(string)
	resp, _ = doJSON(http.MethodPost, "/api/v1/admin/artworks/import", map[string]any{
		"source_url": "https://user:secret@creator.fanbox.cc/posts/777",
		"upload_ids": []string{h2UploadID},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on source_url with embedded credentials, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(http.MethodPost, "/api/v1/admin/artworks/import", map[string]any{
		"source_url": "HTTPS://CREATOR.FANBOX.CC/posts/123456",
		"upload_ids": []string{h2UploadID},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on case-differing duplicate source_url host, got %d", resp.StatusCode)
	}
	_, _ = doJSON(http.MethodDelete, "/api/v1/admin/uploads/"+h2UploadID, nil)

	// 5b (C1): Two artistless artworks importing identical image bytes get distinct storage paths; deleting A preserves B's file.
	resp, body = doMultipartImport(`{"title":"DupBytesA","skip_telegram":true,"dedup_policy":"ignore"}`, map[string][]byte{"same.png": png1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import DupBytesA failed: %d %v", resp.StatusCode, body)
	}
	dupAID := body["data"].(map[string]any)["artwork"].(map[string]any)["id"].(string)
	resp, body = doMultipartImport(`{"title":"DupBytesB","skip_telegram":true,"dedup_policy":"ignore"}`, map[string][]byte{"same.png": png1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import DupBytesB failed: %d %v", resp.StatusCode, body)
	}
	dupBURL := body["data"].(map[string]any)["artwork"].(map[string]any)["source_url"].(string)
	if _, err := suite.serv.CreateApiKey(ctx, "key_del", []shared.Permission{shared.PermissionDeleteArtwork}, "deleter"); err != nil {
		t.Fatal(err)
	}
	delAReq := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/artworks/"+dupAID, nil)
	delAReq.Header.Set("X-API-KEY", "key_del")
	delAResp, err := adminApp.Test(delAReq)
	if err != nil || delAResp.StatusCode != http.StatusOK {
		t.Fatalf("delete DupBytesA failed: status=%v err=%v", delAResp, err)
	}
	_ = delAResp.Body.Close()
	dupBEnt, err := suite.serv.GetArtworkByURL(ctx, dupBURL)
	if err != nil {
		t.Fatal(err)
	}
	if rc, err := suite.serv.StorageGetFile(ctx, *dupBEnt.Pictures[0].StorageInfo.Data().Original); err != nil {
		t.Fatalf("expected DupBytesB storage file to survive deletion of DupBytesA, got err=%v", err)
	} else {
		_ = rc.Close()
	}

	// 5c (H4): Deleting the sole picture of a mixed image+video artwork preserves the artwork and video.
	fanboxPicID := savedFanbox.Pictures[0].ID.Hex()
	delPicReq := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/artworks/"+savedFanbox.ID.Hex()+"/pictures/"+fanboxPicID, nil)
	delPicReq.Header.Set("X-API-KEY", "key_del")
	delPicResp, err := adminApp.Test(delPicReq)
	if err != nil {
		t.Fatal(err)
	}
	var delPicBody map[string]any
	_ = json.NewDecoder(delPicResp.Body).Decode(&delPicBody)
	_ = delPicResp.Body.Close()
	if delPicResp.StatusCode != http.StatusOK || delPicBody["data"].(map[string]any)["artwork_deleted"] != false {
		t.Fatalf("expected mixed-media artwork to survive deletion of its only picture, got status=%d body=%v", delPicResp.StatusCode, delPicBody)
	}

	// 5d (C2): Public GET /api/v1/artwork/:id does not panic on video-only artwork.
	pubGetReq := httptest.NewRequest(http.MethodGet, "/api/v1/artwork/"+savedFanbox.ID.Hex(), nil)
	pubGetResp, err := suite.restApp.MainApp().Test(pubGetReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = pubGetResp.Body.Close()
	if pubGetResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on public GET /api/v1/artwork/:id for video-only artwork, got %d", pubGetResp.StatusCode)
	}

	// 5e (M5): post_artwork-only key can call /dedup with upload_ids (200) but not with source_url (403).
	if _, err := suite.serv.CreateApiKey(ctx, "key_post_only_dedup", []shared.Permission{shared.PermissionPostArtwork}, "post-only"); err != nil {
		t.Fatal(err)
	}
	resp, body = uploadFile("perm_dedup.png", png2)
	permUploadID := body["data"].(map[string]any)["upload_id"].(string)
	rawDedup, _ := json.Marshal(map[string]any{"upload_ids": []string{permUploadID}})
	dedupReq := httptest.NewRequest(http.MethodPost, "/api/v1/admin/artworks/dedup", bytes.NewReader(rawDedup))
	dedupReq.Header.Set("X-API-KEY", "key_post_only_dedup")
	dedupReq.Header.Set("Content-Type", "application/json")
	dedupResp, err := adminApp.Test(dedupReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = dedupResp.Body.Close()
	if dedupResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for post_artwork-only key calling /dedup with upload_ids, got %d", dedupResp.StatusCode)
	}
	rawURLDedup, _ := json.Marshal(map[string]any{"source_url": "https://pixiv.test/artworks/1"})
	urlDedupReq := httptest.NewRequest(http.MethodPost, "/api/v1/admin/artworks/dedup", bytes.NewReader(rawURLDedup))
	urlDedupReq.Header.Set("X-API-KEY", "key_post_only_dedup")
	urlDedupReq.Header.Set("Content-Type", "application/json")
	urlDedupResp, err := adminApp.Test(urlDedupReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = urlDedupResp.Body.Close()
	if urlDedupResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for post_artwork-only key calling /dedup with source_url, got %d", urlDedupResp.StatusCode)
	}
	_, _ = doJSON(http.MethodDelete, "/api/v1/admin/uploads/"+permUploadID, nil)
}
