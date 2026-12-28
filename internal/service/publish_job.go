package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/krau/ManyACG/internal/infra/kvstor"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/samber/oops"
	"github.com/unvgo/ouid"
)

type PublishJobStatus string

const (
	PublishJobStatusPending   PublishJobStatus = "pending"
	PublishJobStatusRunning   PublishJobStatus = "running"
	PublishJobStatusSucceeded PublishJobStatus = "succeeded"
	PublishJobStatusFailed    PublishJobStatus = "failed"
)

const (
	publishJobKeyPrefix = "publish:job:"
	publishJobTTL       = 24 * time.Hour
	publishJobTimeout   = 10 * time.Minute
	importJobTimeout    = 60 * time.Minute
)

type PublishJob struct {
	ID                string               `json:"job_id" msgpack:"job_id"`
	SourceURL         string               `json:"source_url" msgpack:"source_url"`
	Status            PublishJobStatus     `json:"status" msgpack:"status"`
	Stage             PublishStage         `json:"stage,omitempty" msgpack:"stage,omitempty"`
	StageDetail       string               `json:"stage_detail,omitempty" msgpack:"stage_detail,omitempty"`
	CreatedAt         time.Time            `json:"created_at" msgpack:"created_at"`
	UpdatedAt         time.Time            `json:"updated_at" msgpack:"updated_at"`
	CompletedAt       *time.Time           `json:"completed_at,omitempty" msgpack:"completed_at,omitempty"`
	ArtworkID         string               `json:"artwork_id,omitempty" msgpack:"artwork_id,omitempty"`
	ExistingArtworkID string               `json:"existing_artwork_id,omitempty" msgpack:"existing_artwork_id,omitempty"`
	DeletedAt         *time.Time           `json:"deleted_at,omitempty" msgpack:"deleted_at,omitempty"`
	SelectedCount     int                  `json:"selected_count,omitempty" msgpack:"selected_count,omitempty"`
	TotalCount        int                  `json:"total_count,omitempty" msgpack:"total_count,omitempty"`
	SelectedIndexes   []int                `json:"selected_indexes,omitempty" msgpack:"selected_indexes,omitempty"`
	ExcludedIndexes   []int                `json:"excluded_indexes,omitempty" msgpack:"excluded_indexes,omitempty"`
	PredictedTags     []string               `json:"predicted_tags,omitempty" msgpack:"predicted_tags,omitempty"`
	Telegram          *TelegramPublishResult `json:"telegram,omitempty" msgpack:"telegram,omitempty"`
	SimilarPictures   []SimilarPictureHit    `json:"similar_pictures,omitempty" msgpack:"similar_pictures,omitempty"`
	Warnings          []string             `json:"warnings,omitempty" msgpack:"warnings,omitempty"`
	Error             string               `json:"error,omitempty" msgpack:"error,omitempty"`
	ErrorCode         string               `json:"error_code,omitempty" msgpack:"error_code,omitempty"`
}

type PublishJobManager struct {
	serv   *Service
	store  kvstor.KVStore
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	closed   bool
	inFlight map[string]string // normalized sourceURL -> live jobID owned by this process
	wg       sync.WaitGroup
}

func NewPublishJobManager(serv *Service, store kvstor.KVStore) *PublishJobManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &PublishJobManager{
		serv:     serv,
		store:    store,
		ctx:      ctx,
		cancel:   cancel,
		inFlight: make(map[string]string),
	}
}

func publishJobKey(jobID string) string {
	return publishJobKeyPrefix + jobID
}

