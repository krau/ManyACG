package imseek

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/unvgo/ouid"
	"gorm.io/gorm"
)

const (
	minEmbeddingDim = 8
	maxEmbeddingDim = 4096
)

// PGStore stores and searches picture embeddings directly inside PostgreSQL using pgvector.
type PGStore struct {
	db            *gorm.DB
	iterativeScan atomic.Bool
}

func NewPGStore(db *gorm.DB) (*PGStore, error) {
	if db == nil {
		return nil, fmt.Errorf("imseek pgstore: gorm db is nil")
	}
	if db.Dialector.Name() != "postgres" {
		return nil, fmt.Errorf("imseek pgstore: requires postgres database, got %q", db.Dialector.Name())
	}
	return &PGStore{db: db}, nil
}

func (s *PGStore) EnsureSchema(ctx context.Context, dim int) error {
	var hasVector bool
	if err := s.db.WithContext(ctx).Raw(
		`SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'vector')`,
	).Scan(&hasVector).Error; err != nil {
		return fmt.Errorf("imseek pgstore check vector extension: %w", err)
	}
	if !hasVector {
		if err := s.db.WithContext(ctx).Exec(`CREATE EXTENSION IF NOT EXISTS vector`).Error; err != nil {
			return fmt.Errorf("imseek pgstore create vector extension: %w", err)
		}
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS picture_embeddings (
			picture_id    uuid PRIMARY KEY REFERENCES pictures(id) ON DELETE CASCADE,
			artwork_id    uuid NOT NULL,
			model_version text NOT NULL,
			dim           integer NOT NULL,
			embedding     halfvec NOT NULL,
			created_at    timestamptz NOT NULL DEFAULT now(),
			updated_at    timestamptz NOT NULL DEFAULT now()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_picture_embeddings_model ON picture_embeddings (model_version)`,
	}
	for _, q := range stmts {
		if err := s.db.WithContext(ctx).Exec(q).Error; err != nil {
			return fmt.Errorf("imseek pgstore schema: %w", err)
		}
	}
	var hasIterativeScan bool
	if err := s.db.WithContext(ctx).Raw(
		`SELECT EXISTS (SELECT 1 FROM pg_settings WHERE name = 'hnsw.iterative_scan')`,
	).Scan(&hasIterativeScan).Error; err == nil {
		s.iterativeScan.Store(hasIterativeScan)
	}
	if dim > 0 {
		if err := s.ensureDimIndex(ctx, dim); err != nil {
			return err
		}
	}
	return nil
}

func (s *PGStore) ensureDimIndex(ctx context.Context, dim int) error {
	if dim < minEmbeddingDim || dim > maxEmbeddingDim {
		return fmt.Errorf("imseek pgstore: unsupported embedding dim %d", dim)
	}
	// Partial expression index on binary_quantize(halfvec(D))::bit(D) gives ~20x smaller
	// HNSW index while supporting seamless model dimension changes without ALTER TABLE.
	idxSQL := fmt.Sprintf(
		`CREATE INDEX IF NOT EXISTS idx_picture_embeddings_bq_%d
		 ON picture_embeddings
		 USING hnsw ((binary_quantize(embedding::halfvec(%d))::bit(%d)) bit_hamming_ops)
		 WHERE dim = %d`,
		dim, dim, dim, dim,
	)
	if err := s.db.WithContext(ctx).Exec(idxSQL).Error; err != nil {
		return fmt.Errorf("imseek pgstore create bq hnsw index (dim=%d): %w", dim, err)
	}
	return nil
}

func (s *PGStore) Upsert(ctx context.Context, pictureID, artworkID ouid.OUID, modelVersion string, vec []float32) error {
	if pictureID.IsZero() {
		return fmt.Errorf("imseek pgstore: empty picture_id")
	}
	dim := len(vec)
	if dim < minEmbeddingDim || dim > maxEmbeddingDim {
		return fmt.Errorf("imseek pgstore: invalid embedding dim %d", dim)
	}
	vecLit := formatVectorLiteral(vec)
	const q = `
		INSERT INTO picture_embeddings (picture_id, artwork_id, model_version, dim, embedding, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?::halfvec, now(), now())
		ON CONFLICT (picture_id) DO UPDATE SET
			artwork_id    = EXCLUDED.artwork_id,
			model_version = EXCLUDED.model_version,
			dim           = EXCLUDED.dim,
			embedding     = EXCLUDED.embedding,
			updated_at    = now()`
	return s.db.WithContext(ctx).Exec(q, pictureID, artworkID, modelVersion, dim, vecLit).Error
}

func (s *PGStore) Delete(ctx context.Context, pictureID ouid.OUID) error {
	if pictureID.IsZero() {
		return nil
	}
	return s.db.WithContext(ctx).Exec(`DELETE FROM picture_embeddings WHERE picture_id = ?`, pictureID).Error
}

type pgSearchRow struct {
	PictureID  ouid.OUID `gorm:"column:picture_id"`
	ArtworkID  ouid.OUID `gorm:"column:artwork_id"`
	Similarity float32   `gorm:"column:similarity"`
}

func (s *PGStore) Search(ctx context.Context, modelVersion string, vec []float32, opts StoreSearchOpts) ([]Hit, error) {
	dim := len(vec)
	if dim < minEmbeddingDim || dim > maxEmbeddingDim {
		return nil, fmt.Errorf("imseek pgstore: invalid query dim %d", dim)
	}
	count := opts.Count
	if count <= 0 {
		count = 10
	}
	coarse := opts.CoarseCandidates
	if coarse < count*5 {
		coarse = max(128, count*8)
	}
	vecLit := formatVectorLiteral(vec)

	var rows []pgSearchRow
	var err error
	if opts.Mode == SearchModeExact {
		q := fmt.Sprintf(`
			SELECT picture_id, artwork_id, (1.0 - (embedding::halfvec(%d) <=> ?::halfvec(%d))) AS similarity
			FROM picture_embeddings
			WHERE model_version = ? AND dim = %d
			  AND (1.0 - (embedding::halfvec(%d) <=> ?::halfvec(%d))) >= ?
			ORDER BY embedding::halfvec(%d) <=> ?::halfvec(%d) ASC
			LIMIT ?`, dim, dim, dim, dim, dim, dim, dim)
		err = s.db.WithContext(ctx).Raw(q, vecLit, modelVersion, vecLit, opts.MinScore, vecLit, count).Scan(&rows).Error
	} else {
		// Embed dim as a literal so PostgreSQL Generic Plan always proves the partial index
		// predicate (WHERE dim = <dim>), and set hnsw.ef_search + iterative_scan inside a
		// short transaction so coarse_candidates > 40 is not silently capped by pgvector's default.
		efSearch := max(coarse, 128)
		q := fmt.Sprintf(`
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
		err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// Use parameterized set_config() instead of interpolated SET LOCAL / SAVEPOINT
			// so GORM's PrepareStmt cache stays bounded and avoids utility-statement issues.
			if err := tx.Exec(`SELECT set_config('hnsw.ef_search', ?, true)`, strconv.Itoa(efSearch)).Error; err != nil {
				return err
			}
			if s.iterativeScan.Load() {
				if err := tx.Exec(`SELECT set_config('hnsw.iterative_scan', 'relaxed_order', true)`).Error; err != nil {
					return err
				}
			}
			return tx.Raw(q, modelVersion, vecLit, coarse, vecLit, vecLit, opts.MinScore, count).Scan(&rows).Error
		})
	}
	if err != nil {
		return nil, fmt.Errorf("imseek pgstore search: %w", err)
	}

	out := make([]Hit, 0, len(rows))
	for _, r := range rows {
		artHex := ""
		if !r.ArtworkID.IsZero() {
			artHex = r.ArtworkID.Hex()
		}
		out = append(out, Hit{
			PictureID: r.PictureID.Hex(),
			ArtworkID: artHex,
			Score:     r.Similarity,
		})
	}
	return out, nil
}

