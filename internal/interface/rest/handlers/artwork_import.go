package handlers

import (
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/interface/rest/common"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/unvgo/ouid"
)

type RequestImportArtwork struct {
	SourceURL     string                     `json:"source_url"`
	SourceType    string                     `json:"source_type"`
	Title         string                     `json:"title"`
	Description   string                     `json:"description"`
	R18           bool                       `json:"r18"`
	Tags          []string                   `json:"tags"`
	ArtistID      string                     `json:"artist_id"`
	Artist        *service.ImportArtistInput `json:"artist"`
	UploadIDs     []string                   `json:"upload_ids"`
	ForceUndelete bool                       `json:"force_undelete"`
	SkipTagging   bool                       `json:"skip_tagging"`
	SkipTelegram  bool                       `json:"skip_telegram"`
	SkipDedup     bool                       `json:"skip_dedup"`
	DedupPolicy   string                     `json:"dedup_policy"`
	DedupMinScore float32                    `json:"dedup_min_score"`
	DryRun        bool                       `json:"dry_run"`
	Async         bool                       `json:"async"`
}

func mapUploadOrImportError(err error) error {
	switch {
	case errors.Is(err, errs.ErrUploadTooLarge):
		return common.NewError(fiber.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, errs.ErrUnsupportedMediaType), errors.Is(err, errs.ErrInvalidImportRequest):
		return common.NewError(fiber.StatusBadRequest, err.Error())
	case errors.Is(err, errs.ErrUploadInUse):
		return common.NewErrorWithData(fiber.StatusConflict, err.Error(), map[string]any{"code": "upload_in_use"})
	case errors.Is(err, errs.ErrRecordNotFound):
		return err
	default:
		return mapPublishError(err)
	}
}

// HandleStageUpload accepts a single image or video file via multipart/form-data ("file")
// and stages it in temporary storage with a 6-hour TTL for subsequent dedup or import.
func HandleStageUpload(ctx fiber.Ctx) error {
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	store := common.MustGetState[kvstor.KVStore](ctx, common.StateKeyKVStore)

	fh, err := ctx.FormFile("file")
	if err != nil {
		return common.NewError(fiber.StatusBadRequest, "file field is required")
	}
	if fh.Size > service.MaxUploadVideoBytes {
		return common.NewError(fiber.StatusRequestEntityTooLarge, fmt.Sprintf("uploaded file exceeds %d MiB limit", service.MaxUploadVideoBytes>>20))
	}
	f, err := fh.Open()
	if err != nil {
		return err
	}
	defer f.Close()

	filename := strings.TrimSpace(ctx.FormValue("filename"))
	if filename == "" {
		filename = fh.Filename
	}

	staged, err := serv.StageUpload(ctx.Context(), store, f, filename)
	if err != nil {
		return mapUploadOrImportError(err)
	}
	return ctx.JSON(common.NewSuccess(staged))
}

// HandleDeleteStagedUpload deletes a previously staged upload if it is not actively being imported.
func HandleDeleteStagedUpload(ctx fiber.Ctx) error {
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	store := common.MustGetState[kvstor.KVStore](ctx, common.StateKeyKVStore)

	uploadID := strings.TrimSpace(ctx.Params("upload_id"))
	if uploadID == "" {
		return common.NewError(fiber.StatusBadRequest, "upload_id is required")
	}
	if err := ouid.Validate(uploadID); err != nil {
		return common.NewError(fiber.StatusBadRequest, "invalid upload_id")
	}
	if err := serv.DeleteStagedUpload(ctx.RequestCtx(), store, uploadID); err != nil {
		if errors.Is(err, errs.ErrRecordNotFound) {
			return common.NewError(fiber.StatusNotFound, "staged upload not found")
		}
		return mapUploadOrImportError(err)
	}
	return ctx.JSON(common.NewSuccess(map[string]any{
		"deleted":   true,
		"upload_id": uploadID,
	}))
}