// InFlightJob returns the currently live in-flight job for the normalized URL, if any.
func (m *PublishJobManager) InFlightJob(ctx context.Context, rawURL string) (*PublishJob, bool) {
	if m == nil || m.serv == nil {
		return nil, false
	}
	sourceURL := m.serv.FindSourceURL(rawURL)
	if sourceURL == "" {
		if norm, err := NormalizeImportSourceURL(rawURL); err == nil {
			sourceURL = norm
		}
	}
	if sourceURL == "" {
		return nil, false
	}
	m.mu.Lock()
	jobID, ok := m.inFlight[sourceURL]
	m.mu.Unlock()
	if !ok {
		return nil, false
	}
	job, err := m.Get(ctx, jobID)
	if err != nil {
		return nil, false
	}
	return job, true
}

// Submit queues an asynchronous publish job. If this process already owns a live in-flight
// job for the same normalized URL, it returns that existing job with deduplicated=true.
func (m *PublishJobManager) Submit(ctx context.Context, req PublishArtworkRequest) (*PublishJob, bool, error) {
	if m == nil || m.store == nil || m.serv == nil {
		return nil, false, oops.New("publish job manager is not initialized")
	}
	sourceURL := m.serv.FindSourceURL(req.SourceURL)
	if sourceURL == "" {
		return nil, false, errs.ErrUnsupportedSource
	}
	req.SourceURL = sourceURL

	now := time.Now().UTC()
	newJob := &PublishJob{
		ID:        ouid.New().Hex(),
		SourceURL: sourceURL,
		Status:    PublishJobStatusPending,
		CreatedAt: now,
		UpdatedAt: now,
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, false, oops.New("publish job manager is shutting down")
	}
	if existingID, ok := m.inFlight[sourceURL]; ok {
		m.mu.Unlock()
		existing, err := m.Get(ctx, existingID)
		if err != nil {
			return nil, false, oops.Wrapf(err, "load in-flight publish job %s", existingID)
		}
		return existing, true, nil
	}
	m.mu.Unlock()

	// Persist the job record BEFORE registering it in inFlight so concurrent callers
	// seeing the ID in inFlight can always load it from KV immediately without a race.
	if err := m.store.Set(ctx, publishJobKey(newJob.ID), *newJob, publishJobTTL); err != nil {
		return nil, false, oops.Wrapf(err, "save publish job")
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = m.store.Delete(context.WithoutCancel(ctx), publishJobKey(newJob.ID))
		return nil, false, oops.New("publish job manager is shutting down")
	}
	if existingID, ok := m.inFlight[sourceURL]; ok {
		m.mu.Unlock()
		_ = m.store.Delete(context.WithoutCancel(ctx), publishJobKey(newJob.ID))
		existing, err := m.Get(ctx, existingID)
		if err != nil {
			return nil, false, oops.Wrapf(err, "load in-flight publish job %s", existingID)
		}
		return existing, true, nil
	}
	m.inFlight[sourceURL] = newJob.ID
	m.wg.Add(1)
	m.mu.Unlock()

	go m.runJob(newJob, sourceURL, req)
	return newJob, false, nil
}

func (m *PublishJobManager) Get(ctx context.Context, jobID string) (*PublishJob, error) {
	if m == nil || m.store == nil {
		return nil, oops.New("publish job manager is not initialized")
	}
	if err := ouid.Validate(jobID); err != nil {
		return nil, errs.ErrRecordNotFound
	}
	job, err := kvstor.Get[PublishJob](ctx, m.store, publishJobKey(jobID))
	if err != nil {
		return nil, err
	}
	return &job, nil
}

// Wait blocks until all currently running async publish jobs finish or timeout expires,
// without cancelling them.
func (m *PublishJobManager) Wait(timeout time.Duration) {
	if m == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	if timeout <= 0 {
		<-done
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		log.Warn("publish jobs did not finish before timeout", "timeout", timeout)
	}
}

// Shutdown rejects new submissions, cancels in-flight async jobs, and waits up to timeout
// for them to roll back and persist terminal state.
func (m *PublishJobManager) Shutdown(timeout time.Duration) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()

	if m.cancel != nil {
		m.cancel()
	}
	m.Wait(timeout)
}