func (s *PGStore) Status(ctx context.Context, modelVersion string, dim int) (StoreStatus, error) {
	var st StoreStatus
	st.ModelVersion = modelVersion
	st.Dim = dim

	zeroID := ouid.OUID{}
	if err := s.db.WithContext(ctx).Raw(
		`SELECT COUNT(*) FROM pictures WHERE artwork_id IS NOT NULL AND artwork_id <> ?`, zeroID,
	).Scan(&st.TotalPictures).Error; err != nil {
		return StoreStatus{}, err
	}
	if dim > 0 {
		if err := s.db.WithContext(ctx).Raw(
			`SELECT COUNT(*) FROM picture_embeddings WHERE model_version = ? AND dim = ?`, modelVersion, dim,
		).Scan(&st.Indexed).Error; err != nil {
			return StoreStatus{}, err
		}
	} else {
		if err := s.db.WithContext(ctx).Raw(
			`SELECT COUNT(*) FROM picture_embeddings WHERE model_version = ?`, modelVersion,
		).Scan(&st.Indexed).Error; err != nil {
			return StoreStatus{}, err
		}
	}
	st.Missing = max(st.TotalPictures-st.Indexed, 0)
	return st, nil
}

func (s *PGStore) ListMissingPictures(ctx context.Context, modelVersion string, dim int, after ouid.OUID, limit int) ([]ouid.OUID, ouid.OUID, error) {
	if limit <= 0 {
		limit = 200
	}
	zeroID := ouid.OUID{}
	q := s.db.WithContext(ctx).
		Table("pictures AS p").
		Select("p.id").
		Joins("LEFT JOIN picture_embeddings AS e ON e.picture_id = p.id").
		Where("p.artwork_id IS NOT NULL AND p.artwork_id <> ?", zeroID)
	if dim > 0 {
		q = q.Where("(e.picture_id IS NULL OR e.model_version <> ? OR e.dim <> ?)", modelVersion, dim)
	} else {
		q = q.Where("(e.picture_id IS NULL OR e.model_version <> ?)", modelVersion)
	}
	if !after.IsZero() {
		q = q.Where("p.id > ?", after)
	}
	var ids []ouid.OUID
	if err := q.Order("p.id ASC").Limit(limit).Scan(&ids).Error; err != nil {
		return nil, ouid.OUID{}, err
	}
	if len(ids) == 0 {
		return nil, ouid.OUID{}, nil
	}
	return ids, ids[len(ids)-1], nil
}

func formatVectorLiteral(v []float32) string {
	var b strings.Builder
	b.Grow(len(v)*10 + 2)
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'f', 6, 32))
	}
	b.WriteByte(']')
	return b.String()
}
