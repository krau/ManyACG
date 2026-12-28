package service

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/imseek"
	"github.com/krau/ManyACG/internal/infra/storage"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/model/query"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
)

type stubImseekEngine struct {
	enabled  bool
	hits     []imseek.Hit
	err      error
	lastOpts imseek.SearchOpts
	calls    int
}

func (s *stubImseekEngine) Enabled() bool        { return s.enabled }
func (s *stubImseekEngine) ModelVersion() string { return "sscd:test" }
func (s *stubImseekEngine) IndexPicture(context.Context, ouid.OUID, ouid.OUID, []byte) error {
	return nil
}
func (s *stubImseekEngine) DeletePicture(context.Context, ouid.OUID) error { return nil }
func (s *stubImseekEngine) Search(_ context.Context, _ []byte, opts imseek.SearchOpts) ([]imseek.Hit, error) {
	s.calls++
	s.lastOpts = opts
	return s.hits, s.err
}
func (s *stubImseekEngine) Status(context.Context) (imseek.Status, error) {
	return imseek.Status{}, nil
}
func (s *stubImseekEngine) ListMissingPictures(context.Context, ouid.OUID, int) ([]ouid.OUID, ouid.OUID, error) {
	return nil, ouid.OUID{}, nil
}
func (s *stubImseekEngine) Close() error { return nil }

type stubImseekRepos struct {
	repo.Repositories
	pics    *stubImseekPicRepo
	artRepo *stubImseekArtRepo
}

func (r *stubImseekRepos) Picture() repo.Picture { return r.pics }
func (r *stubImseekRepos) Artwork() repo.Artwork { return r.artRepo }

type stubImseekPicRepo struct {
	repo.Picture
	byID       map[ouid.OUID]*entity.Picture
	phashHits  []*entity.Picture
	phashCalls int
}

func (r *stubImseekPicRepo) GetPictureByID(_ context.Context, id ouid.OUID) (*entity.Picture, error) {
	if p, ok := r.byID[id]; ok {
		cp := *p
		return &cp, nil
	}
	return nil, errs.ErrRecordNotFound
}

func (r *stubImseekPicRepo) QueryPicturesByPhash(_ context.Context, _ query.PicturesPhash) ([]*entity.Picture, error) {
	r.phashCalls++
	return r.phashHits, nil
}

type stubImseekArtRepo struct {
	repo.Artwork
	byID map[ouid.OUID]*entity.Artwork
}

