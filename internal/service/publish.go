package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gabriel-vasile/mimetype"
	"github.com/krau/ManyACG/internal/model/command"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/pkg/mediatool"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/krau/ManyACG/pkg/strutil"
	"github.com/samber/oops"
	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
)

type PublishStage string

const (
	PublishStageFetching             PublishStage = "fetching"
	PublishStageDeduping             PublishStage = "deduping"
	PublishStageStoring              PublishStage = "storing"
	PublishStageTagging              PublishStage = "tagging"
	PublishStageTelegramPosting      PublishStage = "telegram_posting"
	PublishStageCreating             PublishStage = "creating"
	PublishStageTelegramRecaptioning PublishStage = "telegram_recaptioning"
	PublishStageTelegramSending      PublishStage = "telegram_sending"
	PublishStageTelegramDeleting     PublishStage = "telegram_deleting"
	PublishStageCompleted            PublishStage = "completed"
)

type PublishedMediaType string

const (
	PublishedMediaTypePhoto  PublishedMediaType = "photo"
	PublishedMediaTypeUgoira PublishedMediaType = "ugoira"
	PublishedMediaTypeVideo  PublishedMediaType = "video"
)

type TelegramPublishedMedia struct {
	MediaType    PublishedMediaType `json:"media_type" msgpack:"media_type"`
	Index        int                `json:"index" msgpack:"index"`
	ChatID       int64              `json:"chat_id" msgpack:"chat_id"`
	MessageID    int                `json:"message_id" msgpack:"message_id"`
	MediaGroupID string             `json:"media_group_id,omitempty" msgpack:"media_group_id,omitempty"`
	FileID       string             `json:"file_id,omitempty" msgpack:"file_id,omitempty"`
	MessageURL   string             `json:"message_url,omitempty" msgpack:"message_url,omitempty"`
}

type TelegramPublishResult struct {
	Posted   bool                     `json:"posted" msgpack:"posted"`
	Messages []TelegramPublishedMedia `json:"messages,omitempty" msgpack:"messages,omitempty"`
}

type TelegramChatDeleteResult struct {
	ChatID            int64 `json:"chat_id"`
	DeletedMessageIDs []int `json:"deleted_message_ids"`
}

type TelegramChatError struct {
	ChatID     int64  `json:"chat_id"`
	MessageIDs []int  `json:"message_ids,omitempty"`
	Error      string `json:"error"`
}

type TelegramDeleteResult struct {
	Deleted     bool                       `json:"deleted"`
	Chats       []TelegramChatDeleteResult `json:"chats,omitempty"`
	FailedChats []TelegramChatError        `json:"failed_chats,omitempty"`
}

type TelegramRecaptionResult struct {
	Recaptioned bool                `json:"recaptioned"`
	ChatIDs     []int64             `json:"chat_ids,omitempty"`
	FailedChats []TelegramChatError `json:"failed_chats,omitempty"`
}

type TelegramSimilarPictureRef struct {
	MessageID  int    `json:"message_id,omitempty" msgpack:"message_id,omitempty"`
	MessageURL string `json:"message_url,omitempty" msgpack:"message_url,omitempty"`
}

// ChannelPublisher abstracts optional Telegram channel broadcasting
// so core publishing remains independent of any transport/chat SDK.
type ChannelPublisher interface {
	Available() bool
	ChannelID() int64
	BotID() int64
	ChannelMessageURL(messageID int) string
	PublishArtwork(ctx context.Context, artwork *entity.CachedArtworkData) ([]TelegramPublishedMedia, error)
	RefreshCaption(ctx context.Context, artwork *entity.Artwork) error
	RefreshCaptionInChat(ctx context.Context, chatID int64, artwork *entity.Artwork) error
	SendToChat(ctx context.Context, chatID int64, artwork shared.ArtworkLike) ([]TelegramPublishedMedia, error)
	DeleteMessages(ctx context.Context, chatID int64, messageIDs []int) error
}

type DedupPolicy string

const (
	DedupPolicyWarn   DedupPolicy = "warn"
	DedupPolicyIgnore DedupPolicy = "ignore"
	DedupPolicyReject DedupPolicy = "reject"
)

func ParseDedupPolicy(raw string) (DedupPolicy, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(DedupPolicyWarn):
		return DedupPolicyWarn, nil
	case string(DedupPolicyIgnore):
		return DedupPolicyIgnore, nil
	case string(DedupPolicyReject):
		return DedupPolicyReject, nil
	default:
		return "", fmt.Errorf("invalid dedup_policy %q (must be warn, ignore, or reject)", raw)
	}
}

type PublishHooks struct {
	OnStage func(stage PublishStage, detail string)
}

func (h *PublishHooks) stage(stage PublishStage, detail string) {
	if h != nil && h.OnStage != nil {
		h.OnStage(stage, detail)
	}
}

type PublishArtworkRequest struct {
	SourceURL string

	// 0-based picture selection (include and exclude are mutually exclusive).
	IncludePictureIndexes []int
	ExcludePictureIndexes []int
	SelectionExpr         string
	AutoExcludePromo      bool

	// Metadata overrides.
	Title       *string
	Description *string
	R18         *bool
	ReverseR18  bool
	Tags        *[]string // non-nil replaces source tags
	AddTags     []string
	RemoveTags  []string

	// Pipeline switches.
	ForceUndelete bool
	SkipTagging   bool
	SkipTelegram  bool
	SkipDedup     bool
	DedupPolicy   DedupPolicy
	DedupMinScore float32
	DryRun        bool

	Hooks *PublishHooks
}

type SimilarPictureHit struct {
	// SourcePictureIndex is the 0-based index in the original cached artwork.
	SourcePictureIndex uint `json:"source_picture_index" msgpack:"source_picture_index"`
	// PublishedPictureIndex is the 0-based index after picture selection filtering.
	PublishedPictureIndex uint                       `json:"published_picture_index" msgpack:"published_picture_index"`
	MatchedArtworkID      string                     `json:"matched_artwork_id" msgpack:"matched_artwork_id"`
	MatchedPictureID      string                     `json:"matched_picture_id" msgpack:"matched_picture_id"`
	MatchedTitle          string                     `json:"matched_title" msgpack:"matched_title"`
	MatchedSourceURL      string                     `json:"matched_source_url" msgpack:"matched_source_url"`
	MatchedOrderIndex     uint                       `json:"matched_order_index" msgpack:"matched_order_index"`
	Telegram              *TelegramSimilarPictureRef `json:"telegram,omitempty" msgpack:"telegram,omitempty"`
	Score                 float32                    `json:"score" msgpack:"score"`
	Source                string                     `json:"source" msgpack:"source"`
}