func stageMultipartFiles(ctx context.Context, serv *service.Service, store kvstor.KVStore, files []*multipart.FileHeader) ([]string, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("%w: at least one file is required in files or file field", errs.ErrInvalidImportRequest)
	}
	if len(files) > service.MaxImportMediaFiles {
		return nil, fmt.Errorf("%w: at most %d files are allowed per artwork", errs.ErrInvalidImportRequest, service.MaxImportMediaFiles)
	}
	ids := make([]string, 0, len(files))
	cleanup := func() {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		for _, id := range ids {
			_ = serv.DeleteStagedUpload(cleanCtx, store, id)
		}
	}
	for _, fh := range files {
		if fh.Size > service.MaxUploadVideoBytes {
			cleanup()
			return nil, fmt.Errorf("%w: %s exceeds %d MiB limit", errs.ErrUploadTooLarge, fh.Filename, service.MaxUploadVideoBytes>>20)
		}
		f, err := fh.Open()
		if err != nil {
			cleanup()
			return nil, err
		}
		staged, stageErr := serv.StageUpload(ctx, store, f, fh.Filename)
		_ = f.Close()
		if stageErr != nil {
			cleanup()
			return nil, stageErr
		}
		ids = append(ids, staged.ID)
	}
	return ids, nil
}

