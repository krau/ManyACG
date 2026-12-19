package imseek

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"io/fs"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/unvgo/ouid"
	"golang.org/x/image/draw"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openTestPG(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("IMSEEK_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("IMSEEK_TEST_PG_DSN not set; skipping PostgreSQL pgvector integration test")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger:             logger.Default.LogMode(logger.Silent),
		TranslateError:     true,
		PrepareStmt:        true,
		PrepareStmtMaxSize: 2333,
	})
	if err != nil {
		t.Fatalf("connect test postgres: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sql.DB: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func randomUnitVec(rng *rand.Rand, dim int) []float32 {
	v := make([]float32, dim)
	for i := range dim {
		v[i] = float32(rng.NormFloat64())
	}
	if err := l2NormalizeInPlace(v); err != nil {
		panic(err)
	}
	return v
}

func TestPGStoreIntegration(t *testing.T) {
	db := openTestPG(t)
	ctx := context.Background()

	// Fresh schema mimicking ManyACG's pictures table.
	for _, q := range []string{
		`DROP TABLE IF EXISTS picture_embeddings`,
		`DROP TABLE IF EXISTS pictures`,
		`CREATE TABLE pictures (id uuid PRIMARY KEY, artwork_id uuid NOT NULL)`,
	} {
		if err := db.WithContext(ctx).Exec(q).Error; err != nil {
			t.Fatalf("setup table: %v", err)
		}
	}

	store, err := NewPGStore(db)
	if err != nil {
		t.Fatalf("NewPGStore: %v", err)
	}
	// Call EnsureSchema twice to confirm idempotency.
	if err := store.EnsureSchema(ctx, 512); err != nil {
		t.Fatalf("EnsureSchema (1st): %v", err)
	}
	if err := store.EnsureSchema(ctx, 512); err != nil {
		t.Fatalf("EnsureSchema (2nd): %v", err)
	}
	t.Logf("pgvector iterative_scan detected: %v", store.iterativeScan.Load())

	const (
		dim          = 512
		modelVersion = "sscd:testv1"
		numPics      = 2500
	)
	rng := rand.New(rand.NewPCG(42, 7))
	artID := ouid.New()
	picIDs := make([]ouid.OUID, numPics)
	targetIdx := 777
	var targetVec []float32

	// Bulk-insert pictures rows first, then upsert embeddings in a transaction for speed.
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for i := range numPics {
			id := ouid.New()
			picIDs[i] = id
			if err := tx.Exec(`INSERT INTO pictures (id, artwork_id) VALUES (?, ?)`, id, artID).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("insert pictures: %v", err)
	}

	// Verify ListMissingPictures before indexing.
	missingBatch, _, err := store.ListMissingPictures(ctx, modelVersion, dim, ouid.OUID{}, 50)
	if err != nil {
		t.Fatalf("ListMissingPictures: %v", err)
	}
	if len(missingBatch) != 50 {
		t.Fatalf("expected 50 missing pictures in batch, got %d", len(missingBatch))
	}

	for i := range numPics {
		v := randomUnitVec(rng, dim)
		if i == targetIdx {
			targetVec = v
		}
		if err := store.Upsert(ctx, picIDs[i], artID, modelVersion, v); err != nil {
			t.Fatalf("Upsert[%d]: %v", i, err)
		}
	}

	// Insert an extra row with a different dimension (384) to verify partial index isolation.
	otherPicID := ouid.New()
	if err := db.WithContext(ctx).Exec(`INSERT INTO pictures (id, artwork_id) VALUES (?, ?)`, otherPicID, artID).Error; err != nil {
		t.Fatalf("insert other-dim picture: %v", err)
	}
	if err := store.EnsureSchema(ctx, 384); err != nil {
		t.Fatalf("EnsureSchema(384): %v", err)
	}
	if err := store.Upsert(ctx, otherPicID, artID, "custom:384", randomUnitVec(rng, 384)); err != nil {
		t.Fatalf("Upsert(384): %v", err)
	}

	if err := db.WithContext(ctx).Exec(`ANALYZE picture_embeddings`).Error; err != nil {
		t.Fatalf("ANALYZE: %v", err)
	}

	// Slightly perturb targetVec to simulate an attacked query image.
	queryVec := make([]float32, dim)
	for i := range dim {
		queryVec[i] = targetVec[i] + float32(rng.NormFloat64()*0.02)
	}
	if err := l2NormalizeInPlace(queryVec); err != nil {
		t.Fatal(err)
	}

	// Verify BQ & Exact search with varying coarse_candidates (exercises PrepareStmt reuse).
	for _, coarse := range []int{64, 128, 256} {
		hits, err := store.Search(ctx, modelVersion, queryVec, StoreSearchOpts{
			Count:            5,
			MinScore:         0.55,
			CoarseCandidates: coarse,
			Mode:             SearchModeBQ,
		})
		if err != nil {
			t.Fatalf("BQ Search (coarse=%d): %v", coarse, err)
		}
		if len(hits) == 0 || hits[0].PictureID != picIDs[targetIdx].Hex() {
			t.Fatalf("BQ Search (coarse=%d) expected top hit %s, got %+v", coarse, picIDs[targetIdx].Hex(), hits)
		}
		if math.Abs(float64(hits[0].Score)-1.0) > 0.2 {
			t.Fatalf("unexpected top similarity: %f", hits[0].Score)
		}
	}

	exactHits, err := store.Search(ctx, modelVersion, queryVec, StoreSearchOpts{
		Count:    5,
		MinScore: 0.55,
		Mode:     SearchModeExact,
	})
	if err != nil {
		t.Fatalf("Exact Search: %v", err)
	}
	if len(exactHits) == 0 || exactHits[0].PictureID != picIDs[targetIdx].Hex() {
		t.Fatalf("Exact Search expected top hit %s, got %+v", picIDs[targetIdx].Hex(), exactHits)
	}

	// EXPLAIN ANALYZE on the exact BQ query shape (repeated 6 times to cover Generic Plan too).
	vecLit := formatVectorLiteral(queryVec)
	explainQ := fmt.Sprintf(`
		EXPLAIN (ANALYZE, FORMAT TEXT)
		WITH candidates AS (
			SELECT picture_id, artwork_id, embedding
			FROM picture_embeddings
			WHERE model_version = ? AND dim = %d
			ORDER BY (binary_quantize(embedding::halfvec(%d))::bit(%d)) <~> binary_quantize(?::halfvec(%d))::bit(%d)
			LIMIT ?
		)
		SELECT picture_id, artwork_id, (1.0 - (embedding::halfvec(%d) <=> ?::halfvec(%d))) AS similarity
		FROM candidates
		WHERE (1.0 - (embedding::halfvec(%d) <=> ?::halfvec(%d))) >= ?
		ORDER BY similarity DESC
		LIMIT ?`, dim, dim, dim, dim, dim, dim, dim, dim, dim)

	var planLines []string
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SELECT set_config('hnsw.ef_search', '128', true)`).Error; err != nil {
			return err
		}
		if store.iterativeScan.Load() {
			if err := tx.Exec(`SELECT set_config('hnsw.iterative_scan', 'relaxed_order', true)`).Error; err != nil {
				return err
			}
		}
		for range 6 {
			planLines = nil
			if err := tx.Raw(explainQ, modelVersion, vecLit, 128, vecLit, vecLit, float32(0.55), 10).Scan(&planLines).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("EXPLAIN ANALYZE: %v", err)
	}
	planText := strings.Join(planLines, "\n")
	t.Logf("EXPLAIN ANALYZE plan:\n%s", planText)
	if !strings.Contains(planText, "idx_picture_embeddings_bq_512") {
		t.Fatalf("expected query plan to use idx_picture_embeddings_bq_512, got:\n%s", planText)
	}

	// Verify ON DELETE CASCADE removes picture_embeddings when parent picture is deleted.
	if err := db.WithContext(ctx).Exec(`DELETE FROM pictures WHERE id = ?`, picIDs[targetIdx]).Error; err != nil {
		t.Fatalf("delete picture: %v", err)
	}
	st, err := store.Status(ctx, modelVersion, dim)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Indexed != numPics-1 {
		t.Fatalf("expected %d indexed after cascade delete, got %d (status=%+v)", numPics-1, st.Indexed, st)
	}
}

func TestONNXAndPGStoreEndToEnd(t *testing.T) {
	modelPath := strings.TrimSpace(os.Getenv("IMSEEK_TEST_MODEL_PATH"))
	imgDir := strings.TrimSpace(os.Getenv("IMSEEK_TEST_IMAGES_DIR"))
	if modelPath == "" || imgDir == "" {
		t.Skip("IMSEEK_TEST_MODEL_PATH or IMSEEK_TEST_IMAGES_DIR not set; skipping real ONNX+PG E2E test")
	}
	db := openTestPG(t)
	ctx := context.Background()

	for _, q := range []string{
		`DROP TABLE IF EXISTS picture_embeddings`,
		`DROP TABLE IF EXISTS pictures`,
		`CREATE TABLE pictures (id uuid PRIMARY KEY, artwork_id uuid NOT NULL)`,
	} {
		if err := db.WithContext(ctx).Exec(q).Error; err != nil {
			t.Fatalf("setup table: %v", err)
		}
	}

	cfg := DefaultConfig()
	cfg.Enable = true
	cfg.ModelPath = modelPath
	cfg.RuntimePath = strings.TrimSpace(os.Getenv("IMSEEK_TEST_ORT_PATH"))
	cfg.IdleUnloadSeconds = 1

	eng, err := Init(ctx, db, cfg)
	if err != nil {
		t.Fatalf("imseek.Init: %v", err)
	}
	defer eng.Close()

	artID := ouid.New()
	var indexed []struct {
		id   ouid.OUID
		path string
		raw  []byte
	}
	err = filepath.WalkDir(imgDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		if len(indexed) >= 20 {
			return fs.SkipAll
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if _, _, err := image.DecodeConfig(bytes.NewReader(raw)); err != nil {
			return nil
		}
		id := ouid.New()
		if err := db.WithContext(ctx).Exec(`INSERT INTO pictures (id, artwork_id) VALUES (?, ?)`, id, artID).Error; err != nil {
			return err
		}
		if err := eng.IndexPicture(ctx, id, artID, raw); err != nil {
			return fmt.Errorf("IndexPicture(%s): %w", p, err)
		}
		indexed = append(indexed, struct {
			id   ouid.OUID
			path string
			raw  []byte
		}{id: id, path: p, raw: raw})
		return nil
	})
	if err != nil {
		t.Fatalf("walk/index %s: %v", imgDir, err)
	}
	if len(indexed) < 5 {
		t.Fatalf("not enough decodable images in %s (got %d)", imgDir, len(indexed))
	}

	// Build a degraded JPEG attack (resize to 50% + JPEG quality 40) from indexed[0].
	srcImg, _, err := image.Decode(bytes.NewReader(indexed[0].raw))
	if err != nil {
		t.Fatalf("decode target image: %v", err)
	}
	b := srcImg.Bounds()
	w, h := max(b.Dx()/2, 64), max(b.Dy()/2, 64)
	small := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(small, small.Bounds(), srcImg, b, draw.Src, nil)
	var attackBuf bytes.Buffer
	if err := jpeg.Encode(&attackBuf, small, &jpeg.Options{Quality: 40}); err != nil {
		t.Fatalf("encode attack jpeg: %v", err)
	}

	hits, err := eng.Search(ctx, attackBuf.Bytes(), SearchOpts{Count: 5})
	if err != nil {
		t.Fatalf("Search(attack): %v", err)
	}
	if len(hits) == 0 || hits[0].PictureID != indexed[0].id.Hex() {
		t.Fatalf("expected top hit %s for degraded JPEG query, got %+v", indexed[0].id.Hex(), hits)
	}
	t.Logf("E2E real ONNX+PG top hit: id=%s score=%.4f (from %d indexed anime images)", hits[0].PictureID, hits[0].Score, len(indexed))

	// Wait for IdleUnloadSeconds (1s) to trigger unload, then search again to verify
	// ortengine release + re-acquire lifecycle under -race.
	time.Sleep(1500 * time.Millisecond)
	hits2, err := eng.Search(ctx, attackBuf.Bytes(), SearchOpts{Count: 5})
	if err != nil {
		t.Fatalf("Search after idle unload: %v", err)
	}
	if len(hits2) == 0 || hits2[0].PictureID != indexed[0].id.Hex() {
		t.Fatalf("expected same top hit after idle reload, got %+v", hits2)
	}
}