type PublishArtworkResult struct {
	Artwork           *entity.Artwork
	SourceURL         string
	SelectedCount     int
	TotalCount        int
	SelectedIndexes   []int // 0-based selected indexes in the original cached artwork
	ExcludedIndexes   []int // 0-based excluded indexes in the original cached artwork
	PredictedTags     []string
	Telegram          *TelegramPublishResult
	SimilarPictures   []SimilarPictureHit
	Warnings          []string
	DryRun            bool
	PublishStatus     string // "unposted", "posted", "deleted", "posting"
	WouldConflict     bool   // true in dry_run when a real publish would be rejected with 409
	ConflictCode      string // "already_exists", "deleted", "already_posting", "duplicate_rejected"
	ExistingArtworkID string
	DeletedAt         *time.Time
}

// PublishStageError wraps an upstream/pipeline stage failure with a machine-readable code
// and a sanitized message safe to return to authenticated admin callers and async job polls.
type PublishStageError struct {
	Stage   PublishStage
	Code    string
	Message string
	Cause   error
	Details map[string]any
}

func (e *PublishStageError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return e.Code
}

func (e *PublishStageError) Unwrap() error { return e.Cause }

var telegramTokenPattern = regexp.MustCompile(`bot\d+:[A-Za-z0-9_-]+`)

// SanitizeUpstreamError returns a concise, single-line error message with any Telegram bot tokens redacted.
func SanitizeUpstreamError(prefix string, err error) string {
	if err == nil {
		return prefix
	}
	raw := strings.TrimSpace(err.Error())
	raw = strings.ReplaceAll(raw, "\r", " ")
	raw = strings.ReplaceAll(raw, "\n", " ")
	raw = telegramTokenPattern.ReplaceAllString(raw, "bot<redacted>")
	const maxLen = 400
	if runes := []rune(raw); len(runes) > maxLen {
		raw = string(runes[:maxLen]) + "..."
	}
	if prefix == "" {
		return raw
	}
	if raw == "" {
		return prefix
	}
	return prefix + ": " + raw
}

func newPublishStageError(stage PublishStage, code, prefix string, cause error) error {
	return &PublishStageError{
		Stage:   stage,
		Code:    code,
		Message: SanitizeUpstreamError(prefix, cause),
		Cause:   cause,
	}
}

type AlreadyExistsError struct {
	Artwork *entity.Artwork
}

func (e *AlreadyExistsError) Error() string {
	if e.Artwork != nil {
		return fmt.Sprintf("%s: %s", errs.ErrArtworkAlreadyExist, e.Artwork.SourceURL)
	}
	return errs.ErrArtworkAlreadyExist.Error()
}

func (e *AlreadyExistsError) Unwrap() error { return errs.ErrArtworkAlreadyExist }

type DeletedArtworkError struct {
	Record *entity.DeletedRecord
}

func (e *DeletedArtworkError) Error() string {
	if e.Record != nil {
		return fmt.Sprintf("%s: %s", errs.ErrArtworkDeleted, e.Record.SourceURL)
	}
	return errs.ErrArtworkDeleted.Error()
}

func (e *DeletedArtworkError) Unwrap() error { return errs.ErrArtworkDeleted }

type DuplicateRejectError struct {
	Hits []SimilarPictureHit
}

func (e *DuplicateRejectError) Error() string {
	return fmt.Sprintf("%s: found %d similar picture(s)", errs.ErrArtworkDuplicate, len(e.Hits))
}

func (e *DuplicateRejectError) Unwrap() error { return errs.ErrArtworkDuplicate }

