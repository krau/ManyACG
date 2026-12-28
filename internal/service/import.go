package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"net"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/pkg/mediatool"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/samber/oops"
	"github.com/unvgo/ouid"
)

const (
	unknownArtistUID      = "unknown"
	unknownArtistName     = "Unknown"
	unknownArtistUsername = "unknown"
	defaultImportTitle    = "Untitled"
	maxStorageSegmentLen  = 64
)

type ImportArtistInput struct {
	Name     string `json:"name"`
	UID      string `json:"uid"`
	Username string `json:"username"`
}

type ImportArtworkRequest struct {
	SourceURL     string
	SourceType    shared.SourceType
	Title         string
	Description   string
	R18           bool
	Tags          []string
	ArtistID      string
	Artist        *ImportArtistInput
	UploadIDs     []string
	ForceUndelete bool
	SkipTagging   bool
	SkipTelegram  bool
	SkipDedup     bool
	DedupPolicy   DedupPolicy
	DedupMinScore float32
	DryRun        bool
	Hooks         *PublishHooks

	// ClaimToken is optionally set by PublishJobManager when uploads were pre-claimed at submit time.
	ClaimToken string
	// DeleteUploadsOnFailure removes staged uploads on terminal failure (used for inline multipart async imports
	// where the caller never received upload_ids).
	DeleteUploadsOnFailure bool
}

// NormalizeImportSourceURL validates and canonicalizes an optional user-supplied external source URL.
// An empty raw URL returns ("", nil) so the caller can synthesize a unique internal manual URI.
func NormalizeImportSourceURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid source_url", errs.ErrInvalidImportRequest)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: source_url must be a valid http or https URL", errs.ErrInvalidImportRequest)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: source_url must not contain embedded credentials", errs.ErrInvalidImportRequest)
	}
	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if hostname == "" {
		return "", fmt.Errorf("%w: source_url must include a valid host", errs.ErrInvalidImportRequest)
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		u.Host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		u.Host = "[" + hostname + "]"
	} else {
		u.Host = hostname
	}
	u.Scheme = scheme
	u.Fragment = ""
	return u.String(), nil
}

// canonicalizeImportSourceURL normalizes an import source URL and, if it matches a registered source namer,
// adopts the namer's canonical URL so manual imports and crawler publishes share identical deduplication keys.
func (s *Service) canonicalizeImportSourceURL(raw string) (string, error) {
	normalized, err := NormalizeImportSourceURL(raw)
	if err != nil || normalized == "" {
		return normalized, err
	}
	if canonical := s.FindSourceURL(normalized); canonical != "" {
		return canonical, nil
	}
	return normalized, nil
}

// InferSourceTypeFromURL infers a known SourceType from an external URL's hostname,
// falling back to SourceTypeManual when unrecognized or empty.
func InferSourceTypeFromURL(rawURL string) shared.SourceType {
	if rawURL == "" {
		return shared.SourceTypeManual
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return shared.SourceTypeManual
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "fanbox.cc" || strings.HasSuffix(host, ".fanbox.cc"):
		return shared.SourceTypeFanbox
	case host == "fantia.jp" || strings.HasSuffix(host, ".fantia.jp"):
		return shared.SourceTypeFantia
	case host == "patreon.com" || strings.HasSuffix(host, ".patreon.com"):
		return shared.SourceTypePatreon
	case host == "skeb.jp" || strings.HasSuffix(host, ".skeb.jp"):
		return shared.SourceTypeSkeb
	case host == "booth.pm" || strings.HasSuffix(host, ".booth.pm"):
		return shared.SourceTypeBooth
	case host == "gumroad.com" || strings.HasSuffix(host, ".gumroad.com"):
		return shared.SourceTypeGumroad
	case host == "pixiv.net" || strings.HasSuffix(host, ".pixiv.net"):
		return shared.SourceTypePixiv
	case host == "twitter.com" || host == "x.com" || strings.HasSuffix(host, ".twitter.com") || strings.HasSuffix(host, ".x.com"):
		return shared.SourceTypeTwitter
	case host == "bilibili.com" || strings.HasSuffix(host, ".bilibili.com"):
		return shared.SourceTypeBilibili
	case host == "danbooru.donmai.us":
		return shared.SourceTypeDanbooru
	case host == "yande.re":
		return shared.SourceTypeYandere
	case host == "nhentai.net" || strings.HasSuffix(host, ".nhentai.net"):
		return shared.SourceTypeNhentai
	case strings.HasPrefix(host, "kemono."):
		return shared.SourceTypeKemono
	default:
		return shared.SourceTypeManual
	}
}