func (m *PublishJobManager) saveJob(job *PublishJob) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	job.UpdatedAt = time.Now().UTC()
	if err := m.store.Set(ctx, publishJobKey(job.ID), *job, publishJobTTL); err != nil {
		log.Warn("failed to persist publish job state", "job_id", job.ID, "err", err)
	}
}

func (m *PublishJobManager) clearInFlight(sourceURL, jobID string) {
	m.mu.Lock()
	if m.inFlight[sourceURL] == jobID {
		delete(m.inFlight, sourceURL)
	}
	m.mu.Unlock()
}

// SubmitImport queues an asynchronous manual-import publish job, claiming its upload_ids up front
// so concurrent requests cannot race on the same staged uploads.
func (m *PublishJobManager) SubmitImport(ctx context.Context, req ImportArtworkRequest) (*PublishJob, bool, error) {
	if m == nil || m.store == nil || m.serv == nil {
		return nil, false, oops.New("publish job manager is not initialized")
	}
	if req.DryRun {
		return nil, false, fmt.Errorf("%w: dry_run cannot be submitted as an async job", errs.ErrInvalidImportRequest)
	}
	uploadIDs, err := validateImportUploadIDs(req.UploadIDs)
	if err != nil {
		return nil, false, err
	}
	sourceURL, err := m.serv.canonicalizeImportSourceURL(req.SourceURL)
	if err != nil {
		return nil, false, err
	}
	sourceType, err := resolveImportSourceType(req.SourceType, sourceURL)
	if err != nil {
		return nil, false, err
	}
	if !req.SkipDedup && req.DedupPolicy != "" {
		if _, err := ParseDedupPolicy(string(req.DedupPolicy)); err != nil {
			return nil, false, err
		}
	}
	if _, err := m.serv.resolveImportArtist(ctx, sourceType, req.ArtistID, req.Artist); err != nil {
		return nil, false, err
	}
	if !req.SkipTelegram && !m.serv.ChannelPublisherAvailable() {
		return nil, false, errs.ErrChannelUnavailable
	}

	now := time.Now().UTC()
	newJob := &PublishJob{
		ID:        ouid.New().Hex(),
		SourceURL: sourceURL,
		Status:    PublishJobStatusPending,
		CreatedAt: now,
		UpdatedAt: now,
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, false, oops.New("publish job manager is shutting down")
	}
	if sourceURL != "" {
		if existingID, ok := m.inFlight[sourceURL]; ok {
			m.mu.Unlock()
			existing, err := m.Get(ctx, existingID)
			if err != nil {
				return nil, false, oops.Wrapf(err, "load in-flight publish job %s", existingID)
			}
			return existing, true, nil
		}
	}
	m.mu.Unlock()

	// Claim upload_ids BEFORE verifying existence so concurrent deletes/imports cannot race.
	if err := m.serv.ClaimUploads(uploadIDs, newJob.ID); err != nil {
		return nil, false, err
	}
	stagedUploads := make([]*StagedUpload, len(uploadIDs))
	for i, id := range uploadIDs {
		u, err := m.serv.GetStagedUpload(ctx, m.store, id)
		if err != nil {
			m.serv.ReleaseUploads(uploadIDs, newJob.ID)
			return nil, false, err
		}
		stagedUploads[i] = u
	}
	// Extend KV TTL so queued imports never expire before running.
	m.serv.RefreshStagedUploadsTTL(ctx, m.store, stagedUploads, importJobTimeout+15*time.Minute)

	req.UploadIDs = uploadIDs
	req.SourceURL = sourceURL
	req.SourceType = sourceType
	req.ClaimToken = newJob.ID

	if err := m.store.Set(ctx, publishJobKey(newJob.ID), *newJob, publishJobTTL); err != nil {
		m.serv.ReleaseUploads(uploadIDs, newJob.ID)
		return nil, false, oops.Wrapf(err, "save publish job")
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.serv.ReleaseUploads(uploadIDs, newJob.ID)
		_ = m.store.Delete(context.WithoutCancel(ctx), publishJobKey(newJob.ID))
		return nil, false, oops.New("publish job manager is shutting down")
	}
	if sourceURL != "" {
		if existingID, ok := m.inFlight[sourceURL]; ok {
			m.mu.Unlock()
			m.serv.ReleaseUploads(uploadIDs, newJob.ID)
			_ = m.store.Delete(context.WithoutCancel(ctx), publishJobKey(newJob.ID))
			existing, err := m.Get(ctx, existingID)
			if err != nil {
				return nil, false, oops.Wrapf(err, "load in-flight publish job %s", existingID)
			}
			return existing, true, nil
		}
		m.inFlight[sourceURL] = newJob.ID
	}
	m.wg.Add(1)
	m.mu.Unlock()

	go m.runImportJob(newJob, sourceURL, req)
	return newJob, false, nil
}