func (s *Service) acquirePublishSlot(ctx context.Context) error {
	if s.publishSem == nil {
		return nil
	}
	select {
	case s.publishSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) releasePublishSlot() {
	if s.publishSem != nil {
		<-s.publishSem
	}
}

func (s *Service) PublishArtwork(ctx context.Context, req PublishArtworkRequest) (*PublishArtworkResult, error) {
	sourceURL := s.FindSourceURL(req.SourceURL)
	if sourceURL == "" {
		return nil, errs.ErrUnsupportedSource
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

	// Fast pre-checks before fetching (skipped for dry_run so callers can still preview selection and dedup).
	if !req.DryRun {
		if existing, err := s.GetArtworkByURL(ctx, sourceURL); err == nil && existing != nil {
			return nil, &AlreadyExistsError{Artwork: existing}
		} else if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
			return nil, oops.Wrapf(err, "check existing artwork")
		}
		if !req.ForceUndelete {
			if delRec, err := s.GetDeletedByURL(ctx, sourceURL); err == nil && delRec != nil {
				return nil, &DeletedArtworkError{Record: delRec}
			} else if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
				return nil, oops.Wrapf(err, "check deleted artwork")
			}
		}
	}

	// Stage 1: Fetch / load cached artwork.
	req.Hooks.stage(PublishStageFetching, "正在获取作品信息...")
	cachedEnt, err := s.GetOrFetchCachedArtwork(ctx, sourceURL)
	if err != nil {
		return nil, newPublishStageError(PublishStageFetching, "source_fetch_failed", "fetch artwork from source failed", err)
	}
	sourceURL = cachedEnt.SourceURL

	// Check current DB status with the canonicalized source URL.
	existingArtwork, existingErr := s.GetArtworkByURL(ctx, sourceURL)
	if existingErr != nil && !errors.Is(existingErr, errs.ErrRecordNotFound) {
		return nil, oops.Wrapf(existingErr, "check existing artwork by canonical url")
	}
	var deletedRecord *entity.DeletedRecord
	if existingArtwork == nil {
		delRec, delErr := s.GetDeletedByURL(ctx, sourceURL)
		if delErr != nil && !errors.Is(delErr, errs.ErrRecordNotFound) {
			return nil, oops.Wrapf(delErr, "check deleted artwork by canonical url")
		}
		deletedRecord = delRec
	}

	if !req.DryRun {
		if existingArtwork != nil {
			return nil, &AlreadyExistsError{Artwork: existingArtwork}
		}
		if !req.ForceUndelete && deletedRecord != nil {
			return nil, &DeletedArtworkError{Record: deletedRecord}
		}
	}

	origData := cachedEnt.Artwork.Data()
	if origData == nil {
		return nil, oops.New("cached artwork data is nil")
	}
	totalPics := len(origData.Pictures)

	// Resolve picture selection and track each selected picture's original 0-based cached index.
	excluded, exprReverseR18, err := ResolvePictureSelection(
		origData.Pictures,
		req.IncludePictureIndexes,
		req.ExcludePictureIndexes,
		req.SelectionExpr,
		req.AutoExcludePromo,
	)
	if err != nil {
		return nil, err
	}

	exclMap := excludedSet(excluded, totalPics)
	origPicIndexes := make([]uint, 0, totalPics-len(exclMap))
	selectedIndexes := make([]int, 0, totalPics-len(exclMap))
	for i := range origData.Pictures {
		if _, skip := exclMap[i]; skip {
			continue
		}
		origPicIndexes = append(origPicIndexes, uint(i))
		selectedIndexes = append(selectedIndexes, i)
	}

	work := cloneCachedArtworkData(origData)
	if len(excluded) > 0 {
		work, err = FilterCachedArtworkPictures(work, excluded)
		if err != nil {
			return nil, err
		}
	}
	if work.MediasCount() == 0 {
		return nil, oops.New("artwork contains no publishable media")
	}

	// Apply metadata overrides.
	applyMetadataOverrides(work, req, exprReverseR18)

	// Check Telegram publisher availability.
	pub := s.ChannelPublisher()
	wantTelegram := !req.SkipTelegram
	if !req.DryRun && wantTelegram && (pub == nil || !pub.Available()) {
		return nil, errs.ErrChannelUnavailable
	}

	result := &PublishArtworkResult{
		SourceURL:       sourceURL,
		SelectedCount:   len(work.Pictures),
		TotalCount:      totalPics,
		SelectedIndexes: selectedIndexes,
		ExcludedIndexes: excluded,
		DryRun:          req.DryRun,
		PublishStatus:   "unposted",
	}

	// Dry-run stops before claiming posting state or writing storage/channel/DB,
	// and reports status/conflicts without aborting preview.
	if req.DryRun {
		switch {
		case existingArtwork != nil:
			result.PublishStatus = "posted"
			result.ExistingArtworkID = existingArtwork.ID.Hex()
			result.WouldConflict = true
			result.ConflictCode = "already_exists"
		case cachedEnt.Status == shared.ArtworkStatusPosting:
			result.PublishStatus = "posting"
			result.WouldConflict = true
			result.ConflictCode = "already_posting"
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
		if policy != DedupPolicyIgnore && len(work.Pictures) > 0 {
			req.Hooks.stage(PublishStageDeduping, "正在预检重复图片...")
			hits, warn := s.dedupCachedPictures(ctx, work.Pictures, origPicIndexes, sourceURL, pub, minScore, 20)
			result.SimilarPictures = hits
			if len(warn) > 0 {
				result.Warnings = append(result.Warnings, warn...)
			}
			if policy == DedupPolicyReject && len(hits) > 0 && !result.WouldConflict {
				result.WouldConflict = true
				result.ConflictCode = "duplicate_rejected"
			}
		}
		return result, nil
	}

	// Acquire global publish concurrency slot and shared per-URL guard (prevents concurrent ImportArtwork race).
	if err := s.acquirePublishSlot(ctx); err != nil {
		return nil, err
	}
	defer s.releasePublishSlot()

	if !s.claimImportURL(sourceURL) {
		return nil, errs.ErrArtworkPosting
	}
	defer s.releaseImportURL(sourceURL)

	// Atomically claim cached artwork for posting (CAS cached -> posting).
	claimed, err := s.repos.CachedArtwork().TryMarkPosting(ctx, sourceURL)
	if err != nil {
		return nil, oops.Wrapf(err, "claim cached artwork for posting")
	}
	if !claimed {
		existing, getErr := s.GetArtworkByURL(ctx, sourceURL)
		if getErr == nil && existing != nil {
			return nil, &AlreadyExistsError{Artwork: existing}
		}
		if getErr != nil && !errors.Is(getErr, errs.ErrRecordNotFound) {
			return nil, oops.Wrapf(getErr, "check existing artwork before claiming publish lock")
		}
		latest, getErr := s.repos.CachedArtwork().GetCachedArtworkByURL(ctx, sourceURL)
		if getErr != nil {
			if errors.Is(getErr, errs.ErrRecordNotFound) {
				return nil, errs.ErrArtworkPosting
			}
			return nil, oops.Wrapf(getErr, "reload cached artwork status")
		}
		if latest != nil && latest.Status == shared.ArtworkStatusPosted {
			// Artwork was deleted earlier while cached status stayed "posted";
			// transition posted -> posting atomically iff no artwork row exists in DB.
			claimed, err = s.repos.CachedArtwork().TryMarkPostingFrom(ctx, sourceURL, shared.ArtworkStatusPosted)
			if err != nil {
				return nil, oops.Wrapf(err, "atomic re-claim posted cached artwork")
			}
			if !claimed {
				if existing, recheckErr := s.GetArtworkByURL(ctx, sourceURL); recheckErr == nil && existing != nil {
					return nil, &AlreadyExistsError{Artwork: existing}
				} else if recheckErr != nil && !errors.Is(recheckErr, errs.ErrRecordNotFound) {
					return nil, oops.Wrapf(recheckErr, "recheck existing artwork after claim conflict")
				}
			}
		}
		if !claimed {
			return nil, errs.ErrArtworkPosting
		}
	}

	posted := false
	defer func() {
		if !posted {
			rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			// Conditional rollback (WHERE status = 'posting') cannot clobber a committed 'posted' state.
			if rbErr := s.repos.CachedArtwork().RollbackPosting(rbCtx, sourceURL); rbErr != nil {
				log.Error("failed to rollback cached artwork status", "url", sourceURL, "err", rbErr)
			}
		}
	}()

	// Download & decode pictures first so pre-publish dedup can reject before uploading to storage.
	req.Hooks.stage(PublishStageStoring, "正在下载并校验媒体...")
	type downloadedPicture struct {
		path string
		ext  string
	}
	downloadedPics := make([]downloadedPicture, len(work.Pictures))
	picClosers := make([]func() error, 0, len(work.Pictures))
	closeDownloadedPics := func() {
		for _, closeFn := range picClosers {
			_ = closeFn()
		}
		picClosers = nil
	}
	defer closeDownloadedPics()

	for i, pic := range work.Pictures {
		file, img, dlErr := s.DownloadAndDecodePicture(ctx, pic.Original)
		if dlErr != nil {
			return nil, newPublishStageError(PublishStageStoring, "media_load_failed", fmt.Sprintf("load picture %d failed", i), dlErr)
		}
		picClosers = append(picClosers, file.Close)

		if pic.Phash == "" {
			phash, err := mediatool.GetImagePhash(img)
			if err != nil {
				return nil, oops.Wrapf(err, "failed to get phash of picture %d", i)
			}
			pic.Phash = phash
		}
		if pic.Width == 0 || pic.Height == 0 {
			w, h, err := mediatool.GetImgSize(img)
			if err != nil {
				return nil, oops.Wrapf(err, "failed to get size of picture %d", i)
			}
			pic.Width = uint(w)
			pic.Height = uint(h)
		}
		if pic.ThumbHash == "" {
			thumbHash, err := mediatool.GetImageThumbHash(img)
			if err != nil {
				return nil, oops.Wrapf(err, "failed to get thumb hash of picture %d", i)
			}
			pic.ThumbHash = thumbHash
		}
		ext, err := strutil.GetFileExtFromURL(pic.Original)
		if err != nil {
			mtype, err := mimetype.DetectFile(file.Name())
			if err != nil {
				return nil, oops.Wrapf(err, "failed to detect mime type for picture %d", i)
			}
			ext = mtype.Extension()
		}
		downloadedPics[i] = downloadedPicture{path: file.Name(), ext: ext}
	}

	// Pre-publish duplicate detection (runs before permanent storage & channel broadcast).
	if policy != DedupPolicyIgnore && len(work.Pictures) > 0 {
		req.Hooks.stage(PublishStageDeduping, "正在检测重复图片...")
		needImageBytes := s.imseek != nil && s.imseek.Enabled()
		for i, pic := range work.Pictures {
			var rawBytes []byte
			if needImageBytes {
				var readErr error
				rawBytes, readErr = os.ReadFile(downloadedPics[i].path)
				if readErr != nil {
					if policy == DedupPolicyReject {
						return nil, oops.Wrapf(readErr, "read picture %d for dedup", i)
					}
					warn := fmt.Sprintf("read picture %d for dedup failed: %v", i, readErr)
					log.Warn(warn)
					result.Warnings = append(result.Warnings, warn)
					continue
				}
			}
			origIdx := pic.OrderIndex
			if i < len(origPicIndexes) {
				origIdx = origPicIndexes[i]
			}
			hits, err := s.searchSimilarForPicture(ctx, rawBytes, pic.Phash, origIdx, pic.OrderIndex, sourceURL, pub, minScore, 20)
			if err != nil {
				if policy == DedupPolicyReject {
					return nil, oops.Wrapf(err, "dedup picture %d failed", i)
				}
				warn := fmt.Sprintf("dedup picture %d failed: %v", i, err)
				log.Error("failed to find similar pictures", "index", i, "err", err)
				result.Warnings = append(result.Warnings, warn)
				continue
			}
			result.SimilarPictures = append(result.SimilarPictures, hits...)
		}
		if policy == DedupPolicyReject && len(result.SimilarPictures) > 0 {
			return result, &DuplicateRejectError{Hits: result.SimilarPictures}
		}
	}

	// Persist pictures, ugoiras, and videos to configured storages.
	req.Hooks.stage(PublishStageStoring, "正在存储资源...")
	for i, pic := range work.Pictures {
		filename := fmt.Sprintf("%s%s", strutil.MD5Hash(pic.Original), downloadedPics[i].ext)
		info, err := s.StorageSaveAllSize(ctx, downloadedPics[i].path, fmt.Sprintf("/%s/%s", work.SourceType, work.Artist.UID), filename)
		if err != nil {
			return nil, newPublishStageError(PublishStageStoring, "storage_failed", fmt.Sprintf("save picture %d to storage failed", i), err)
		}
		if info != nil {
			pic.StorageInfo = *info
		}
	}
	for _, ugoira := range work.UgoiraMetas {
		if err := func() error {
			origZip := ugoira.MetaData.OriginalZip
			file, err := s.DownloadOriginFile(ctx, origZip)
			if err != nil {
				return newPublishStageError(PublishStageStoring, "media_download_failed", "download ugoira zip failed", err)
			}
			defer file.Close()
			filename := fmt.Sprintf("%s.zip", strutil.MD5Hash(origZip))
			info, err := s.StorageSaveOriginal(ctx, file, fmt.Sprintf("/%s/%s/ugoira", work.SourceType, work.Artist.UID), filename)
			if err != nil {
				return newPublishStageError(PublishStageStoring, "storage_failed", "save ugoira zip to storage failed", err)
			}
			ugoira.OriginalStorage = *info
			return nil
		}(); err != nil {
			return nil, err
		}
	}
	for _, video := range work.Videos {
		if err := func() error {
			file, err := s.DownloadOriginFile(ctx, video.URL)
			if err != nil {
				return newPublishStageError(PublishStageStoring, "media_download_failed", "download video failed", err)
			}
			defer file.Close()
			ext, err := strutil.GetFileExtFromURL(video.URL)
			if err != nil {
				mtype, err := mimetype.DetectFile(file.Name())
				if err != nil {
					return oops.Wrapf(err, "failed to detect mime type for video")
				}
				ext = mtype.Extension()
			}
			filename := fmt.Sprintf("%s%s", strutil.MD5Hash(video.URL), ext)
			info, err := s.StorageSaveOriginal(ctx, file, fmt.Sprintf("/%s/%s/video", work.SourceType, work.Artist.UID), filename)
			if err != nil {
				return newPublishStageError(PublishStageStoring, "storage_failed", "save video to storage failed", err)
			}
			if info != nil {
				video.OriginalStorage = *info
			}
			return nil
		}(); err != nil {
			return nil, err
		}
	}

	// Stage: AI Auto-tagging.
	if !req.SkipTagging && s.ShouldTagNewArtwork() {
		req.Hooks.stage(PublishStageTagging, "正在推理作品标签...")
		log.Info("predicting artwork tags before creation", "url", work.SourceURL, "title", work.Title)
		predictedSet := make(map[string]struct{})
		for i, pic := range work.Pictures {
			if err := func() error {
				file, err := os.Open(downloadedPics[i].path)
				if err != nil {
					return oops.Wrapf(err, "open picture for tagging")
				}
				defer file.Close()
				res, err := s.Tagger().Predict(ctx, file)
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
				warn := fmt.Sprintf("predict tags for picture %d failed: %v", i, err)
				log.Error("failed to predict tags for picture", "err", err, "index", i, "url", pic.Original)
				result.Warnings = append(result.Warnings, warn)
			}
		}
		if len(predictedSet) > 0 {
			predictedTags := make([]string, 0, len(predictedSet))
			for tag := range predictedSet {
				predictedTags = append(predictedTags, tag)
			}
			slices.Sort(predictedTags)
			result.PredictedTags = predictedTags

			removeSet := make(map[string]struct{}, len(req.RemoveTags))
			for _, t := range req.RemoveTags {
				removeSet[strings.TrimPrefix(strings.TrimSpace(t), "#")] = struct{}{}
			}
			merged := make(map[string]struct{}, len(work.Tags)+len(predictedTags))
			for _, t := range work.Tags {
				if t != "" {
					merged[t] = struct{}{}
				}
			}
			for _, t := range predictedTags {
				if _, drop := removeSet[t]; !drop {
					merged[t] = struct{}{}
				}
			}
			newTags := make([]string, 0, len(merged))
			for t := range merged {
				newTags = append(newTags, t)
			}
			slices.Sort(newTags)
			work.Tags = newTags
			log.Info("predicted tags merged", "url", work.SourceURL, "predicted", len(predictedTags), "total", len(newTags))
		}
	}

	// Release open download file descriptors before slow channel broadcast & DB writes.
	closeDownloadedPics()

	// Merge storage updates into the full cached artwork without dropping excluded pictures.
	storageSaveCtx, storageSaveCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	s.mergeAndSaveCachedArtwork(storageSaveCtx, sourceURL, work, false)
	storageSaveCancel()

	// Stage: Optional Telegram channel broadcast with fingerprint-verified idempotency.
	if wantTelegram {
		req.Hooks.stage(PublishStageTelegramPosting, "正在发布到频道...")
		fp := channelPublishFingerprint(work, pub.ChannelID())
		if existingMsgs, ok := existingChannelMessages(work, pub, fp); ok {
			result.Telegram = &TelegramPublishResult{
				Posted:   true,
				Messages: existingMsgs,
			}
			result.Warnings = append(result.Warnings, "reused existing telegram channel messages from previous attempt")
			log.Info("reusing existing telegram channel messages for retry", "url", sourceURL, "count", len(existingMsgs))
		} else {
			metas, err := pub.PublishArtwork(ctx, work)
			if err != nil {
				return nil, newPublishStageError(PublishStageTelegramPosting, "telegram_publish_failed", "publish artwork to telegram channel failed", err)
			}
			if len(metas) == 0 {
				return nil, newPublishStageError(PublishStageTelegramPosting, "telegram_publish_failed", "telegram publisher returned no messages", nil)
			}
			applyPublishedMediaMeta(work, pub.BotID(), metas)
			work.ChannelPublishFingerprint = fp
			result.Telegram = &TelegramPublishResult{
				Posted:   true,
				Messages: metas,
			}
			// Persist TelegramInfo + fingerprint with a detached timeout context so cancellation
			// right after channel broadcast cannot drop idempotency metadata.
			metaSaveCtx, metaSaveCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			s.mergeAndSaveCachedArtwork(metaSaveCtx, sourceURL, work, true)
			metaSaveCancel()
		}
	}

	// Stage: Create artwork record in DB (also deletes DeletedRecord when ForceUndelete=true,
	// sets CachedArtwork status = posted, and fires EventBus).
	req.Hooks.stage(PublishStageCreating, "正在写入数据库...")
	awID, err := ouid.FromObjectIDHex(work.ID)
	if err != nil {
		awID = ouid.New()
	}
	ent, err := s.CreateArtwork(ctx, buildArtworkCreationCommand(awID, work, req.ForceUndelete))
	if err != nil {
		return nil, oops.Wrapf(err, "failed to create artwork in db")
	}
	posted = true
	log.Info("created artwork", "id", ent.ID, "url", ent.SourceURL, "title", ent.Title, "pics", len(ent.Pictures))

	createdEnt, err := s.GetArtworkByURL(ctx, sourceURL)
	if err != nil {
		createdEnt = ent
	}
	result.Artwork = createdEnt
	result.PublishStatus = "posted"

	// Stage: Recaption Telegram channel message with canonical artwork ID and resolved tags.
	if result.Telegram != nil && result.Telegram.Posted && pub != nil && pub.Available() {
		req.Hooks.stage(PublishStageTelegramRecaptioning, "正在更新频道消息描述...")
		if err := pub.RefreshCaptionInChat(ctx, pub.ChannelID(), createdEnt); err != nil && !errors.Is(err, errs.ErrArtworkNotInChannel) {
			warn := fmt.Sprintf("recaption telegram channel message failed: %v", err)
			log.Warn("failed to recaption posted artwork message", "url", sourceURL, "err", err)
			result.Warnings = append(result.Warnings, warn)
		}
	}

	return result, nil
}

// DedupCachedArtwork runs visual/phash duplicate search on selected (or first) pictures of a cached artwork.
func (s *Service) DedupCachedArtwork(
	ctx context.Context,
	sourceURL string,
	pictureIndexes []int,
	checkAll bool,
	limit int,
	minScore float32,
) (string, map[int][]SimilarPictureHit, error) {
	sourceURL = s.FindSourceURL(sourceURL)
	if sourceURL == "" {
		return "", nil, errs.ErrUnsupportedSource
	}
	cachedEnt, err := s.GetOrFetchCachedArtwork(ctx, sourceURL)
	if err != nil {
		return "", nil, err
	}
	data := cachedEnt.Artwork.Data()
	if data == nil || len(data.Pictures) == 0 {
		return cachedEnt.SourceURL, map[int][]SimilarPictureHit{}, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if minScore <= 0 {
		minScore = DefaultDedupMinScore
	}

	indexes := make([]int, 0)
	if checkAll {
		for i := range data.Pictures {
			indexes = append(indexes, i)
		}
	} else if len(pictureIndexes) == 0 {
		indexes = append(indexes, 0)
	} else {
		seen := make(map[int]struct{}, len(pictureIndexes))
		for _, idx := range pictureIndexes {
			if idx < 0 || idx >= len(data.Pictures) {
				return "", nil, fmt.Errorf("%w: picture index %d out of range [0, %d)", errs.ErrInvalidPictureSelection, idx, len(data.Pictures))
			}
			if _, ok := seen[idx]; ok {
				continue
			}
			seen[idx] = struct{}{}
			indexes = append(indexes, idx)
		}
	}

	pub := s.ChannelPublisher()
	results := make(map[int][]SimilarPictureHit, len(indexes))
	for _, idx := range indexes {
		pic := data.Pictures[idx]
		file, err := s.DownloadOriginFile(ctx, pic.Original)
		if err != nil {
			return "", nil, oops.Wrapf(err, "download picture %d for dedup", idx)
		}
		raw, readErr := os.ReadFile(file.Name())
		_ = file.Close()
		if readErr != nil {
			return "", nil, oops.Wrapf(readErr, "read picture %d for dedup", idx)
		}
		hits, err := s.searchSimilarForPicture(ctx, raw, pic.Phash, uint(idx), uint(idx), cachedEnt.SourceURL, pub, minScore, limit)
		if err != nil {
			return "", nil, err
		}
		results[idx] = hits
	}
	return cachedEnt.SourceURL, results, nil
}

func (s *Service) dedupCachedPictures(
	ctx context.Context,
	pics []*entity.CachedPicture,
	origIndexes []uint,
	sourceURL string,
	pub ChannelPublisher,
	minScore float32,
	limit int,
) ([]SimilarPictureHit, []string) {
	var allHits []SimilarPictureHit
	var warnings []string
	for i, pic := range pics {
		file, err := s.DownloadOriginFile(ctx, pic.Original)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("download picture %d for dedup failed: %v", i, err))
			continue
		}
		data, readErr := os.ReadFile(file.Name())
		_ = file.Close()
		if readErr != nil {
			warnings = append(warnings, fmt.Sprintf("read picture %d for dedup failed: %v", i, readErr))
			continue
		}
		origIdx := pic.OrderIndex
		if i < len(origIndexes) {
			origIdx = origIndexes[i]
		}
		hits, err := s.searchSimilarForPicture(ctx, data, pic.Phash, origIdx, pic.OrderIndex, sourceURL, pub, minScore, limit)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("dedup picture %d failed: %v", i, err))
			continue
		}
		allHits = append(allHits, hits...)
	}
	return allHits, warnings
}

