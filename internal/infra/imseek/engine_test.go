package imseek

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"sync"
	"testing"

	"github.com/unvgo/ouid"
)

func makePatternPNG(t *testing.T, seed int64, w, h int) []byte {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 8 {
		for x := 0; x < w; x += 8 {
			c := color.RGBA{
				R: uint8(rng.Intn(256)),
				G: uint8(rng.Intn(256)),
				B: uint8(rng.Intn(256)),
				A: 255,
			}
			for dy := 0; dy < 8 && y+dy < h; dy++ {
				for dx := 0; dx < 8 && x+dx < w; dx++ {
					img.SetRGBA(x+dx, y+dy, c)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestEngineLifecycleAndRebuild(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Enable = true
	cfg.DataDir = dir
	cfg.AutoBuild = false
	cfg.NFeatures = 200
	cfg.MinMatches = 4
	cfg.MinScore = 10

	eng, err := Init(ctx, cfg)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer eng.Close()

	var ids []ouid.OUID
	var imgs [][]byte
	for i := range 6 {
		pid := ouid.New()
		aid := ouid.New()
		data := makePatternPNG(t, int64(100+i), 256, 256)
		if err := eng.IndexPicture(ctx, pid, aid, data); err != nil {
			t.Fatalf("IndexPicture %d: %v", i, err)
		}
		ids = append(ids, pid)
		imgs = append(imgs, data)
	}

	// First train with nlist=16 and build.
	if err := eng.Train(ctx, TrainOpts{NList: 16, Samples: 500, MaxIter: 5}); err != nil {
		t.Fatalf("Train: %v", err)
	}
	if err := eng.Build(ctx); err != nil {
		t.Fatalf("Build: %v", err)
	}

	hits, err := eng.Search(ctx, imgs[0], SearchOpts{Count: 5})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) == 0 || hits[0].PictureID != ids[0].Hex() {
		t.Fatalf("expected top hit %s, got %+v", ids[0].Hex(), hits)
	}

	// Delete image 0 and verify it is removed from search.
	if err := eng.DeletePicture(ctx, ids[0]); err != nil {
		t.Fatalf("DeletePicture: %v", err)
	}

	// Rebuild with auto nlist (64 != 16): old invlists must be cleared, no nlist mismatch.
	if err := eng.Rebuild(ctx); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	st, err := eng.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.SearcherOK || st.Unindexed != 0 || st.Images != 5 {
		t.Fatalf("unexpected status after rebuild: %+v", st)
	}

	hits, err = eng.Search(ctx, imgs[1], SearchOpts{Count: 5})
	if err != nil {
		t.Fatalf("Search after rebuild: %v", err)
	}
	if len(hits) == 0 || hits[0].PictureID != ids[1].Hex() {
		t.Fatalf("expected top hit %s after rebuild, got %+v", ids[1].Hex(), hits)
	}
}

func TestEngineConcurrentOpsAndClose(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Enable = true
	cfg.DataDir = dir
	cfg.AutoBuild = true
	cfg.BuildDebounceSec = 1
	cfg.NFeatures = 120

	eng, err := Init(ctx, cfg)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}

	seedID := ouid.New()
	seedImg := makePatternPNG(t, 1, 200, 200)
	if err := eng.IndexPicture(ctx, seedID, ouid.New(), seedImg); err != nil {
		t.Fatalf("seed IndexPicture: %v", err)
	}
	if err := eng.Train(ctx, TrainOpts{NList: 8, Samples: 100, MaxIter: 3}); err != nil {
		t.Fatalf("seed Train: %v", err)
	}
	if err := eng.Build(ctx); err != nil {
		t.Fatalf("seed Build: %v", err)
	}

	picID := ouid.New()
	picImg := makePatternPNG(t, 42, 200, 200)

	var wg sync.WaitGroup
	// Concurrent re-indexing of the same picture + deletes + builds + searches.
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				if err := eng.IndexPicture(ctx, picID, ouid.New(), picImg); err != nil {
					t.Errorf("concurrent IndexPicture: %v", err)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 5 {
			if err := eng.DeletePicture(ctx, picID); err != nil {
				t.Errorf("concurrent DeletePicture: %v", err)
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 5 {
			if _, err := eng.Search(ctx, seedImg, SearchOpts{Count: 3}); err != nil {
				t.Errorf("concurrent Search: %v", err)
			}
		}
	}()
	wg.Wait()

	if err := eng.Build(ctx); err != nil {
		t.Fatalf("final Build: %v", err)
	}
	st, err := eng.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.SearcherOK {
		t.Fatalf("expected SearcherOK=true, got %+v", st)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
