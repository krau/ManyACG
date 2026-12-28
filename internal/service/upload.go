package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gabriel-vasile/mimetype"
	_ "github.com/gen2brain/avif"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/pkg/mediatool"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/samber/oops"
	"github.com/unvgo/ouid"
	_ "golang.org/x/image/webp"
)

const (
	stagedUploadKeyPrefix  = "admin:upload:"
	stagedUploadTTL        = 6 * time.Hour
	stagedUploadSweepEvery = 15 * time.Minute
	MaxUploadImageBytes    = 100 << 20   // 100 MiB per image
	MaxUploadVideoBytes    = 200 << 20   // 200 MiB per video
	MaxUploadImagePixels   = 250_000_000 // 250M pixels (supports high-res / tall strips while blocking decompression bombs)
	MaxImportMediaFiles    = 500
)

type StagedUploadKind string

const (
	StagedUploadKindImage StagedUploadKind = "image"
	StagedUploadKindVideo StagedUploadKind = "video"
)

type StagedUpload struct {
	ID         string           `json:"upload_id" msgpack:"upload_id"`
	Kind       StagedUploadKind `json:"kind" msgpack:"kind"`
	Filename   string           `json:"filename" msgpack:"filename"`
	MimeType   string           `json:"mime_type" msgpack:"mime_type"`
	Ext        string           `json:"ext" msgpack:"ext"`
	SizeBytes  int64            `json:"size_bytes" msgpack:"size_bytes"`
	SHA256     string           `json:"sha256" msgpack:"sha256"`
	Width      uint             `json:"width,omitempty" msgpack:"width,omitempty"`
	Height     uint             `json:"height,omitempty" msgpack:"height,omitempty"`
	DurationMs uint             `json:"duration_ms,omitempty" msgpack:"duration_ms,omitempty"`
	Path       string           `json:"-" msgpack:"path"`
	CreatedAt  time.Time        `json:"created_at" msgpack:"created_at"`
	ExpiresAt  time.Time        `json:"expires_at" msgpack:"expires_at"`
}

func stagedUploadKey(uploadID string) string {
	return stagedUploadKeyPrefix + uploadID
}

func isAllowedUploadExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".jpg", ".png", ".webp", ".gif", ".avif", ".mp4", ".webm":
		return true
	default:
		return false
	}
}

func (s *Service) stagedUploadFilePath(uploadID, ext string) (string, error) {
	if err := ouid.Validate(uploadID); err != nil {
		return "", errs.ErrRecordNotFound
	}
	if !isAllowedUploadExt(ext) {
		return "", errs.ErrRecordNotFound
	}
	return filepath.Join(s.uploadsDir(), uploadID+strings.ToLower(ext)), nil
}

func (s *Service) uploadsDir() string {
	base := strings.TrimSpace(s.storCfg.CacheDir)
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "uploads")
}

func sanitizeUploadFilename(name, fallback string) string {
	name = filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return fallback
	}
	return name
}

func classifyUploadMIME(mimeType string) (kind StagedUploadKind, ext string, maxBytes int64, ok bool) {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/jpeg":
		return StagedUploadKindImage, ".jpg", MaxUploadImageBytes, true
	case "image/png":
		return StagedUploadKindImage, ".png", MaxUploadImageBytes, true
	case "image/webp":
		return StagedUploadKindImage, ".webp", MaxUploadImageBytes, true
	case "image/gif":
		return StagedUploadKindImage, ".gif", MaxUploadImageBytes, true
	case "image/avif":
		return StagedUploadKindImage, ".avif", MaxUploadImageBytes, true
	case "video/mp4":
		return StagedUploadKindVideo, ".mp4", MaxUploadVideoBytes, true
	case "video/webm":
		return StagedUploadKindVideo, ".webm", MaxUploadVideoBytes, true
	default:
		return "", "", 0, false
	}
}

