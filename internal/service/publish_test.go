package service_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/database"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/infra/source"
	"github.com/krau/ManyACG/internal/infra/storage"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var publishTestCache string

func TestMain(m *testing.M) {
	if os.Getenv("MANYACG_PICTURE_RECOVERY_TEST") == "1" {
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "manyacg-publish-test-*")
	if err != nil {
		panic(err)
	}
	publishTestCache = filepath.Join(dir, "cache")
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(fmt.Sprintf("[storage]\ncache_dir = %q\n", publishTestCache)), 0o600); err != nil {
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

type stubNamer struct{}

func (stubNamer) MatchesSourceURL(text string) (string, bool) {
	for tok := range strings.FieldsSeq(text) {
		if strings.HasPrefix(tok, "https://pixiv.test/artworks/") {
			return tok, true
		}
	}
	return "", false
}

func (stubNamer) PrettyFileName(_ shared.ArtworkLike, pic shared.PictureLike) string {
	return fmt.Sprintf("pic_%d.png", pic.GetIndex())
}

type stubFetcher struct {
	mu       sync.Mutex
	artworks map[string]*dto.FetchedArtwork
}

func (f *stubFetcher) GetArtworkInfo(_ context.Context, sourceURL string) (*dto.FetchedArtwork, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	aw, ok := f.artworks[sourceURL]
	if !ok {
		return nil, errs.ErrRecordNotFound
	}
	return aw, nil
}

type stubStorage struct {
	dir string
}

func (s *stubStorage) Init(context.Context) error { return nil }

func (s *stubStorage) Save(_ context.Context, r io.Reader, relPath string) (*shared.StorageDetail, error) {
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
	return &shared.StorageDetail{
		Type: shared.StorageTypeLocal,
		Path: relPath,
		Mime: "image/png",
	}, nil
}

func (s *stubStorage) GetFile(_ context.Context, detail shared.StorageDetail) (io.ReadCloser, error) {
	full := filepath.Join(s.dir, filepath.FromSlash(detail.Path))
	return os.Open(full)
}

func (s *stubStorage) Delete(_ context.Context, detail shared.StorageDetail) error {
	full := filepath.Join(s.dir, filepath.FromSlash(detail.Path))
	err := os.Remove(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

type stubChannelPublisher struct {
	available      bool
	channelID      int64
	botID          int64
	publishCalls   atomic.Int32
	recaptionCalls atomic.Int32
	failPublish    atomic.Bool
	nextMsgID      atomic.Int32

	mu             sync.Mutex
	publishStarted chan struct{}
	publishRelease chan struct{}
}

func (p *stubChannelPublisher) setGate(started, release chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.publishStarted = started
	p.publishRelease = release
}

func (p *stubChannelPublisher) Available() bool  { return p.available }
func (p *stubChannelPublisher) ChannelID() int64 { return p.channelID }
func (p *stubChannelPublisher) BotID() int64     { return p.botID }
func (p *stubChannelPublisher) ChannelMessageURL(messageID int) string {
	return fmt.Sprintf("https://t.me/testchan/%d", messageID)
}

func (p *stubChannelPublisher) PublishArtwork(ctx context.Context, artwork *entity.CachedArtworkData) ([]service.TelegramPublishedMedia, error) {
	p.publishCalls.Add(1)
	p.mu.Lock()
	started, release := p.publishStarted, p.publishRelease
	p.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if p.failPublish.Load() {
		return nil, errors.New("simulated telegram failure")
	}
	metas := make([]service.TelegramPublishedMedia, 0, len(artwork.Pictures))
	for i := range artwork.Pictures {
		msgID := int(p.nextMsgID.Add(1))
		metas = append(metas, service.TelegramPublishedMedia{
			MediaType:    service.PublishedMediaTypePhoto,
			Index:        i,
			ChatID:       p.channelID,
			MessageID:    msgID,
			MediaGroupID: "mg1",
			FileID:       fmt.Sprintf("file_%d", msgID),
			MessageURL:   p.ChannelMessageURL(msgID),
		})
	}
	return metas, nil
}

func (p *stubChannelPublisher) RefreshCaption(context.Context, *entity.Artwork) error {
	p.recaptionCalls.Add(1)
	return nil
}

func (p *stubChannelPublisher) RefreshCaptionInChat(context.Context, int64, *entity.Artwork) error {
	p.recaptionCalls.Add(1)
	return nil
}

func (p *stubChannelPublisher) SendToChat(_ context.Context, chatID int64, artwork shared.ArtworkLike) ([]service.TelegramPublishedMedia, error) {
	msgID := int(p.nextMsgID.Add(1))
	return []service.TelegramPublishedMedia{{
		MediaType: service.PublishedMediaTypePhoto,
		Index:     0,
		ChatID:    chatID,
		MessageID: msgID,
		FileID:    fmt.Sprintf("file_%d", msgID),
	}}, nil
}

func (p *stubChannelPublisher) DeleteMessages(context.Context, int64, []int) error {
	return nil
}

func makeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			r := uint8((int(c.R) + x*7) % 256)
			g := uint8((int(c.G) + y*11) % 256)
			b := uint8((int(c.B) + (x^y)*5) % 256)
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type testPublishEnv struct {
	serv    *service.Service
	db      *database.DB
	kv      kvstor.KVStore
	fetcher *stubFetcher
	pub     *stubChannelPublisher
	imgSrv  *httptest.Server
}

func newTestPublishEnv(t *testing.T) *testPublishEnv {
	t.Helper()
	dir := t.TempDir()
	storDir := filepath.Join(dir, "storage")

	gdb, err := gorm.Open(gormlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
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
		&entity.Artist{},
		&entity.Tag{},
		&entity.TagAlias{},
		&entity.Artwork{},
		&entity.Picture{},
		&entity.Video{},
		&entity.UgoiraMeta{},
		&entity.CachedArtwork{},
		&entity.DeletedRecord{},
		&entity.ApiKey{},
		&entity.PictureVisionResult{},
	); err != nil {
		t.Fatal(err)
	}
	db := database.NewFromGorm(gdb)

	kv, err := kvstor.Open(runtimecfg.KVDBConfig{
		Type:           "bbolt",
		Path:           filepath.Join(dir, "kv.bbolt"),
		Bucket:         "manyacg",
		TTLBucket:      "manyacg_ttl",
		TTLBatchLimit:  100,
		TTLSweepPeriod: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kv.Close() })

	imgA := makeTestPNG(t, 64, 64, color.RGBA{R: 200, G: 50, B: 80, A: 255})
	imgB := makeTestPNG(t, 64, 64, color.RGBA{R: 40, G: 220, B: 100, A: 255})
	imgPromo := makeTestPNG(t, 40, 140, color.RGBA{R: 10, G: 10, B: 240, A: 255})

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		switch r.URL.Path {
		case "/a.png", "/dup_a.png":
			_, _ = w.Write(imgA)
		case "/b.png":
			_, _ = w.Write(imgB)
		case "/promo.png":
			_, _ = w.Write(imgPromo)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(imgSrv.Close)

	fetcher := &stubFetcher{artworks: make(map[string]*dto.FetchedArtwork)}
	pub := &stubChannelPublisher{available: true, channelID: -100123456, botID: 999}
	stors := map[shared.StorageType]storage.Storage{
		shared.StorageTypeLocal: &stubStorage{dir: storDir},
	}
	namers := map[shared.SourceType]source.ArtworkNamer{
		shared.SourceTypePixiv: stubNamer{},
	}
	serv := service.NewService(
		db,
		nil,
		nil,
		stors,
		namers,
		runtimecfg.StorageConfig{
			OriginalType: string(shared.StorageTypeLocal),
			CacheDir:     publishTestCache,
		},
		service.WithArtworkFetcher(fetcher),
		service.WithChannelPublisher(pub),
	)

	return &testPublishEnv{
		serv:    serv,
		db:      db,
		kv:      kv,
		fetcher: fetcher,
		pub:     pub,
		imgSrv:  imgSrv,
	}
}

func TestPublishArtwork_SelectionOverridesAndPreservesCache(t *testing.T) {
	env := newTestPublishEnv(t)
	ctx := context.Background()
	url := "https://pixiv.test/artworks/1001"
	env.fetcher.artworks[url] = &dto.FetchedArtwork{
		Title:       "Original Title",
		Description: "Orig Desc",
		SourceType:  shared.SourceTypePixiv,
		SourceURL:   url,
		R18:         false,
		Tags:        []string{"tag1", "dropme"},
		Artist:      &dto.FetchedArtist{Name: "ArtistA", UID: "a1", Username: "artista"},
		Pictures: []*dto.FetchedPicture{
			{Index: 0, Width: 64, Height: 64, Original: env.imgSrv.URL + "/a.png", Thumbnail: env.imgSrv.URL + "/a.png"},
			{Index: 1, Width: 64, Height: 64, Original: env.imgSrv.URL + "/b.png", Thumbnail: env.imgSrv.URL + "/b.png"},
			{Index: 2, Width: 40, Height: 140, Original: env.imgSrv.URL + "/promo.png", Thumbnail: env.imgSrv.URL + "/promo.png"},
		},
	}

	customTitle := "Custom Title"
	r18True := true
	res, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{
		SourceURL:        url,
		AutoExcludePromo: true,
		Title:            &customTitle,
		R18:              &r18True,
		AddTags:          []string{"added_tag"},
		RemoveTags:       []string{"dropme"},
		SkipTelegram:     false,
	})
	if err != nil {
		t.Fatalf("PublishArtwork failed: %v", err)
	}
	if res.SelectedCount != 2 || res.TotalCount != 3 {
		t.Fatalf("selected=%d total=%d, want 2/3", res.SelectedCount, res.TotalCount)
	}
	if res.Telegram == nil || !res.Telegram.Posted || env.pub.publishCalls.Load() != 1 || env.pub.recaptionCalls.Load() != 1 {
		t.Fatalf("unexpected telegram calls: tg=%+v pub=%d recaption=%d", res.Telegram, env.pub.publishCalls.Load(), env.pub.recaptionCalls.Load())
	}
	if res.Artwork.Title != "Custom Title" || !res.Artwork.R18 {
		t.Fatalf("overrides not applied: title=%q r18=%v", res.Artwork.Title, res.Artwork.R18)
	}
	if len(res.Artwork.Pictures) != 2 {
		t.Fatalf("expected 2 saved pictures, got %d", len(res.Artwork.Pictures))
	}

	cached, err := env.serv.GetCachedArtworkByURL(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if len(cached.Artwork.Data().Pictures) != 3 {
		t.Fatalf("cached artwork pictures were clobbered: got %d, want 3", len(cached.Artwork.Data().Pictures))
	}
	if cached.Status != shared.ArtworkStatusPosted {
		t.Fatalf("cached status = %q, want posted", cached.Status)
	}
}

func TestPublishArtwork_DeterministicConcurrentClaimRollbackAndDeleteGuard(t *testing.T) {
	env := newTestPublishEnv(t)
	ctx := context.Background()
	url := "https://pixiv.test/artworks/1002"
	env.fetcher.artworks[url] = &dto.FetchedArtwork{
		Title:      "Race Test",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url,
		Artist:     &dto.FetchedArtist{Name: "ArtistB", UID: "b1"},
		Pictures: []*dto.FetchedPicture{
			{Index: 0, Width: 64, Height: 64, Original: env.imgSrv.URL + "/a.png"},
		},
	}

	if _, err := env.serv.GetOrFetchCachedArtwork(ctx, url); err != nil {
		t.Fatal(err)
	}

	// Failure rollback: channel error rolls back posting -> cached.
	env.pub.failPublish.Store(true)
	if _, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{SourceURL: url}); err == nil {
		t.Fatal("expected publish error when channel fails")
	}
	cached, err := env.serv.GetCachedArtworkByURL(ctx, url)
	if err != nil || cached.Status != shared.ArtworkStatusCached {
		t.Fatalf("status after failure = %v (err=%v), want cached", cached, err)
	}

	// Deterministic gate: hold first publish inside PublishArtwork (status=posting).
	env.pub.failPublish.Store(false)
	env.pub.publishCalls.Store(0)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	env.pub.setGate(started, release)
	defer env.pub.setGate(nil, nil)

	firstDone := make(chan error, 1)
	go func() {
		_, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{SourceURL: url})
		firstDone <- err
	}()
	<-started

	// While posting: DeleteCachedArtworkByURL MUST refuse deletion (ErrArtworkPosting).
	if err := env.serv.DeleteCachedArtworkByURL(ctx, url); !errors.Is(err, errs.ErrArtworkPosting) {
		t.Fatalf("expected ErrArtworkPosting deleting in-flight cache, got %v", err)
	}
	// While posting: a second PublishArtwork MUST fail immediately with ErrArtworkPosting.
	if _, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{SourceURL: url}); !errors.Is(err, errs.ErrArtworkPosting) {
		t.Fatalf("expected ErrArtworkPosting for concurrent publish, got %v", err)
	}

	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first publish failed: %v", err)
	}
	if env.pub.publishCalls.Load() != 1 {
		t.Fatalf("channel PublishArtwork called %d times, want 1", env.pub.publishCalls.Load())
	}
}