func resolveImportSourceType(raw shared.SourceType, normalizedURL string) (shared.SourceType, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return InferSourceTypeFromURL(normalizedURL), nil
	}
	parsed, err := shared.ParseSourceType(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errs.ErrInvalidImportRequest, err)
	}
	return parsed, nil
}

type resolvedImportArtist struct {
	ArtistID             ouid.OUID
	ArtistType           shared.SourceType
	Artist               *entity.CachedArtist
	StorageKey           string
	PreserveExistingName bool
}

func sanitizeStoragePathSegment(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		default:
			return '_'
		}
	}, strings.TrimSpace(raw))
	cleaned = strings.Trim(cleaned, "._")
	if cleaned == "" {
		return unknownArtistUID
	}
	if len(cleaned) > maxStorageSegmentLen {
		sum := sha256.Sum256([]byte(cleaned))
		cleaned = cleaned[:32] + "_" + hex.EncodeToString(sum[:8])
	}
	return cleaned
}

func (s *Service) resolveImportArtist(ctx context.Context, sourceType shared.SourceType, artistIDStr string, artistInput *ImportArtistInput) (*resolvedImportArtist, error) {
	artistIDStr = strings.TrimSpace(artistIDStr)
	hasArtistInput := artistInput != nil && (strings.TrimSpace(artistInput.Name) != "" || strings.TrimSpace(artistInput.UID) != "" || strings.TrimSpace(artistInput.Username) != "")
	if artistIDStr != "" && hasArtistInput {
		return nil, fmt.Errorf("%w: artist_id and artist cannot both be provided", errs.ErrInvalidImportRequest)
	}
	if artistIDStr != "" {
		id, err := ouid.FromObjectIDHex(artistIDStr)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid artist_id", errs.ErrInvalidImportRequest)
		}
		ent, err := s.repos.Artist().GetArtistByID(ctx, id)
		if err != nil {
			return nil, err
		}
		storageKey := sanitizeStoragePathSegment(ent.UID)
		if storageKey == unknownArtistUID {
			storageKey = ent.ID.Hex()
		}
		return &resolvedImportArtist{
			ArtistID:   ent.ID,
			ArtistType: ent.Type,
			Artist: &entity.CachedArtist{
				Name:     ent.Name,
				UID:      ent.UID,
				Username: ent.Username,
			},
			StorageKey: storageKey,
		}, nil
	}

	if !hasArtistInput {
		return &resolvedImportArtist{
			ArtistType: shared.SourceTypeManual,
			Artist: &entity.CachedArtist{
				Name:     unknownArtistName,
				UID:      unknownArtistUID,
				Username: unknownArtistUsername,
			},
			StorageKey:           unknownArtistUID,
			PreserveExistingName: true,
		}, nil
	}

	name := strings.TrimSpace(artistInput.Name)
	uid := strings.TrimSpace(artistInput.UID)
	username := strings.TrimSpace(artistInput.Username)
	preserveExistingName := name == ""
	if name == "" {
		if username != "" {
			name = username
		} else {
			name = uid
		}
	}
	if uid == "" {
		if username != "" {
			uid = username
		} else {
			sum := sha256.Sum256([]byte(strings.ToLower(name)))
			uid = "manual_" + hex.EncodeToString(sum[:8])
		}
	}
	return &resolvedImportArtist{
		ArtistType: sourceType,
		Artist: &entity.CachedArtist{
			Name:     name,
			UID:      uid,
			Username: username,
		},
		StorageKey:           sanitizeStoragePathSegment(uid),
		PreserveExistingName: preserveExistingName,
	}, nil
}