func (m *PublishJobManager) runImportJob(initial *PublishJob, sourceURL string, req ImportArtworkRequest) {
	defer m.wg.Done()
	if sourceURL != "" {
		defer m.clearInFlight(sourceURL, initial.ID)
	}
	// Safety net: guarantee pre-claimed uploads are never leaked even on panic.
	defer func() {
		if r := recover(); r != nil {
			log.Error("panic in async import job", "job_id", initial.ID, "panic", r)
			if req.DeleteUploadsOnFailure {
				m.serv.ConsumeUploadsByID(context.Background(), m.store, req.UploadIDs, req.ClaimToken)
			} else {
				m.serv.ReleaseUploads(req.UploadIDs, req.ClaimToken)
			}
		}
	}()

	job := *initial
	job.Status = PublishJobStatusRunning
	m.saveJob(&job)

	var jobMu sync.Mutex
	origHooks := req.Hooks
	req.Hooks = &PublishHooks{
		OnStage: func(stage PublishStage, detail string) {
			if origHooks != nil && origHooks.OnStage != nil {
				origHooks.OnStage(stage, detail)
			}
			jobMu.Lock()
			job.Stage = stage
			job.StageDetail = detail
			cp := job
			jobMu.Unlock()
			m.saveJob(&cp)
		},
	}

	runCtx, cancel := context.WithTimeout(m.ctx, importJobTimeout)
	defer cancel()

	res, err := m.serv.ImportArtwork(runCtx, m.store, req)
	m.finalizeJob(&jobMu, &job, sourceURL, res, err)
}

func (m *PublishJobManager) finalizeJob(jobMu *sync.Mutex, job *PublishJob, sourceURL string, res *PublishArtworkResult, err error) {
	finishedAt := time.Now().UTC()
	jobMu.Lock()
	job.CompletedAt = &finishedAt
	if res != nil {
		if res.SourceURL != "" {
			job.SourceURL = res.SourceURL
		}
		if res.Artwork != nil {
			job.ArtworkID = res.Artwork.ID.Hex()
		}
		job.SelectedCount = res.SelectedCount
		job.TotalCount = res.TotalCount
		job.SelectedIndexes = res.SelectedIndexes
		job.ExcludedIndexes = res.ExcludedIndexes
		job.PredictedTags = res.PredictedTags
		job.Telegram = res.Telegram
		job.SimilarPictures = res.SimilarPictures
		job.Warnings = res.Warnings
	}
	if err != nil {
		job.Status = PublishJobStatusFailed
		job.ErrorCode = classifyPublishError(err)
		job.Error = safePublishJobError(err, job.ErrorCode)
		if se, ok := errors.AsType[*PublishStageError](err); ok && se.Stage != "" {
			job.Stage = se.Stage
		}
		if job.ErrorCode == "publish_failed" {
			log.Error("async publish job failed", "job_id", job.ID, "url", sourceURL, "err", err)
		} else if se, ok := errors.AsType[*PublishStageError](err); ok {
			log.Warn("async publish job stage failed", "job_id", job.ID, "url", sourceURL, "stage", se.Stage, "code", se.Code, "reason", se.Message)
		}
		if ae, ok := errors.AsType[*AlreadyExistsError](err); ok && ae.Artwork != nil {
			job.ExistingArtworkID = ae.Artwork.ID.Hex()
		}
		if de, ok := errors.AsType[*DeletedArtworkError](err); ok && de.Record != nil {
			t := de.Record.DeletedAt
			job.DeletedAt = &t
		}
		if dup, ok := errors.AsType[*DuplicateRejectError](err); ok {
			job.SimilarPictures = dup.Hits
		}
	} else {
		job.Status = PublishJobStatusSucceeded
		job.Stage = PublishStageCompleted
		job.StageDetail = ""
	}
	cp := *job
	jobMu.Unlock()
	m.saveJob(&cp)
}