func TestPublishArtwork_ChannelIdempotencyFingerprintAndDeleteRotation(t *testing.T) {
	env := newTestPublishEnv(t)
	ctx := context.Background()
	url := "https://pixiv.test/artworks/1003"
	env.fetcher.artworks[url] = &dto.FetchedArtwork{
		Title:      "Idempotency Fingerprint",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url,
		Artist:     &dto.FetchedArtist{Name: "ArtistC", UID: "c1"},
		Pictures: []*dto.FetchedPicture{
			{Index: 0, Width: 64, Height: 64, Original: env.imgSrv.URL + "/a.png"},
			{Index: 1, Width: 64, Height: 64, Original: env.imgSrv.URL + "/b.png"},
		},
	}

	// Publish once, then delete via DeleteArtworkByID (same path Telegram /delete uses).
	res1, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{SourceURL: url})
	if err != nil {
		t.Fatalf("initial publish failed: %v", err)
	}
	origID := res1.Artwork.ID
	if err := env.serv.DeleteArtworkByID(ctx, origID); err != nil {
		t.Fatalf("DeleteArtworkByID failed: %v", err)
	}

	// ForceUndelete failure (channel error) MUST NOT erase DeletedRecord!
	env.pub.failPublish.Store(true)
	if _, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{
		SourceURL:     url,
		ForceUndelete: true,
	}); err == nil {
		t.Fatal("expected failure when channel fails")
	}
	if !env.serv.CheckDeletedByURL(ctx, url) {
		t.Fatal("DeletedRecord was lost after failed ForceUndelete publish")
	}

	// Republishing now succeeds, MUST post fresh to channel (old MessageIDs cleared on delete)
	// AND MUST get a rotated Artwork ID (different from origID).
	env.pub.failPublish.Store(false)
	env.pub.publishCalls.Store(0)
	res2, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{
		SourceURL:     url,
		ForceUndelete: true,
	})
	if err != nil {
		t.Fatalf("republish failed: %v", err)
	}
	if env.pub.publishCalls.Load() != 1 {
		t.Fatalf("expected fresh channel publish after delete, got %d calls", env.pub.publishCalls.Load())
	}
	if res2.Artwork.ID == origID {
		t.Fatalf("expected rotated artwork ID after delete+republish, got identical %s", origID.Hex())
	}
	if env.serv.CheckDeletedByURL(ctx, url) {
		t.Fatal("DeletedRecord should be cleared after successful ForceUndelete")
	}

	// Verify channel fingerprint reuse path: simulate a retry where channel messages + matching
	// fingerprint were already persisted in CachedArtwork before DB creation succeeded.
	cachedEnt, err := env.serv.GetCachedArtworkByURL(ctx, url)
	if err != nil {
		t.Fatalf("GetCachedArtworkByURL failed: %v", err)
	}
	if err := env.db.DeleteArtworkByID(ctx, res2.Artwork.ID); err != nil {
		t.Fatalf("raw DB delete artwork failed: %v", err)
	}
	// Reset status to cached WITHOUT clearing TelegramInfo/ChannelPublishFingerprint (simulating crash after channel send).
	if err := env.serv.UpdateCachedArtworkStatusByURL(ctx, url, shared.ArtworkStatusCached); err != nil {
		t.Fatalf("reset status to cached failed: %v", err)
	}
	if cachedEnt.Artwork.Data().ChannelPublishFingerprint == "" {
		t.Fatal("expected ChannelPublishFingerprint to be persisted after channel publish")
	}
	env.pub.publishCalls.Store(0)
	res3, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{SourceURL: url})
	if err != nil {
		t.Fatalf("fingerprint reuse publish failed: %v", err)
	}
	if env.pub.publishCalls.Load() != 0 {
		t.Fatalf("expected 0 channel calls on fingerprint reuse, got %d", env.pub.publishCalls.Load())
	}
	if res3.Telegram == nil || !res3.Telegram.Posted || len(res3.Telegram.Messages) == 0 {
		t.Fatalf("expected reused telegram messages, got %+v", res3)
	}

	// Verify M2: TryMarkPostingFrom(posted) MUST NOT claim when artwork row exists in DB.
	claimed, err := env.db.TryMarkPostingFrom(ctx, url, shared.ArtworkStatusPosted)
	if err != nil {
		t.Fatalf("TryMarkPostingFrom error: %v", err)
	}
	if claimed {
		t.Fatal("TryMarkPostingFrom(posted) must not claim when artwork row exists in DB")
	}
}