// StageUpload validates an uploaded image or video stream, writes it atomically into the uploads cache dir,
// extracts dimensions/duration/hash, and stores its metadata in KV with a TTL.
func (s *Service) StageUpload(ctx context.Context, store kvstor.KVStore, r io.Reader, origFilename string) (*StagedUpload, error) {
	if store == nil {
		return nil, oops.New("kv store is required for staged uploads")
	}
	s.maybeSweepExpiredUploads()

	dir := s.uploadsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, oops.Wrapf(err, "create uploads directory")
	}

	tmp, err := os.CreateTemp(dir, "stage-*.tmp")
	if err != nil {
		return nil, oops.Wrapf(err, "create staging temp file")
	}
	tmpPath := tmp.Name()
	keepFile := false
	defer func() {
		_ = tmp.Close()
		if !keepFile {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(r, MaxUploadVideoBytes+1))
	if err != nil {
		return nil, oops.Wrapf(err, "write uploaded file")
	}
	if written == 0 {
		return nil, fmt.Errorf("%w: uploaded file is empty", errs.ErrUnsupportedMediaType)
	}
	if written > MaxUploadVideoBytes {
		return nil, fmt.Errorf("%w: exceeds %d MiB limit", errs.ErrUploadTooLarge, MaxUploadVideoBytes>>20)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, oops.Wrapf(err, "rewind staging file")
	}

	mtype, err := mimetype.DetectReader(tmp)
	if err != nil {
		return nil, oops.Wrapf(err, "detect uploaded file mime type")
	}
	detectedMIME := mtype.String()
	kind, ext, maxAllowed, ok := classifyUploadMIME(detectedMIME)
	if !ok {
		return nil, fmt.Errorf("%w: %s (supported: jpeg, png, webp, gif, avif, mp4, webm)", errs.ErrUnsupportedMediaType, detectedMIME)
	}
	if written > maxAllowed {
		return nil, fmt.Errorf("%w: %s exceeds %d MiB limit", errs.ErrUploadTooLarge, kind, maxAllowed>>20)
	}

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, oops.Wrapf(err, "rewind staging file for inspection")
	}

	var width, height, durationMs uint
	switch kind {
	case StagedUploadKindImage:
		imgCfg, _, err := image.DecodeConfig(tmp)
		if err != nil {
			return nil, fmt.Errorf("%w: unable to decode image header", errs.ErrUnsupportedMediaType)
		}
		if imgCfg.Width <= 0 || imgCfg.Height <= 0 || uint64(imgCfg.Width)*uint64(imgCfg.Height) > MaxUploadImagePixels {
			return nil, fmt.Errorf("%w: image dimensions exceed %d pixel limit", errs.ErrUnsupportedMediaType, MaxUploadImagePixels)
		}
		width = uint(imgCfg.Width)
		height = uint(imgCfg.Height)
	case StagedUploadKindVideo:
		// Sync temp file before probing by file path (avoids pipe goroutine races).
		_ = tmp.Sync()
		var meta *mediatool.VideoMetadata
		if mediatool.FFmpegAvailable() {
			meta, _ = mediatool.GetVideoMetadataFromFile(tmpPath)
		}
		if meta == nil && detectedMIME == "video/mp4" {
			_, _ = tmp.Seek(0, io.SeekStart)
			meta, _ = mediatool.GetMP4Meta(tmp)
		}
		if meta != nil {
			width = meta.Width
			height = meta.Height
			durationMs = meta.Duration
		}
	}

	if err := tmp.Close(); err != nil {
		return nil, oops.Wrapf(err, "close staging temp file")
	}

	uploadID := ouid.New().Hex()
	finalPath := filepath.Join(dir, uploadID+ext)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return nil, oops.Wrapf(err, "commit staged upload file")
	}
	keepFile = true

	now := time.Now().UTC()
	staged := &StagedUpload{
		ID:         uploadID,
		Kind:       kind,
		Filename:   sanitizeUploadFilename(origFilename, uploadID+ext),
		MimeType:   detectedMIME,
		Ext:        ext,
		SizeBytes:  written,
		SHA256:     hex.EncodeToString(hasher.Sum(nil)),
		Width:      width,
		Height:     height,
		DurationMs: durationMs,
		Path:       finalPath,
		CreatedAt:  now,
		ExpiresAt:  now.Add(stagedUploadTTL),
	}

	if err := store.Set(ctx, stagedUploadKey(uploadID), *staged, stagedUploadTTL); err != nil {
		_ = os.Remove(finalPath)
		return nil, oops.Wrapf(err, "save staged upload metadata")
	}
	return staged, nil
}

