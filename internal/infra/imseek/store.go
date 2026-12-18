package imseek

import (
	"context"
	"math"
	"sort"
	"sync"

	"github.com/unvgo/ouid"
)

const (
	SearchModeBQ    = "bq"    // 2-stage: binary_quantize HNSW coarse -> halfvec exact rerank
	SearchModeExact = "exact" // exact halfvec cosine scan (useful for recall benchmarking)
)

type StoreSearchOpts struct {
	Count            int
	MinScore         float32
	CoarseCandidates int
	Mode             string // "bq" (default) or "exact"
}

type StoreStatus struct {
	Indexed       int64
	Missing       int64
	TotalPictures int64
	ModelVersion  string
	Dim           int
}

// Store persists and searches per-picture embeddings.
type Store interface {
	EnsureSchema(ctx context.Context, dim int) error
	Upsert(ctx context.Context, pictureID, artworkID ouid.OUID, modelVersion string, vec []float32) error
	Delete(ctx context.Context, pictureID ouid.OUID) error
	Search(ctx context.Context, modelVersion string, vec []float32, opts StoreSearchOpts) ([]Hit, error)
	Status(ctx context.Context, modelVersion string, dim int) (StoreStatus, error)
	ListMissingPictures(ctx context.Context, modelVersion string, dim int, after ouid.OUID, limit int) ([]ouid.OUID, ouid.OUID, error)
}

// MemoryStore is an in-memory Store implementation for unit tests and local evaluation.
type MemoryStore struct {
	mu   sync.RWMutex
	rows map[ouid.OUID]memRow
}

type memRow struct {
	pictureID    ouid.OUID
	artworkID    ouid.OUID
	modelVersion string
	vec          []float32
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{rows: make(map[ouid.OUID]memRow)}
}

func (s *MemoryStore) EnsureSchema(context.Context, int) error { return nil }

func (s *MemoryStore) Upsert(_ context.Context, pictureID, artworkID ouid.OUID, modelVersion string, vec []float32) error {
	cp := make([]float32, len(vec))
	copy(cp, vec)
	s.mu.Lock()
	s.rows[pictureID] = memRow{
		pictureID:    pictureID,
		artworkID:    artworkID,
		modelVersion: modelVersion,
		vec:          cp,
	}
	s.mu.Unlock()
	return nil
}

func (s *MemoryStore) Delete(_ context.Context, pictureID ouid.OUID) error {
	s.mu.Lock()
	delete(s.rows, pictureID)
	s.mu.Unlock()
	return nil
}

func (s *MemoryStore) Search(_ context.Context, modelVersion string, vec []float32, opts StoreSearchOpts) ([]Hit, error) {
	if opts.Count <= 0 {
		opts.Count = 10
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	type cand struct {
		row memRow
		ham int
		sim float32
	}
	cands := make([]cand, 0, len(s.rows))
	for _, r := range s.rows {
		if r.modelVersion != modelVersion || len(r.vec) != len(vec) {
			continue
		}
		var dot float64
		var ham int
		for i := range vec {
			dot += float64(vec[i]) * float64(r.vec[i])
			if (vec[i] > 0) != (r.vec[i] > 0) {
				ham++
			}
		}
		cands = append(cands, cand{row: r, ham: ham, sim: float32(dot)})
	}

	if opts.Mode != SearchModeExact && opts.CoarseCandidates > 0 && len(cands) > opts.CoarseCandidates {
		sort.Slice(cands, func(i, j int) bool { return cands[i].ham < cands[j].ham })
		cands = cands[:opts.CoarseCandidates]
	}

	sort.Slice(cands, func(i, j int) bool {
		if math.Abs(float64(cands[i].sim-cands[j].sim)) > 1e-7 {
			return cands[i].sim > cands[j].sim
		}
		return cands[i].row.pictureID.Hex() < cands[j].row.pictureID.Hex()
	})

	out := make([]Hit, 0, min(opts.Count, len(cands)))
	for _, c := range cands {
		if c.sim < opts.MinScore {
			continue
		}
		artHex := ""
		if !c.row.artworkID.IsZero() {
			artHex = c.row.artworkID.Hex()
		}
		out = append(out, Hit{
			PictureID: c.row.pictureID.Hex(),
			ArtworkID: artHex,
			Score:     c.sim,
		})
		if len(out) >= opts.Count {
			break
		}
	}
	return out, nil
}

func (s *MemoryStore) Status(_ context.Context, modelVersion string, dim int) (StoreStatus, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int64
	for _, r := range s.rows {
		if r.modelVersion == modelVersion {
			n++
		}
	}
	return StoreStatus{
		Indexed:       n,
		TotalPictures: int64(len(s.rows)),
		ModelVersion:  modelVersion,
		Dim:           dim,
	}, nil
}

func (s *MemoryStore) ListMissingPictures(context.Context, string, int, ouid.OUID, int) ([]ouid.OUID, ouid.OUID, error) {
	return nil, ouid.OUID{}, nil
}