func TestPublishArtwork_DedupRejectDryRunAndOriginalIndex(t *testing.T) {
	env := newTestPublishEnv(t)
	ctx := context.Background()
	url1 := "https://pixiv.test/artworks/2001"
	url2 := "https://pixiv.test/artworks/2002"
	env.fetcher.artworks[url1] = &dto.FetchedArtwork{
		Title:      "First Artwork",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url1,
		Artist:     &dto.FetchedArtist{Name: "Artist1", UID: "u1"},
		Pictures:   []*dto.FetchedPicture{{Index: 0, Width: 64, Height: 64, Original: env.imgSrv.URL + "/a.png"}},
	}
	env.fetcher.artworks[url2] = &dto.FetchedArtwork{
		Title:      "Duplicate At Index 1",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url2,
		Artist:     &dto.FetchedArtist{Name: "Artist2", UID: "u2"},
		Pictures: []*dto.FetchedPicture{
			{Index: 0, Width: 64, Height: 64, Original: env.imgSrv.URL + "/b.png"},
			{Index: 1, Width: 64, Height: 64, Original: env.imgSrv.URL + "/dup_a.png"},
		},
	}

	// Headless publish (SkipTelegram=true) when Telegram publisher is nil.
	env.serv.SetChannelPublisher(nil)
	if _, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{SourceURL: url1}); !errors.Is(err, errs.ErrChannelUnavailable) {
		t.Fatalf("expected ErrChannelUnavailable, got %v", err)
	}
	if _, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{SourceURL: url1, SkipTelegram: true}); err != nil {
		t.Fatalf("headless publish failed: %v", err)
	}

	// Dry-run on an already-posted artwork returns preview + would_conflict=true instead of aborting.
	dryPosted, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{
		SourceURL:    url1,
		SkipTelegram: true,
		DryRun:       true,
	})
	if err != nil {
		t.Fatalf("dry-run on already-posted artwork should not error, got %v", err)
	}
	if !dryPosted.DryRun || dryPosted.PublishStatus != "posted" || !dryPosted.WouldConflict || dryPosted.ConflictCode != "already_exists" || dryPosted.ExistingArtworkID == "" {
		t.Fatalf("unexpected dry-run posted result: %+v", dryPosted)
	}
	if len(dryPosted.SelectedIndexes) != 1 || dryPosted.SelectedIndexes[0] != 0 {
		t.Fatalf("expected SelectedIndexes=[0], got %v", dryPosted.SelectedIndexes)
	}

	// Dry-run warn mode detects duplicate without creating DB artwork or claiming posting lock.
	dryWarn, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{
		SourceURL:             url2,
		ExcludePictureIndexes: []int{0},
		SkipTelegram:          true,
		DedupPolicy:           service.DedupPolicyWarn,
		DryRun:                true,
	})
	if err != nil {
		t.Fatalf("dry-run warn publish failed: %v", err)
	}
	if !dryWarn.DryRun || dryWarn.Artwork != nil || len(dryWarn.SimilarPictures) == 0 || dryWarn.WouldConflict {
		t.Fatalf("unexpected dry-run warn result: %+v", dryWarn)
	}
	if len(dryWarn.SelectedIndexes) != 1 || dryWarn.SelectedIndexes[0] != 1 {
		t.Fatalf("expected dry-run SelectedIndexes=[1], got %v", dryWarn.SelectedIndexes)
	}
	if dryWarn.SimilarPictures[0].SourcePictureIndex != 1 || dryWarn.SimilarPictures[0].PublishedPictureIndex != 0 {
		t.Fatalf("expected dry-run source_idx=1 published_idx=0, got %+v", dryWarn.SimilarPictures[0])
	}
	if _, getErr := env.serv.GetArtworkByURL(ctx, url2); !errors.Is(getErr, errs.ErrRecordNotFound) {
		t.Fatalf("dry-run should not persist artwork, got err=%v", getErr)
	}

	// Dry-run reject mode reports would_conflict=true + conflict_code=duplicate_rejected without aborting preview.
	dryReject, err := env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{
		SourceURL:             url2,
		ExcludePictureIndexes: []int{0},
		SkipTelegram:          true,
		DedupPolicy:           service.DedupPolicyReject,
		DryRun:                true,
	})
	if err != nil {
		t.Fatalf("dry-run reject should return preview result instead of error, got %v", err)
	}
	if !dryReject.WouldConflict || dryReject.ConflictCode != "duplicate_rejected" || len(dryReject.SimilarPictures) == 0 {
		t.Fatalf("unexpected dry-run reject result: %+v", dryReject)
	}

	// Non-dry-run: exclude index 0 so cached index 1 becomes published index 0; verify SourcePictureIndex == 1.
	_, err = env.serv.PublishArtwork(ctx, service.PublishArtworkRequest{
		SourceURL:             url2,
		ExcludePictureIndexes: []int{0},
		SkipTelegram:          true,
		DedupPolicy:           service.DedupPolicyReject,
	})
	var dupErr *service.DuplicateRejectError
	if !errors.As(err, &dupErr) || len(dupErr.Hits) == 0 {
		t.Fatalf("expected DuplicateRejectError, got %v", err)
	}
	if dupErr.Hits[0].SourcePictureIndex != 1 || dupErr.Hits[0].PublishedPictureIndex != 0 {
		t.Fatalf("expected source_idx=1 published_idx=0, got %+v", dupErr.Hits[0])
	}
}