func (r *stubImseekArtRepo) GetArtworkByID(_ context.Context, id ouid.OUID) (*entity.Artwork, error) {
	if aw, ok := r.byID[id]; ok {
		return aw, nil
	}
	return nil, errs.ErrRecordNotFound
}

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			img.SetRGBA(x, y, color.RGBA{R: 180, G: 90, B: 60, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSearchPicturesByImageSkipsPhashWhenImseekEnabled(t *testing.T) {
	ctx := context.Background()
	artID := ouid.New()
	picID := ouid.New()
	aw := &entity.Artwork{ID: artID, Title: "test"}
	pic := &entity.Picture{ID: picID, ArtworkID: artID}

	picRepo := &stubImseekPicRepo{
		byID:      map[ouid.OUID]*entity.Picture{picID: pic},
		phashHits: []*entity.Picture{{ID: ouid.New(), ArtworkID: artID, Artwork: aw}},
	}
	artRepo := &stubImseekArtRepo{byID: map[ouid.OUID]*entity.Artwork{artID: aw}}
	eng := &stubImseekEngine{
		enabled: true,
		hits:    []imseek.Hit{{PictureID: picID.Hex(), ArtworkID: artID.Hex(), Score: 0.91}},
	}
	serv := NewService(&stubImseekRepos{pics: picRepo, artRepo: artRepo}, nil, nil, nil, nil, runtimecfg.StorageConfig{}, WithImseek(eng))

	// Fewer hits than limit (1 < 10) must NOT trigger full-table phash fallback.
	hits, err := serv.SearchPicturesByImage(ctx, makeTestPNG(t), 10, 10)
	if err != nil {
		t.Fatalf("SearchPicturesByImage: %v", err)
	}
	if len(hits) != 1 || hits[0].Picture.ID != picID || hits[0].Source != "feature" {
		t.Fatalf("unexpected hits: %+v", hits)
	}
	if picRepo.phashCalls != 0 {
		t.Fatalf("expected 0 phash fallback calls when imseek succeeds, got %d", picRepo.phashCalls)
	}

	// Zero imseek hits must also NOT trigger phash fallback when imseek succeeded.
	eng.hits = nil
	hits, err = serv.SearchPicturesByImage(ctx, makeTestPNG(t), 10, 10)
	if err != nil {
		t.Fatalf("SearchPicturesByImage (empty): %v", err)
	}
	if len(hits) != 0 || picRepo.phashCalls != 0 {
		t.Fatalf("expected empty hits and 0 phash calls, got %d hits / %d phash calls", len(hits), picRepo.phashCalls)
	}

	// When imseek errors, it should gracefully fall back to phash.
	eng.err = errors.New("temporary db error")
	hits, err = serv.SearchPicturesByImage(ctx, makeTestPNG(t), 10, 10)
	if err != nil {
		t.Fatalf("SearchPicturesByImage (fallback): %v", err)
	}
	if picRepo.phashCalls != 1 || len(hits) != 1 || hits[0].Source != "phash" {
		t.Fatalf("expected phash fallback on imseek error, got %d calls / %+v", picRepo.phashCalls, hits)
	}
}

func TestFindSimilarPicturesUsesImseekAndExcludesSameArtwork(t *testing.T) {
	ctx := context.Background()
	selfArtID, otherArtID := ouid.New(), ouid.New()
	selfPicID, sameArtPicID, otherPicID := ouid.New(), ouid.New(), ouid.New()
	selfArt := &entity.Artwork{ID: selfArtID, Title: "self"}
	otherArt := &entity.Artwork{ID: otherArtID, Title: "other"}

	targetPic := &entity.Picture{
		ID:        selfPicID,
		ArtworkID: selfArtID,
		StorageInfo: datatypes.NewJSONType(shared.StorageInfo{
			Regular: &shared.StorageDetail{Type: shared.StorageTypeLocal, Path: "pic.png"},
		}),
	}
	picRepo := &stubImseekPicRepo{
		byID: map[ouid.OUID]*entity.Picture{
			sameArtPicID: {ID: sameArtPicID, ArtworkID: selfArtID},
			otherPicID:   {ID: otherPicID, ArtworkID: otherArtID},
		},
	}
	artRepo := &stubImseekArtRepo{
		byID: map[ouid.OUID]*entity.Artwork{
			selfArtID:  selfArt,
			otherArtID: otherArt,
		},
	}
	eng := &stubImseekEngine{
		enabled: true,
		hits: []imseek.Hit{
			{PictureID: sameArtPicID.Hex(), ArtworkID: selfArtID.Hex(), Score: 0.99},
			{PictureID: otherPicID.Hex(), ArtworkID: otherArtID.Hex(), Score: 0.88},
		},
	}
	localStor := &stubStorage{reader: io.NopCloser(bytes.NewReader(makeTestPNG(t)))}
	serv := NewService(
		&stubImseekRepos{pics: picRepo, artRepo: artRepo},
		nil, nil,
		map[shared.StorageType]storage.Storage{shared.StorageTypeLocal: localStor},
		nil, runtimecfg.StorageConfig{CacheDir: t.TempDir()},
		WithImseek(eng),
	)

	sims, err := serv.FindSimilarPictures(ctx, targetPic, 20)
	if err != nil {
		t.Fatalf("FindSimilarPictures: %v", err)
	}
	if picRepo.phashCalls != 0 {
		t.Fatalf("expected 0 phash calls when imseek enabled, got %d", picRepo.phashCalls)
	}
	if eng.lastOpts.MinScore != dedupMinScore {
		t.Fatalf("expected dedup MinScore=%v, got %v", dedupMinScore, eng.lastOpts.MinScore)
	}
	if len(sims) != 1 || sims[0].ID != otherPicID || sims[0].Artwork != otherArt {
		t.Fatalf("expected only otherPicID from otherArt, got %+v", sims)
	}
}

func TestSearchPicturesByImageLoadsFullArtworkWhenPictureArtworkNotPreloaded(t *testing.T) {
	ctx := context.Background()
	artID := ouid.New()
	picID1 := ouid.New()
	picID2 := ouid.New()

	// Simulate GORM GetPictureByID Preload("Artwork", nil): Artwork is non-nil but lacks Pictures/Videos/Artist.
	bareArtwork := &entity.Artwork{ID: artID, Title: "bare", SourceURL: "https://creator.fanbox.cc/posts/1"}
	picFromGetByID := &entity.Picture{ID: picID1, ArtworkID: artID, Artwork: bareArtwork}

	fullArtwork := &entity.Artwork{
		ID:        artID,
		Title:     "full",
		SourceURL: "https://creator.fanbox.cc/posts/1",
		Pictures: []*entity.Picture{
			{ID: picID1, ArtworkID: artID, OrderIndex: 0},
			{ID: picID2, ArtworkID: artID, OrderIndex: 1},
		},
	}

	picRepo := &stubImseekPicRepo{
		byID: map[ouid.OUID]*entity.Picture{picID1: picFromGetByID},
	}
	artRepo := &stubImseekArtRepo{
		byID: map[ouid.OUID]*entity.Artwork{artID: fullArtwork},
	}
	eng := &stubImseekEngine{
		enabled: true,
		hits:    []imseek.Hit{{PictureID: picID1.Hex(), ArtworkID: artID.Hex(), Score: 0.95}},
	}
	serv := NewService(&stubImseekRepos{pics: picRepo, artRepo: artRepo}, nil, nil, nil, nil, runtimecfg.StorageConfig{}, WithImseek(eng))

	hits, err := serv.SearchPicturesByImage(ctx, makeTestPNG(t), 10, 1)
	if err != nil {
		t.Fatalf("SearchPicturesByImage: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("expected 1 hit, got %d", len(hits))
	}
	if hits[0].Picture.Artwork == nil || len(hits[0].Picture.Artwork.Pictures) != 2 {
		t.Fatalf("expected fully preloaded artwork with 2 pictures, got %+v", hits[0].Picture.Artwork)
	}
}