// GetStagedUpload loads a staged upload record and verifies its backing file still exists
// inside the uploads directory (never trusting an arbitrary KV path).
func (s *Service) GetStagedUpload(ctx context.Context, store kvstor.KVStore, uploadID string) (*StagedUpload, error) {
	if store == nil {
		return nil, oops.New("kv store is required")
	}
	uploadID = strings.TrimSpace(uploadID)
	if err := ouid.Validate(uploadID); err != nil {
		return nil, errs.ErrRecordNotFound
	}
	staged, err := kvstor.Get[StagedUpload](ctx, store, stagedUploadKey(uploadID))
	if err != nil {
		return nil, err
	}
	if staged.ID != uploadID {
		return nil, errs.ErrRecordNotFound
	}
	safePath, err := s.stagedUploadFilePath(staged.ID, staged.Ext)
	if err != nil {
		return nil, errs.ErrRecordNotFound
	}
	staged.Path = safePath
	if _, err := os.Stat(safePath); err != nil {
		if os.IsNotExist(err) {
			_ = store.Delete(context.WithoutCancel(ctx), stagedUploadKey(uploadID))
			return nil, errs.ErrRecordNotFound
		}
		return nil, err
	}
	return &staged, nil
}

// RefreshStagedUploadsTTL extends the KV TTL of claimed uploads so queued async jobs never lose metadata.
func (s *Service) RefreshStagedUploadsTTL(ctx context.Context, store kvstor.KVStore, uploads []*StagedUpload, minTTL time.Duration) {
	if store == nil || len(uploads) == 0 || minTTL <= 0 {
		return
	}
	now := time.Now().UTC()
	for _, u := range uploads {
		if u == nil {
			continue
		}
		rem := time.Until(u.ExpiresAt)
		if rem >= minTTL {
			continue
		}
		cp := *u
		cp.ExpiresAt = now.Add(minTTL)
		if err := store.Set(ctx, stagedUploadKey(cp.ID), cp, minTTL); err != nil {
			log.Warn("failed to refresh staged upload ttl", "upload_id", cp.ID, "err", err)
		}
	}
}

// DeleteStagedUpload atomically claims and removes a staged upload if it is not currently in use.
func (s *Service) DeleteStagedUpload(ctx context.Context, store kvstor.KVStore, uploadID string) error {
	if store == nil {
		return oops.New("kv store is required")
	}
	uploadID = strings.TrimSpace(uploadID)
	if err := ouid.Validate(uploadID); err != nil {
		return errs.ErrRecordNotFound
	}
	delToken := "delete:" + ouid.New().Hex()
	if err := s.ClaimUploads([]string{uploadID}, delToken); err != nil {
		return err
	}
	defer s.ReleaseUploads([]string{uploadID}, delToken)

	staged, err := kvstor.Get[StagedUpload](ctx, store, stagedUploadKey(uploadID))
	if err != nil {
		return err
	}
	if err := store.Delete(ctx, stagedUploadKey(uploadID)); err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
		return err
	}
	if safePath, pathErr := s.stagedUploadFilePath(uploadID, staged.Ext); pathErr == nil {
		if err := os.Remove(safePath); err != nil && !os.IsNotExist(err) {
			log.Warn("failed to remove staged upload file", "upload_id", uploadID, "err", err)
		}
	}
	return nil
}

// ClaimUploads atomically claims all uploadIDs for ownerToken so concurrent imports cannot consume the same upload.
func (s *Service) ClaimUploads(uploadIDs []string, ownerToken string) error {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	for _, id := range uploadIDs {
		if cur, busy := s.claimedUploads[id]; busy && cur != ownerToken {
			return fmt.Errorf("%w: %s", errs.ErrUploadInUse, id)
		}
	}
	for _, id := range uploadIDs {
		s.claimedUploads[id] = ownerToken
	}
	return nil
}

// ReleaseUploads releases upload claims held by ownerToken without deleting the backing files.
func (s *Service) ReleaseUploads(uploadIDs []string, ownerToken string) {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	for _, id := range uploadIDs {
		if s.claimedUploads[id] == ownerToken {
			delete(s.claimedUploads, id)
		}
	}
}

// ConsumeUploads deletes successfully imported staged uploads (KV + disk) and releases their claims.
func (s *Service) ConsumeUploads(ctx context.Context, store kvstor.KVStore, uploads []*StagedUpload, ownerToken string) {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	ids := make([]string, 0, len(uploads))
	for _, u := range uploads {
		if u == nil {
			continue
		}
		ids = append(ids, u.ID)
		if store != nil {
			_ = store.Delete(cleanCtx, stagedUploadKey(u.ID))
		}
		if safePath, err := s.stagedUploadFilePath(u.ID, u.Ext); err == nil {
			if err := os.Remove(safePath); err != nil && !os.IsNotExist(err) {
				log.Warn("failed to remove consumed upload file", "upload_id", u.ID, "err", err)
			}
		}
	}
	s.ReleaseUploads(ids, ownerToken)
}