func TestPublishJobManager_DeterministicDedupAndShutdown(t *testing.T) {
	env := newTestPublishEnv(t)
	ctx := context.Background()
	url := "https://pixiv.test/artworks/3001"
	env.fetcher.artworks[url] = &dto.FetchedArtwork{
		Title:      "Async Job",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url,
		Artist:     &dto.FetchedArtist{Name: "ArtistAsync", UID: "ua"},
		Pictures:   []*dto.FetchedPicture{{Index: 0, Width: 64, Height: 64, Original: env.imgSrv.URL + "/b.png"}},
	}

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	env.pub.setGate(started, release)
	defer env.pub.setGate(nil, nil)

	mgr := service.NewPublishJobManager(env.serv, env.kv)
	job1, dedup1, err := mgr.Submit(ctx, service.PublishArtworkRequest{SourceURL: url})
	if err != nil || dedup1 {
		t.Fatalf("first submit failed: dedup=%v err=%v", dedup1, err)
	}
	<-started

	job2, dedup2, err := mgr.Submit(ctx, service.PublishArtworkRequest{SourceURL: url})
	if err != nil || !dedup2 || job2.ID != job1.ID {
		t.Fatalf("expected deduplicated job %s, got %+v dedup=%v err=%v", job1.ID, job2, dedup2, err)
	}

	close(release)
	mgr.Wait(5 * time.Second)

	finalJob, err := mgr.Get(ctx, job1.ID)
	if err != nil {
		t.Fatalf("Get job failed: %v", err)
	}
	if finalJob.Status != service.PublishJobStatusSucceeded || finalJob.ArtworkID == "" || finalJob.Telegram == nil || !finalJob.Telegram.Posted {
		t.Fatalf("unexpected final job: %+v", finalJob)
	}
	if finalJob.Stage != service.PublishStageCompleted || finalJob.StageDetail != "" {
		t.Fatalf("expected completed stage with empty detail after success, got stage=%q detail=%q", finalJob.Stage, finalJob.StageDetail)
	}

	// Shutdown cancels new submissions cleanly.
	mgr.Shutdown(2 * time.Second)
	if _, _, err := mgr.Submit(ctx, service.PublishArtworkRequest{SourceURL: url}); err == nil {
		t.Fatal("expected Submit after Shutdown to fail")
	}
}