// HandleImportArtwork imports locally uploaded images and/or videos as a ManyACG artwork.
// Supports both application/json (with staged upload_ids) and multipart/form-data (metadata JSON + files).
func HandleImportArtwork(ctx fiber.Ctx) error {
	requestCtx := ctx.RequestCtx()
	safeCtx := ctx.Context()
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	store := common.MustGetState[kvstor.KVStore](ctx, common.StateKeyKVStore)
	cfg := common.MustGetState[runtimecfg.RestConfig](ctx, common.StateKeyConfig)

	req := new(RequestImportArtwork)
	var inlineUploadIDs []string
	cleanupInline := func() {
		if len(inlineUploadIDs) == 0 {
			return
		}
		cleanCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, id := range inlineUploadIDs {
			_ = serv.DeleteStagedUpload(cleanCtx, store, id)
		}
	}

	isMultipart := strings.HasPrefix(strings.ToLower(ctx.Get(fiber.HeaderContentType)), "multipart/form-data")
	var multipartFiles []*multipart.FileHeader
	if isMultipart {
		form, err := ctx.MultipartForm()
		if err != nil {
			return common.NewError(fiber.StatusBadRequest, "invalid multipart form data")
		}
		if rawMeta := strings.TrimSpace(ctx.FormValue("metadata")); rawMeta != "" {
			if _, err := decodeStrictOptionalJSON([]byte(rawMeta), req); err != nil {
				return err
			}
		}
		if len(req.UploadIDs) > 0 {
			return common.NewError(fiber.StatusBadRequest, "upload_ids cannot be combined with multipart file uploads")
		}
		if form != nil {
			multipartFiles = append(multipartFiles, form.File["files"]...)
			if len(multipartFiles) == 0 {
				multipartFiles = append(multipartFiles, form.File["file"]...)
			}
		}
		if len(multipartFiles) == 0 {
			return common.NewError(fiber.StatusBadRequest, "at least one file is required in files or file field")
		}
	} else {
		hasBody, err := decodeStrictOptionalJSON(ctx.Body(), req)
		if err != nil {
			return err
		}
		if !hasBody {
			return common.NewError(fiber.StatusBadRequest, "JSON request body is required")
		}
	}

	// Validate cheap metadata, policy, score, and publisher availability BEFORE staging large files to disk.
	policy, err := service.ParseDedupPolicy(req.DedupPolicy)
	if err != nil {
		return common.NewError(fiber.StatusBadRequest, err.Error())
	}
	if err := validateMinScore("dedup_min_score", req.DedupMinScore); err != nil {
		return err
	}
	if _, err := service.NormalizeImportSourceURL(req.SourceURL); err != nil {
		return mapUploadOrImportError(err)
	}
	if rawST := strings.TrimSpace(req.SourceType); rawST != "" {
		if _, err := shared.ParseSourceType(rawST); err != nil {
			return common.NewError(fiber.StatusBadRequest, err.Error())
		}
	}
	if !req.DryRun && !req.SkipTelegram && !serv.ChannelPublisherAvailable() {
		return common.NewErrorWithData(
			fiber.StatusServiceUnavailable,
			"telegram channel publisher is not available; enable telegram bot or set skip_telegram=true",
			map[string]any{"code": "telegram_unavailable"},
		)
	}
	var jobMgr *service.PublishJobManager
	if req.Async && !req.DryRun {
		var ok bool
		jobMgr, ok = common.GetState[*service.PublishJobManager](ctx, common.StateKeyPublishJobs)
		if !ok || jobMgr == nil {
			return common.NewError(fiber.StatusServiceUnavailable, "async publish job manager is not enabled")
		}
	}

	if isMultipart {
		stagedIDs, err := stageMultipartFiles(safeCtx, serv, store, multipartFiles)
		if err != nil {
			return mapUploadOrImportError(err)
		}
		inlineUploadIDs = stagedIDs
		req.UploadIDs = stagedIDs
	}

	importReq := service.ImportArtworkRequest{
		SourceURL:              req.SourceURL,
		SourceType:             shared.SourceType(strings.TrimSpace(req.SourceType)),
		Title:                  req.Title,
		Description:            req.Description,
		R18:                    req.R18,
		Tags:                   req.Tags,
		ArtistID:               req.ArtistID,
		Artist:                 req.Artist,
		UploadIDs:              req.UploadIDs,
		ForceUndelete:          req.ForceUndelete,
		SkipTagging:            req.SkipTagging,
		SkipTelegram:           req.SkipTelegram,
		SkipDedup:              req.SkipDedup,
		DedupPolicy:            policy,
		DedupMinScore:          req.DedupMinScore,
		DryRun:                 req.DryRun,
		DeleteUploadsOnFailure: isMultipart,
	}

	if req.Async && !req.DryRun {
		job, deduped, err := jobMgr.SubmitImport(requestCtx, importReq)
		if err != nil {
			cleanupInline()
			return mapUploadOrImportError(err)
		}
		if deduped {
			cleanupInline()
		}
		return ctx.Status(fiber.StatusAccepted).JSON(&common.Response[*ResponsePublishJobSubmitted]{
			Status:  fiber.StatusAccepted,
			Message: "accepted",
			Data: &ResponsePublishJobSubmitted{
				JobID:        job.ID,
				SourceURL:    job.SourceURL,
				Status:       job.Status,
				Deduplicated: deduped,
				PollURL:      fmt.Sprintf("/api/v1/admin/artworks/publish/jobs/%s", job.ID),
			},
		})
	}

	defer cleanupInline()
	res, err := serv.ImportArtwork(safeCtx, store, importReq)
	if err != nil {
		return mapUploadOrImportError(err)
	}

	resp := &ResponsePublishArtwork{
		SourceURL:         res.SourceURL,
		PublishStatus:     res.PublishStatus,
		ConflictCode:      res.ConflictCode,
		ExistingArtworkID: res.ExistingArtworkID,
		SelectedCount:     res.SelectedCount,
		TotalCount:        res.TotalCount,
		SelectedIndexes:   res.SelectedIndexes,
		ExcludedIndexes:   res.ExcludedIndexes,
		PredictedTags:     res.PredictedTags,
		Telegram:          res.Telegram,
		SimilarPictures:   res.SimilarPictures,
		Warnings:          res.Warnings,
		DryRun:            res.DryRun,
	}
	if res.DryRun {
		wc := res.WouldConflict
		resp.WouldConflict = &wc
	}
	if res.DeletedAt != nil {
		resp.DeletedAt = res.DeletedAt.UTC().Format(time.RFC3339)
	}
	if res.Artwork != nil {
		resp.Artwork = artworkResponseFromEntity(ctx, res.Artwork, cfg, serv, false)
	}
	return ctx.JSON(common.NewSuccess(resp))
}