func (m *PublishJobManager) runJob(initial *PublishJob, sourceURL string, req PublishArtworkRequest) {
	defer m.wg.Done()
	defer m.clearInFlight(sourceURL, initial.ID)

	job := *initial
	job.Status = PublishJobStatusRunning
	m.saveJob(&job)

	var jobMu sync.Mutex
	origHooks := req.Hooks
	req.Hooks = &PublishHooks{
		OnStage: func(stage PublishStage, detail string) {
			if origHooks != nil && origHooks.OnStage != nil {
				origHooks.OnStage(stage, detail)
			}
			jobMu.Lock()
			job.Stage = stage
			job.StageDetail = detail
			cp := job
			jobMu.Unlock()
			m.saveJob(&cp)
		},
	}

	runCtx, cancel := context.WithTimeout(m.ctx, publishJobTimeout)
	defer cancel()

	res, err := m.serv.PublishArtwork(runCtx, req)
	m.finalizeJob(&jobMu, &job, sourceURL, res, err)
}

func classifyPublishError(err error) string {
	if se, ok := errors.AsType[*PublishStageError](err); ok && se.Code != "" {
		return se.Code
	}
	switch {
	case errors.Is(err, errs.ErrArtworkAlreadyExist):
		return "already_exists"
	case errors.Is(err, errs.ErrArtworkPosting):
		return "already_posting"
	case errors.Is(err, errs.ErrArtworkDeleted):
		return "deleted"
	case errors.Is(err, errs.ErrArtworkDuplicate):
		return "duplicate_rejected"
	case errors.Is(err, errs.ErrChannelUnavailable):
		return "telegram_unavailable"
	case errors.Is(err, errs.ErrInvalidPictureSelection):
		return "invalid_picture_selection"
	case errors.Is(err, errs.ErrUnsupportedSource):
		return "unsupported_source"
	case errors.Is(err, errs.ErrInvalidImportRequest), errors.Is(err, errs.ErrUnsupportedMediaType):
		return "invalid_import_request"
	case errors.Is(err, errs.ErrUploadInUse):
		return "upload_in_use"
	case errors.Is(err, errs.ErrRecordNotFound):
		return "not_found"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "publish_failed"
	}
}

func safePublishJobError(err error, code string) string {
	if se, ok := errors.AsType[*PublishStageError](err); ok && se.Message != "" {
		return se.Message
	}
	switch code {
	case "already_exists":
		return "artwork already exists"
	case "already_posting":
		return "artwork is currently being published"
	case "deleted":
		return "artwork has been deleted"
	case "duplicate_rejected":
		return err.Error()
	case "telegram_unavailable":
		return "telegram channel publisher is not available"
	case "invalid_picture_selection", "unsupported_source", "invalid_import_request", "upload_in_use":
		return err.Error()
	case "not_found":
		return "referenced upload or artist not found"
	case "canceled":
		return "publish job was canceled"
	case "timeout":
		return "publish job timed out"
	default:
		return "internal server error"
	}
}