func TestPublishStageErrorSanitizationAndJobFailureDetails(t *testing.T) {
	redacted := service.SanitizeUpstreamError("publish failed", errors.New(`POST https://api.telegram.org/bot123456:ABC_secret-token/sendMediaGroup: 400 "Bad Request: chat not found"`))
	if strings.Contains(redacted, "ABC_secret-token") {
		t.Fatalf("expected bot token to be redacted, got %q", redacted)
	}
	if !strings.Contains(redacted, "chat not found") {
		t.Fatalf("expected upstream reason to be preserved, got %q", redacted)
	}

	env := newTestPublishEnv(t)
	ctx := context.Background()
	url := "https://pixiv.test/artworks/3002"
	env.fetcher.artworks[url] = &dto.FetchedArtwork{
		Title:      "Channel Fail Job",
		SourceType: shared.SourceTypePixiv,
		SourceURL:  url,
		Artist:     &dto.FetchedArtist{Name: "ArtistFail", UID: "uf"},
		Pictures:   []*dto.FetchedPicture{{Index: 0, Width: 64, Height: 64, Original: env.imgSrv.URL + "/a.png"}},
	}
	env.pub.failPublish.Store(true)

	mgr := service.NewPublishJobManager(env.serv, env.kv)
	defer mgr.Shutdown(2 * time.Second)

	job, _, err := mgr.Submit(ctx, service.PublishArtworkRequest{SourceURL: url})
	if err != nil {
		t.Fatalf("submit failed: %v", err)
	}
	mgr.Wait(5 * time.Second)

	got, err := mgr.Get(ctx, job.ID)
	if err != nil {
		t.Fatalf("get failed: %v", err)
	}
	if got.Status != service.PublishJobStatusFailed || got.ErrorCode != "telegram_publish_failed" || got.Stage != service.PublishStageTelegramPosting {
		t.Fatalf("expected telegram_publish_failed at telegram_posting stage, got %+v", got)
	}
	if !strings.Contains(got.Error, "simulated telegram failure") {
		t.Fatalf("expected actionable channel error in job.Error, got %q", got.Error)
	}
}