// ConsumeUploadsByID deletes staged uploads by ID (used when cleaning up failed inline async multipart uploads).
func (s *Service) ConsumeUploadsByID(ctx context.Context, store kvstor.KVStore, uploadIDs []string, ownerToken string) {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	for _, id := range uploadIDs {
		if store != nil {
			if staged, err := kvstor.Get[StagedUpload](cleanCtx, store, stagedUploadKey(id)); err == nil {
				if safePath, pathErr := s.stagedUploadFilePath(id, staged.Ext); pathErr == nil {
					_ = os.Remove(safePath)
				}
			}
			_ = store.Delete(cleanCtx, stagedUploadKey(id))
		}
	}
	s.ReleaseUploads(uploadIDs, ownerToken)
}

func (s *Service) claimImportURL(sourceURL string) bool {
	if sourceURL == "" {
		return true
	}
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	if _, busy := s.importURLInFlight[sourceURL]; busy {
		return false
	}
	s.importURLInFlight[sourceURL] = struct{}{}
	return true
}

func (s *Service) releaseImportURL(sourceURL string) {
	if sourceURL == "" {
		return
	}
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	delete(s.importURLInFlight, sourceURL)
}

func (s *Service) maybeSweepExpiredUploads() {
	s.uploadMu.Lock()
	now := time.Now()
	if !s.lastUploadSweep.IsZero() && now.Sub(s.lastUploadSweep) < stagedUploadSweepEvery {
		s.uploadMu.Unlock()
		return
	}
	s.lastUploadSweep = now
	active := make(map[string]struct{}, len(s.claimedUploads))
	for id := range s.claimedUploads {
		active[id] = struct{}{}
	}
	s.uploadMu.Unlock()

	dir := s.uploadsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-stagedUploadTTL - 10*time.Minute)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		if _, busy := active[stem]; busy {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// DedupStagedUploads runs pre-publish visual/phash duplicate checking on staged image uploads.
// Non-image uploads (e.g. videos) return an empty hit slice at their index.
func (s *Service) DedupStagedUploads(
	ctx context.Context,
	store kvstor.KVStore,
	uploadIDs []string,
	limit int,
	minScore float32,
) (map[int][]SimilarPictureHit, error) {
	if len(uploadIDs) == 0 {
		return nil, fmt.Errorf("%w: upload_ids is required", errs.ErrInvalidImportRequest)
	}
	if len(uploadIDs) > MaxImportMediaFiles {
		return nil, fmt.Errorf("%w: at most %d upload_ids are allowed", errs.ErrInvalidImportRequest, MaxImportMediaFiles)
	}
	if limit <= 0 {
		limit = 10
	}
	if minScore <= 0 {
		minScore = DefaultDedupMinScore
	}

	pub := s.ChannelPublisher()
	needImageBytes := s.imseek != nil && s.imseek.Enabled()
	results := make(map[int][]SimilarPictureHit, len(uploadIDs))

	for i, id := range uploadIDs {
		staged, err := s.GetStagedUpload(ctx, store, id)
		if err != nil {
			return nil, err
		}
		if staged.Kind != StagedUploadKindImage {
			results[i] = []SimilarPictureHit{}
			continue
		}
		phash, err := computePhashFromFile(staged.Path)
		if err != nil {
			return nil, oops.Wrapf(err, "compute phash for staged upload %s", id)
		}
		var rawBytes []byte
		if needImageBytes {
			rawBytes, err = os.ReadFile(staged.Path)
			if err != nil {
				return nil, oops.Wrapf(err, "read staged upload %s", id)
			}
		}
		hits, err := s.searchSimilarForPicture(ctx, rawBytes, phash, uint(i), uint(i), "", pub, minScore, limit)
		if err != nil {
			return nil, err
		}
		results[i] = hits
	}
	return results, nil
}

func computePhashFromFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return "", fmt.Errorf("%w: uploaded image is corrupted or unsupported", errs.ErrUnsupportedMediaType)
	}
	return mediatool.GetImagePhash(img)
}