func validateImportUploadIDs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: at least one upload_id is required", errs.ErrInvalidImportRequest)
	}
	if len(raw) > MaxImportMediaFiles {
		return nil, fmt.Errorf("%w: at most %d files are allowed per artwork", errs.ErrInvalidImportRequest, MaxImportMediaFiles)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: upload_ids cannot contain empty values", errs.ErrInvalidImportRequest)
		}
		if _, dup := seen[trimmed]; dup {
			return nil, fmt.Errorf("%w: duplicate upload_id %s", errs.ErrInvalidImportRequest, trimmed)
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, nil
}

func cleanImportTags(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, t := range raw {
		cleaned := strings.TrimPrefix(strings.TrimSpace(t), "#")
		if cleaned == "" {
			continue
		}
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	return out
}

// ImportArtwork imports locally uploaded images and/or videos as a ManyACG artwork,
// running the same dedup, storage, AI tagging, Telegram channel publishing, and DB creation
// pipeline as PublishArtwork without requiring the backend to crawl any external source.
func (s *Service) ImportArtwork(ctx context.Context, store kvstor.KVStore, req ImportArtworkRequest) (*PublishArtworkResult, error) {
	// Always release (or clean up if inline) any pre-claimed uploads even on early validation failures.
	preClaimToken := req.ClaimToken
	preClaimIDs := req.UploadIDs
	consumed := false
	claimToken := preClaimToken
	activeClaimIDs := preClaimIDs
	defer func() {
		if consumed || claimToken == "" || len(activeClaimIDs) == 0 {
			return
		}
		if req.DeleteUploadsOnFailure {
			s.ConsumeUploadsByID(ctx, store, activeClaimIDs, claimToken)
		} else {
			s.ReleaseUploads(activeClaimIDs, claimToken)
		}
	}()

	uploadIDs, err := validateImportUploadIDs(req.UploadIDs)
	if err != nil {
		return nil, err
	}

	sourceURL, err := s.canonicalizeImportSourceURL(req.SourceURL)
	if err != nil {
		return nil, err
	}
	sourceType, err := resolveImportSourceType(req.SourceType, sourceURL)
	if err != nil {
		return nil, err
	}

	policy := req.DedupPolicy
	if req.SkipDedup {
		policy = DedupPolicyIgnore
	} else if policy == "" {
		policy = DedupPolicyWarn
	} else {
		parsed, err := ParseDedupPolicy(string(policy))
		if err != nil {
			return nil, err
		}
		policy = parsed
	}
	minScore := req.DedupMinScore
	if minScore <= 0 {
		minScore = DefaultDedupMinScore
	}

	resolvedArtist, err := s.resolveImportArtist(ctx, sourceType, req.ArtistID, req.Artist)
	if err != nil {
		return nil, err
	}

	pub := s.ChannelPublisher()
	wantTelegram := !req.SkipTelegram
	if !req.DryRun && wantTelegram && (pub == nil || !pub.Available()) {
		return nil, errs.ErrChannelUnavailable
	}

	// Claim uploads early for real imports so concurrent requests cannot race on the same upload_id.
	if !req.DryRun && claimToken == "" {
		token := ouid.New().Hex()
		if err := s.ClaimUploads(uploadIDs, token); err != nil {
			return nil, err
		}
		claimToken = token
		activeClaimIDs = uploadIDs
	}

	// Load and verify all staged uploads in requested order.
	uploads := make([]*StagedUpload, len(uploadIDs))
	for i, id := range uploadIDs {
		u, err := s.GetStagedUpload(ctx, store, id)
		if err != nil {
			return nil, err
		}
		uploads[i] = u
	}

	// Check existing/deleted status when an explicit source_url was supplied.
	var existingArtwork *entity.Artwork
	var deletedRecord *entity.DeletedRecord
	if sourceURL != "" {
		existingArtwork, err = s.GetArtworkByURL(ctx, sourceURL)
		if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
			return nil, oops.Wrapf(err, "check existing artwork by source_url")
		}
		if existingArtwork == nil {
			deletedRecord, err = s.GetDeletedByURL(ctx, sourceURL)
			if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
				return nil, oops.Wrapf(err, "check deleted artwork by source_url")
			}
		}
		if !req.DryRun {
			if existingArtwork != nil {
				return nil, &AlreadyExistsError{Artwork: existingArtwork}
			}
			if !req.ForceUndelete && deletedRecord != nil {
				return nil, &DeletedArtworkError{Record: deletedRecord}
			}
		}
	}

	awID := ouid.New()
	effectiveSourceURL := sourceURL
	if effectiveSourceURL == "" {
		effectiveSourceURL = fmt.Sprintf("manyacg://manual/%s", awID.Hex())
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = defaultImportTitle
	}

	picIndexes := make([]int, 0, len(uploads))
	picUploads := make([]*StagedUpload, 0, len(uploads))
	vidUploads := make([]*StagedUpload, 0, len(uploads))
	for i, u := range uploads {
		switch u.Kind {
		case StagedUploadKindImage:
			picIndexes = append(picIndexes, i)
			picUploads = append(picUploads, u)
		case StagedUploadKindVideo:
			vidUploads = append(vidUploads, u)
		}
	}

	result := &PublishArtworkResult{
		SourceURL:       effectiveSourceURL,
		SelectedCount:   len(uploads),
		TotalCount:      len(uploads),
		SelectedIndexes: make([]int, len(uploads)),
		DryRun:          req.DryRun,
		PublishStatus:   "unposted",
	}
	for i := range uploads {
		result.SelectedIndexes[i] = i
	}

	if req.DryRun {
		switch {
		case existingArtwork != nil:
			result.PublishStatus = "posted"
			result.ExistingArtworkID = existingArtwork.ID.Hex()
			result.WouldConflict = true
			result.ConflictCode = "already_exists"
		case deletedRecord != nil:
			result.PublishStatus = "deleted"
			delTime := deletedRecord.DeletedAt.UTC()
			result.DeletedAt = &delTime
			if !req.ForceUndelete {
				result.WouldConflict = true
				result.ConflictCode = "deleted"
			}
		}
		if wantTelegram && (pub == nil || !pub.Available()) {
			result.Warnings = append(result.Warnings, "telegram channel publisher is not available; set skip_telegram=true for real publish")
		}
		if policy != DedupPolicyIgnore && len(picUploads) > 0 {
			req.Hooks.stage(PublishStageDeduping, "正在预检重复图片...")
			needImageBytes := s.imseek != nil && s.imseek.Enabled()
			for i, u := range picUploads {
				phash, phErr := computePhashFromFile(u.Path)
				if phErr != nil {
					if errors.Is(phErr, errs.ErrUnsupportedMediaType) {
						return nil, phErr
					}
					result.Warnings = append(result.Warnings, fmt.Sprintf("compute phash for media %d failed", picIndexes[i]))
					continue
				}
				var rawBytes []byte
				if needImageBytes {
					rawBytes, err = os.ReadFile(u.Path)
					if err != nil {
						result.Warnings = append(result.Warnings, fmt.Sprintf("read media %d for dedup failed", picIndexes[i]))
						continue
					}
				}
				hits, dedupErr := s.searchSimilarForPicture(ctx, rawBytes, phash, uint(picIndexes[i]), uint(i), sourceURL, pub, minScore, 20)
				if dedupErr != nil {
					result.Warnings = append(result.Warnings, fmt.Sprintf("dedup media %d failed", picIndexes[i]))
					continue
				}
				result.SimilarPictures = append(result.SimilarPictures, hits...)
			}
			if policy == DedupPolicyReject && len(result.SimilarPictures) > 0 && !result.WouldConflict {
				result.WouldConflict = true
				result.ConflictCode = "duplicate_rejected"
			}
		}
		return result, nil
	}

	// Acquire global publish concurrency slot and shared per-URL guard.
	if err := s.acquirePublishSlot(ctx); err != nil {
		return nil, err
	}
	defer s.releasePublishSlot()

	if sourceURL != "" {
		if !s.claimImportURL(sourceURL) {
			return nil, errs.ErrArtworkPosting
		}
		defer s.releaseImportURL(sourceURL)

		// Re-check DB under URL guard in case a concurrent publish/import just committed.
		if existing, getErr := s.GetArtworkByURL(ctx, sourceURL); getErr == nil && existing != nil {
			return nil, &AlreadyExistsError{Artwork: existing}
		} else if getErr != nil && !errors.Is(getErr, errs.ErrRecordNotFound) {
			return nil, oops.Wrapf(getErr, "recheck existing artwork by source_url")
		}
	}

	// Build CachedArtworkData representation so storage, tagging, Telegram publishing, and DB creation reuse one model.
	work := &entity.CachedArtworkData{
		ID:          awID.Hex(),
		Title:       title,
		Description: req.Description,
		SourceType:  sourceType,
		SourceURL:   effectiveSourceURL,
		R18:         req.R18,
		Tags:        cleanImportTags(req.Tags),
		Artist:      resolvedArtist.Artist,
		Pictures:    make([]*entity.CachedPicture, len(picUploads)),
		Videos:      make([]*entity.CachedVideo, len(vidUploads)),
	}

	// Stage: Validate & compute image hashes.
	req.Hooks.stage(PublishStageStoring, "正在校验上传媒体...")
	for i, u := range picUploads {
		f, err := os.Open(u.Path)
		if err != nil {
			return nil, newPublishStageError(PublishStageStoring, "media_load_failed", fmt.Sprintf("open uploaded media %d failed", picIndexes[i]), err)
		}
		img, _, decErr := image.Decode(f)
		_ = f.Close()
		if decErr != nil {
			return nil, fmt.Errorf("%w: uploaded image at index %d is corrupted or unsupported", errs.ErrUnsupportedMediaType, picIndexes[i])
		}
		phash, err := mediatool.GetImagePhash(img)
		if err != nil {
			return nil, oops.Wrapf(err, "failed to get phash of uploaded media %d", picIndexes[i])
		}
		w, h, err := mediatool.GetImgSize(img)
		if err != nil {
			return nil, oops.Wrapf(err, "failed to get size of uploaded media %d", picIndexes[i])
		}
		thumbHash, err := mediatool.GetImageThumbHash(img)
		if err != nil {
			return nil, oops.Wrapf(err, "failed to get thumb hash of uploaded media %d", picIndexes[i])
		}
		work.Pictures[i] = &entity.CachedPicture{
			OrderIndex: uint(i),
			Original:   fmt.Sprintf("upload://sha256/%s%s", u.SHA256, u.Ext),
			Width:      uint(w),
			Height:     uint(h),
			Phash:      phash,
			ThumbHash:  thumbHash,
		}
	}
	for i, u := range vidUploads {
		work.Videos[i] = &entity.CachedVideo{
			OrderIndex: uint(i),
			URL:        fmt.Sprintf("upload://sha256/%s%s", u.SHA256, u.Ext),
			MimeType:   u.MimeType,
			Width:      u.Width,
			Height:     u.Height,
			Duration:   u.DurationMs,
		}
	}

	// Stage: Pre-publish duplicate detection on uploaded images.
	if policy != DedupPolicyIgnore && len(work.Pictures) > 0 {
		req.Hooks.stage(PublishStageDeduping, "正在检测重复图片...")
		needImageBytes := s.imseek != nil && s.imseek.Enabled()
		for i, pic := range work.Pictures {
			var rawBytes []byte
			if needImageBytes {
				rawBytes, err = os.ReadFile(picUploads[i].Path)
				if err != nil {
					if policy == DedupPolicyReject {
						return nil, oops.Wrapf(err, "read uploaded media %d for dedup", picIndexes[i])
					}
					log.Warn("read uploaded media for dedup failed", "index", picIndexes[i], "err", err)
					result.Warnings = append(result.Warnings, fmt.Sprintf("read media %d for dedup failed", picIndexes[i]))
					continue
				}
			}
			hits, dedupErr := s.searchSimilarForPicture(ctx, rawBytes, pic.Phash, uint(picIndexes[i]), pic.OrderIndex, sourceURL, pub, minScore, 20)
			if dedupErr != nil {
				if policy == DedupPolicyReject {
					return nil, oops.Wrapf(dedupErr, "dedup uploaded media %d failed", picIndexes[i])
				}
				log.Error("failed to find similar pictures", "index", picIndexes[i], "err", dedupErr)
				result.Warnings = append(result.Warnings, fmt.Sprintf("dedup media %d failed", picIndexes[i]))
				continue
			}
			result.SimilarPictures = append(result.SimilarPictures, hits...)
		}
		if policy == DedupPolicyReject && len(result.SimilarPictures) > 0 {
			return result, &DuplicateRejectError{Hits: result.SimilarPictures}
		}
	}

	// Track newly persisted storage artifacts & Telegram messages so they are cleaned up if DB commit fails.
	var (
		savedPicInfos       []shared.StorageInfo
		savedVideoDetails   []shared.StorageDetail
		postedChannelMsgIDs []int
		dbCommitted         bool
	)
	defer func() {
		if dbCommitted {
			return
		}
		rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if len(postedChannelMsgIDs) > 0 && pub != nil && pub.ChannelID() != 0 {
			if delErr := pub.DeleteMessages(rbCtx, pub.ChannelID(), postedChannelMsgIDs); delErr != nil {
				log.Warn("failed to rollback telegram channel messages after import failure", "chat_id", pub.ChannelID(), "message_ids", postedChannelMsgIDs, "reason", SanitizeUpstreamError("delete rollback failed", delErr))
			}
		}
		for _, info := range savedPicInfos {
			if delErr := s.StorageDeleteByInfo(rbCtx, info); delErr != nil {
				log.Warn("failed to rollback picture storage after import failure", "err", delErr)
			}
		}
		for _, detail := range savedVideoDetails {
			if delErr := s.StorageDelete(rbCtx, detail); delErr != nil {
				log.Warn("failed to rollback video storage after import failure", "err", delErr)
			}
		}
	}()

	// Stage: Persist uploaded images and videos to configured storages using artwork+upload scoped filenames
	// so separate artworks or duplicate files within one artwork never overwrite or delete each other's files.
	req.Hooks.stage(PublishStageStoring, "正在存储资源...")
	storageDir := path.Join("/", string(work.SourceType), resolvedArtist.StorageKey)
	for i, pic := range work.Pictures {
		u := picUploads[i]
		filename := fmt.Sprintf("%s_%s%s", awID.Hex(), u.ID, u.Ext)
		info, err := s.StorageSaveAllSize(ctx, u.Path, storageDir, filename)
		if err != nil {
			return nil, newPublishStageError(PublishStageStoring, "storage_failed", fmt.Sprintf("save picture %d to storage failed", picIndexes[i]), err)
		}
		if info == nil || info.Original == nil {
			return nil, newPublishStageError(PublishStageStoring, "storage_failed", "original storage backend is not configured for local media import", nil)
		}
		pic.StorageInfo = *info
		savedPicInfos = append(savedPicInfos, *info)
	}
	videoDir := path.Join(storageDir, "video")
	for i, video := range work.Videos {
		u := vidUploads[i]
		if err := func() error {
			f, err := os.Open(u.Path)
			if err != nil {
				return newPublishStageError(PublishStageStoring, "media_load_failed", fmt.Sprintf("open uploaded video %d failed", i), err)
			}
			defer f.Close()
			filename := fmt.Sprintf("%s_%s%s", awID.Hex(), u.ID, u.Ext)
			info, err := s.StorageSaveOriginal(ctx, f, videoDir, filename)
			if err != nil {
				return newPublishStageError(PublishStageStoring, "storage_failed", fmt.Sprintf("save video %d to storage failed", i), err)
			}
			if info == nil || info.IsZero() {
				return newPublishStageError(PublishStageStoring, "storage_failed", "original storage backend is not configured for local video import", nil)
			}
			video.OriginalStorage = *info
			savedVideoDetails = append(savedVideoDetails, *info)
			return nil
		}(); err != nil {
			return nil, err
		}
	}

	// Stage: AI Auto-tagging on uploaded images.
	if !req.SkipTagging && s.ShouldTagNewArtwork() && len(picUploads) > 0 {
		req.Hooks.stage(PublishStageTagging, "正在推理作品标签...")
		predictedSet := make(map[string]struct{})
		for i, u := range picUploads {
			if err := func() error {
				f, err := os.Open(u.Path)
				if err != nil {
					return oops.Wrapf(err, "open uploaded image for tagging")
				}
				defer f.Close()
				res, err := s.Tagger().Predict(ctx, f)
				if err != nil {
					return oops.Wrapf(err, "predict tags")
				}
				for tag := range res {
					if tag != "" {
						predictedSet[tag] = struct{}{}
					}
				}
				return nil
			}(); err != nil {
				log.Error("failed to predict tags for uploaded image", "err", err, "index", picIndexes[i])
				result.Warnings = append(result.Warnings, fmt.Sprintf("predict tags for media %d failed", picIndexes[i]))
			}
		}
		if len(predictedSet) > 0 {
			predictedTags := make([]string, 0, len(predictedSet))
			for tag := range predictedSet {
				predictedTags = append(predictedTags, tag)
			}
			slices.Sort(predictedTags)
			result.PredictedTags = predictedTags

			merged := make(map[string]struct{}, len(work.Tags)+len(predictedTags))
			for _, t := range work.Tags {
				if t != "" {
					merged[t] = struct{}{}
				}
			}
			for _, t := range predictedTags {
				merged[t] = struct{}{}
			}
			newTags := make([]string, 0, len(merged))
			for t := range merged {
				newTags = append(newTags, t)
			}
			slices.Sort(newTags)
			work.Tags = newTags
		}
	}

	// Stage: Optional Telegram channel broadcast (reads from ManyACG storage, zero external downloads).
	if wantTelegram {
		req.Hooks.stage(PublishStageTelegramPosting, "正在发布到频道...")
		metas, err := pub.PublishArtwork(ctx, work)
		if err != nil {
			return nil, newPublishStageError(PublishStageTelegramPosting, "telegram_publish_failed", "publish artwork to telegram channel failed", err)
		}
		if len(metas) == 0 {
			return nil, newPublishStageError(PublishStageTelegramPosting, "telegram_publish_failed", "telegram publisher returned no messages", nil)
		}
		for _, m := range metas {
			if m.MessageID > 0 {
				postedChannelMsgIDs = append(postedChannelMsgIDs, m.MessageID)
			}
		}
		applyPublishedMediaMeta(work, pub.BotID(), metas)
		result.Telegram = &TelegramPublishResult{
			Posted:   true,
			Messages: metas,
		}
	} else {
		result.Telegram = &TelegramPublishResult{Posted: false}
	}

	// Stage: Create Artwork in DB (detached from client cancel if Telegram messages were already sent).
	req.Hooks.stage(PublishStageCreating, "正在写入数据库...")
	dbCtx := ctx
	var dbCancel context.CancelFunc
	if result.Telegram != nil && result.Telegram.Posted {
		dbCtx, dbCancel = context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer dbCancel()
	}

	cmd := buildArtworkCreationCommand(awID, work, req.ForceUndelete)
	cmd.ArtistID = resolvedArtist.ArtistID
	cmd.ArtistType = resolvedArtist.ArtistType
	cmd.Artist.PreserveExistingName = resolvedArtist.PreserveExistingName
	ent, err := s.CreateArtwork(dbCtx, cmd)
	if err != nil {
		return nil, oops.Wrapf(err, "failed to create imported artwork in db")
	}
	dbCommitted = true
	log.Info("imported artwork", "id", ent.ID, "url", ent.SourceURL, "source_type", ent.SourceType, "pics", len(ent.Pictures), "videos", len(ent.Videos))

	createdEnt, err := s.GetArtworkByURL(dbCtx, effectiveSourceURL)
	if err != nil {
		createdEnt = ent
	}
	result.Artwork = createdEnt
	result.PublishStatus = "posted"

	// Stage: Refresh channel caption with canonical artwork ID and final tags.
	if result.Telegram != nil && result.Telegram.Posted && pub != nil && pub.Available() {
		req.Hooks.stage(PublishStageTelegramRecaptioning, "正在更新频道消息描述...")
		if err := pub.RefreshCaptionInChat(dbCtx, pub.ChannelID(), createdEnt); err != nil && !errors.Is(err, errs.ErrArtworkNotInChannel) {
			sanitized := SanitizeUpstreamError("recaption telegram channel message failed", err)
			log.Warn("failed to recaption imported artwork message", "url", effectiveSourceURL, "reason", sanitized)
			result.Warnings = append(result.Warnings, sanitized)
		}
	}

	// Consume staged uploads now that the artwork is committed.
	s.ConsumeUploads(dbCtx, store, uploads, claimToken)
	consumed = true

	return result, nil
}