func (s *Service) searchSimilarForPicture(
	ctx context.Context,
	imageBytes []byte,
	precomputedPhash string,
	sourceIndex uint,
	publishedIndex uint,
	sourceURL string,
	pub ChannelPublisher,
	minScore float32,
	limit int,
) ([]SimilarPictureHit, error) {
	hits, err := s.SearchPicturesByPhashOrImage(ctx, imageBytes, precomputedPhash, 10, limit, minScore)
	if err != nil {
		return nil, err
	}
	out := make([]SimilarPictureHit, 0, len(hits))
	for _, h := range hits {
		if h.Picture == nil || h.Picture.Artwork == nil {
			continue
		}
		if h.Picture.Artwork.SourceURL == sourceURL {
			continue
		}
		item := SimilarPictureHit{
			SourcePictureIndex:    sourceIndex,
			PublishedPictureIndex: publishedIndex,
			MatchedArtworkID:      h.Picture.ArtworkID.Hex(),
			MatchedPictureID:      h.Picture.ID.Hex(),
			MatchedTitle:          h.Picture.Artwork.Title,
			MatchedSourceURL:      h.Picture.Artwork.SourceURL,
			MatchedOrderIndex:     h.Picture.OrderIndex,
			Score:                 h.Score,
			Source:                h.Source,
		}
		if pub != nil && pub.Available() {
			if msgID := h.Picture.TelegramInfo.Data().MessageID(pub.ChannelID()); msgID != 0 {
				item.Telegram = &TelegramSimilarPictureRef{
					MessageID:  msgID,
					MessageURL: pub.ChannelMessageURL(msgID),
				}
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func cloneCachedArtworkData(src *entity.CachedArtworkData) *entity.CachedArtworkData {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Artist != nil {
		a := *src.Artist
		cp.Artist = &a
	}
	if src.Tags != nil {
		cp.Tags = slices.Clone(src.Tags)
	}
	if len(src.Pictures) > 0 {
		cp.Pictures = make([]*entity.CachedPicture, len(src.Pictures))
		for i, p := range src.Pictures {
			if p != nil {
				pc := *p
				cp.Pictures[i] = &pc
			}
		}
	}
	if len(src.UgoiraMetas) > 0 {
		cp.UgoiraMetas = make([]*entity.CachedUgoiraMeta, len(src.UgoiraMetas))
		for i, u := range src.UgoiraMetas {
			if u != nil {
				uc := *u
				cp.UgoiraMetas[i] = &uc
			}
		}
	}
	if len(src.Videos) > 0 {
		cp.Videos = make([]*entity.CachedVideo, len(src.Videos))
		for i, v := range src.Videos {
			if v != nil {
				vc := *v
				cp.Videos[i] = &vc
			}
		}
	}
	return &cp
}

func applyMetadataOverrides(work *entity.CachedArtworkData, req PublishArtworkRequest, exprReverseR18 bool) {
	if req.Title != nil {
		work.Title = strings.TrimSpace(*req.Title)
	}
	if req.Description != nil {
		work.Description = *req.Description
	}
	if req.R18 != nil {
		work.R18 = *req.R18
	} else if req.ReverseR18 || exprReverseR18 {
		work.R18 = !work.R18
	}

	var baseTags []string
	if req.Tags != nil {
		baseTags = slices.Clone(*req.Tags)
	} else {
		baseTags = slices.Clone(work.Tags)
	}
	if len(req.AddTags) > 0 {
		baseTags = append(baseTags, req.AddTags...)
	}
	removeSet := make(map[string]struct{}, len(req.RemoveTags))
	for _, t := range req.RemoveTags {
		cleaned := strings.TrimPrefix(strings.TrimSpace(t), "#")
		if cleaned != "" {
			removeSet[cleaned] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(baseTags))
	finalTags := make([]string, 0, len(baseTags))
	for _, raw := range baseTags {
		tag := strings.TrimPrefix(strings.TrimSpace(raw), "#")
		if tag == "" {
			continue
		}
		if _, drop := removeSet[tag]; drop {
			continue
		}
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		finalTags = append(finalTags, tag)
	}
	work.Tags = finalTags
}

// channelPublishFingerprint uniquely identifies the channel, spoiler flag, and exact ordered media set
// so retry idempotency only reuses prior channel messages when the selection and R18 spoiler match.
func channelPublishFingerprint(work *entity.CachedArtworkData, channelID int64) string {
	var b strings.Builder
	fmt.Fprintf(&b, "ch=%d|r18=%t", channelID, work.R18)
	for _, pic := range work.Pictures {
		b.WriteString("|p:")
		b.WriteString(pic.Original)
	}
	if mediatool.FFmpegAvailable() {
		for _, u := range work.UgoiraMetas {
			b.WriteString("|u:")
			b.WriteString(u.MetaData.OriginalZip)
		}
	}
	for _, v := range work.Videos {
		b.WriteString("|v:")
		b.WriteString(v.URL)
	}
	return strutil.MD5Hash(b.String())
}

func existingChannelMessages(work *entity.CachedArtworkData, pub ChannelPublisher, expectedFingerprint string) ([]TelegramPublishedMedia, bool) {
	if pub == nil || !pub.Available() || pub.ChannelID() == 0 {
		return nil, false
	}
	if expectedFingerprint == "" || work.ChannelPublishFingerprint != expectedFingerprint {
		return nil, false
	}
	channelID := pub.ChannelID()
	botID := pub.BotID()
	includeUgoira := mediatool.FFmpegAvailable() && len(work.UgoiraMetas) > 0
	total := len(work.Pictures) + len(work.Videos)
	if includeUgoira {
		total += len(work.UgoiraMetas)
	}
	if total == 0 {
		return nil, false
	}

	metas := make([]TelegramPublishedMedia, 0, total)
	for i, pic := range work.Pictures {
		msgID := pic.TelegramInfo.MessageID(channelID)
		if msgID == 0 {
			return nil, false
		}
		msg := pic.TelegramInfo.Messages[channelID]
		metas = append(metas, TelegramPublishedMedia{
			MediaType:    PublishedMediaTypePhoto,
			Index:        i,
			ChatID:       channelID,
			MessageID:    msgID,
			MediaGroupID: msg.MediaGroupID,
			FileID:       pic.TelegramInfo.PhotoFileID(botID),
			MessageURL:   pub.ChannelMessageURL(msgID),
		})
	}
	if includeUgoira {
		for i, u := range work.UgoiraMetas {
			msgID := u.TelegramInfo.MessageID(channelID)
			if msgID == 0 {
				return nil, false
			}
			msg := u.TelegramInfo.Messages[channelID]
			metas = append(metas, TelegramPublishedMedia{
				MediaType:    PublishedMediaTypeUgoira,
				Index:        i,
				ChatID:       channelID,
				MessageID:    msgID,
				MediaGroupID: msg.MediaGroupID,
				FileID:       u.TelegramInfo.VideoFileID(botID),
				MessageURL:   pub.ChannelMessageURL(msgID),
			})
		}
	}
	for i, v := range work.Videos {
		msgID := v.TelegramInfo.MessageID(channelID)
		if msgID == 0 {
			return nil, false
		}
		msg := v.TelegramInfo.Messages[channelID]
		metas = append(metas, TelegramPublishedMedia{
			MediaType:    PublishedMediaTypeVideo,
			Index:        i,
			ChatID:       channelID,
			MessageID:    msgID,
			MediaGroupID: msg.MediaGroupID,
			FileID:       v.TelegramInfo.VideoFileID(botID),
			MessageURL:   pub.ChannelMessageURL(msgID),
		})
	}
	return metas, true
}

func applyPublishedMediaMeta(work *entity.CachedArtworkData, botID int64, metas []TelegramPublishedMedia) {
	for _, meta := range metas {
		switch meta.MediaType {
		case PublishedMediaTypePhoto:
			if meta.Index < 0 || meta.Index >= len(work.Pictures) {
				continue
			}
			tg := work.Pictures[meta.Index].TelegramInfo
			tg.SetMessage(meta.ChatID, meta.MessageID, meta.MediaGroupID)
			if botID != 0 && meta.FileID != "" {
				tg.SetFileID(botID, shared.TelegramMediaTypePhoto, meta.FileID)
			}
			work.Pictures[meta.Index].TelegramInfo = tg
		case PublishedMediaTypeUgoira:
			if meta.Index < 0 || meta.Index >= len(work.UgoiraMetas) {
				continue
			}
			tg := work.UgoiraMetas[meta.Index].TelegramInfo
			tg.SetMessage(meta.ChatID, meta.MessageID, meta.MediaGroupID)
			if botID != 0 && meta.FileID != "" {
				tg.SetFileID(botID, shared.TelegramMediaTypeVideo, meta.FileID)
			}
			work.UgoiraMetas[meta.Index].TelegramInfo = tg
		case PublishedMediaTypeVideo:
			if meta.Index < 0 || meta.Index >= len(work.Videos) {
				continue
			}
			tg := work.Videos[meta.Index].TelegramInfo
			tg.SetMessage(meta.ChatID, meta.MessageID, meta.MediaGroupID)
			if botID != 0 && meta.FileID != "" {
				tg.SetFileID(botID, shared.TelegramMediaTypeVideo, meta.FileID)
			}
			work.Videos[meta.Index].TelegramInfo = tg
		}
	}
}

func (s *Service) mergeAndSaveCachedArtwork(ctx context.Context, sourceURL string, work *entity.CachedArtworkData, updateFingerprint bool) {
	cachedEnt, err := s.repos.CachedArtwork().GetCachedArtworkByURL(ctx, sourceURL)
	if err != nil || cachedEnt == nil {
		log.Warn("failed to reload cached artwork for merge", "url", sourceURL, "err", err)
		return
	}
	full := cachedEnt.Artwork.Data()
	if full == nil {
		return
	}
	if updateFingerprint {
		full.ChannelPublishFingerprint = work.ChannelPublishFingerprint
	}
	workPics := make(map[string]*entity.CachedPicture, len(work.Pictures))
	for _, p := range work.Pictures {
		if p != nil {
			workPics[p.Original] = p
		}
	}
	for _, p := range full.Pictures {
		if p == nil {
			continue
		}
		wp, ok := workPics[p.Original]
		if !ok {
			continue
		}
		if wp.Phash != "" {
			p.Phash = wp.Phash
		}
		if wp.ThumbHash != "" {
			p.ThumbHash = wp.ThumbHash
		}
		if wp.Width > 0 {
			p.Width = wp.Width
		}
		if wp.Height > 0 {
			p.Height = wp.Height
		}
		if wp.StorageInfo != shared.ZeroStorageInfo {
			p.StorageInfo = wp.StorageInfo
		}
		if !wp.TelegramInfo.IsZero() {
			p.TelegramInfo.MergeFrom(&wp.TelegramInfo)
		}
	}
	workUgoiras := make(map[string]*entity.CachedUgoiraMeta, len(work.UgoiraMetas))
	for _, u := range work.UgoiraMetas {
		if u != nil {
			workUgoiras[u.MetaData.OriginalZip] = u
		}
	}
	for _, u := range full.UgoiraMetas {
		if u == nil {
			continue
		}
		wu, ok := workUgoiras[u.MetaData.OriginalZip]
		if !ok {
			continue
		}
		if !wu.OriginalStorage.IsZero() {
			u.OriginalStorage = wu.OriginalStorage
		}
		if !wu.TelegramInfo.IsZero() {
			u.TelegramInfo.MergeFrom(&wu.TelegramInfo)
		}
	}
	workVideos := make(map[string]*entity.CachedVideo, len(work.Videos))
	for _, v := range work.Videos {
		if v != nil {
			workVideos[v.URL] = v
		}
	}
	for _, v := range full.Videos {
		if v == nil {
			continue
		}
		wv, ok := workVideos[v.URL]
		if !ok {
			continue
		}
		if !wv.OriginalStorage.IsZero() {
			v.OriginalStorage = wv.OriginalStorage
		}
		if !wv.TelegramInfo.IsZero() {
			v.TelegramInfo.MergeFrom(&wv.TelegramInfo)
		}
	}
	cachedEnt.Artwork = datatypes.NewJSONType(full)
	if _, err := s.repos.CachedArtwork().SaveCachedArtwork(ctx, cachedEnt); err != nil {
		log.Warn("failed to save merged cached artwork", "url", sourceURL, "err", err)
	}
}

// MergeCachedArtworkTelegramFileIDs writes Telegram FileIDs returned by a full-artwork send
// back into CachedArtwork so subsequent sends or publishes can reuse uploaded media.
func (s *Service) MergeCachedArtworkTelegramFileIDs(ctx context.Context, sourceURL string, botID int64, metas []TelegramPublishedMedia) error {
	if botID == 0 || len(metas) == 0 {
		return nil
	}
	cachedEnt, err := s.repos.CachedArtwork().GetCachedArtworkByURL(ctx, sourceURL)
	if err != nil {
		return err
	}
	data := cachedEnt.Artwork.Data()
	if data == nil {
		return nil
	}
	changed := false
	for _, meta := range metas {
		if meta.FileID == "" || meta.Index < 0 {
			continue
		}
		switch meta.MediaType {
		case PublishedMediaTypePhoto:
			if meta.Index < len(data.Pictures) && data.Pictures[meta.Index] != nil {
				data.Pictures[meta.Index].TelegramInfo.SetFileID(botID, shared.TelegramMediaTypePhoto, meta.FileID)
				changed = true
			}
		case PublishedMediaTypeUgoira:
			if meta.Index < len(data.UgoiraMetas) && data.UgoiraMetas[meta.Index] != nil {
				data.UgoiraMetas[meta.Index].TelegramInfo.SetFileID(botID, shared.TelegramMediaTypeVideo, meta.FileID)
				changed = true
			}
		case PublishedMediaTypeVideo:
			if meta.Index < len(data.Videos) && data.Videos[meta.Index] != nil {
				data.Videos[meta.Index].TelegramInfo.SetFileID(botID, shared.TelegramMediaTypeVideo, meta.FileID)
				changed = true
			}
		}
	}
	if !changed {
		return nil
	}
	cachedEnt.Artwork = datatypes.NewJSONType(data)
	_, err = s.repos.CachedArtwork().SaveCachedArtwork(ctx, cachedEnt)
	return err
}

func buildArtworkCreationCommand(awID ouid.OUID, artwork *entity.CachedArtworkData, forceUndelete bool) *command.ArtworkCreation {
	ugos := make([]*command.ArtworkUgoiraCreation, len(artwork.UgoiraMetas))
	for i, ugoira := range artwork.UgoiraMetas {
		ugos[i] = &command.ArtworkUgoiraCreation{
			Index:           ugoira.OrderIndex,
			Data:            ugoira.MetaData,
			OriginalStorage: ugoira.OriginalStorage,
			TelegramInfo:    ugoira.TelegramInfo,
		}
	}
	pics := make([]command.ArtworkPictureCreation, len(artwork.Pictures))
	for i, pic := range artwork.Pictures {
		pics[i] = command.ArtworkPictureCreation{
			Index:        pic.OrderIndex,
			Thumbnail:    pic.Thumbnail,
			Original:     pic.Original,
			Width:        pic.Width,
			Height:       pic.Height,
			Phash:        pic.Phash,
			ThumbHash:    pic.ThumbHash,
			TelegramInfo: pic.TelegramInfo,
			StorageInfo:  pic.StorageInfo,
		}
	}
	videos := make([]command.ArtworkVideoCreation, len(artwork.Videos))
	for i, video := range artwork.Videos {
		videos[i] = command.ArtworkVideoCreation{
			Index:           video.OrderIndex,
			URL:             video.URL,
			Width:           video.Width,
			Height:          video.Height,
			DurationMs:      video.Duration,
			Poster:          video.Poster,
			MimeType:        video.MimeType,
			TelegramInfo:    video.TelegramInfo,
			OriginalStorage: video.OriginalStorage,
		}
	}
	return &command.ArtworkCreation{
		ID:            awID,
		Title:         artwork.Title,
		Description:   artwork.Description,
		R18:           artwork.R18,
		ForceUndelete: forceUndelete,
		SourceType:    artwork.SourceType,
		Artist: command.ArtworkArtistCreation{
			Name:     artwork.Artist.Name,
			UID:      artwork.Artist.UID,
			Username: artwork.Artist.Username,
		},
		SourceURL:   artwork.SourceURL,
		Tags:        artwork.Tags,
		UgoiraMetas: ugos,
		Pictures:    pics,
		Videos:      videos,
	}
}
