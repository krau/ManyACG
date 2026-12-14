package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/visionqueue"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/unvgo/ouid"
	"gorm.io/gorm"
)

func StartVisionWorker(ctx context.Context, cfg runtimecfg.VisionConfig, serv *service.Service) {
	if serv == nil || !serv.VisionEnabled() {
		return
	}
	queue := serv.VisionQueue()
	if queue == nil {
		log.Error("object detection queue is unavailable")
		return
	}

	workers := max(1, cfg.Workers)
	var wait sync.WaitGroup
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func(workerID int) {
			defer wait.Done()
			runVisionWorker(ctx, cfg, serv, queue, workerID)
		}(i)
	}
	wait.Add(1)
	go func() {
		defer wait.Done()
		runVisionScanner(ctx, cfg, serv)
	}()

	<-ctx.Done()
	queue.Close()
	wait.Wait()
}

func runVisionWorker(ctx context.Context, cfg runtimecfg.VisionConfig,
	serv *service.Service, queue *visionqueue.Queue, workerID int,
) {
	for {
		attempt, err := queue.Next(ctx)
		if err != nil {
			if !errors.Is(err, context.Canceled) &&
				!errors.Is(err, context.DeadlineExceeded) &&
				!errors.Is(err, visionqueue.ErrClosed) {
				log.Error("read object detection queue failed", "err", err)
			}
			return
		}
		processVisionJob(ctx, cfg, serv, queue, attempt, workerID)
	}
}

func processVisionJob(ctx context.Context, cfg runtimecfg.VisionConfig, serv *service.Service,
	queue *visionqueue.Queue, attempt visionqueue.Attempt, workerID int,
) {
	started := time.Now()
	jobCtx := ctx
	cancel := func() {}
	if cfg.TimeoutSeconds > 0 {
		jobCtx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
	}
	defer cancel()

	count, err := serv.AnalyzePicture(jobCtx, attempt)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			queue.Discard(attempt)
			log.Debug("discarded missing picture object detection job",
				"picture_id", attempt.PictureID,
				"worker", workerID,
			)
			return
		}
		if errors.Is(err, repo.ErrVisionResultStale) {
			queue.Fail(attempt, err, cfg.MaxAttempts, visionRetryDelay(attempt.Attempts))
			log.Debug("discarded stale object detection result",
				"picture_id", attempt.PictureID,
				"worker", workerID,
				"attempt", attempt.Attempts,
			)
			return
		}
		delay := visionRetryDelay(attempt.Attempts)
		queued := queue.Fail(attempt, err, cfg.MaxAttempts, delay)
		log.Error("object detection failed",
			"picture_id", attempt.PictureID,
			"worker", workerID,
			"attempt", attempt.Attempts,
			"retry_in", delay,
			"queued", queued,
			"err", err,
		)
		return
	}
	if !queue.Complete(attempt) {
		log.Debug("object detection result committed after its queue generation changed",
			"picture_id", attempt.PictureID,
			"worker", workerID,
		)
		return
	}
	log.Debug("object detection completed",
		"picture_id", attempt.PictureID,
		"worker", workerID,
		"objects", count,
		"duration", time.Since(started),
	)
}

func runVisionScanner(ctx context.Context, cfg runtimecfg.VisionConfig, serv *service.Service) {
	interval := time.Duration(cfg.RescanInterval) * time.Second
	scan := func() {
		if err := scanVisionPictures(ctx, cfg, serv); err != nil && ctx.Err() == nil {
			log.Error("backfill object detection jobs failed", "err", err)
		}
	}
	scan()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			scan()
		}
	}
}

func scanVisionPictures(ctx context.Context, cfg runtimecfg.VisionConfig, serv *service.Service) error {
	batch := max(1, cfg.EnqueueBatchSize)
	maxActive := max(batch*4, 1000)
	queue := serv.VisionQueue()
	var cursor ouid.OUID
	total := 0
	for {
		if queue != nil {
			if err := queue.WaitForCapacity(ctx, maxActive); err != nil {
				if errors.Is(err, visionqueue.ErrClosed) {
					return nil
				}
				return err
			}
		}
		enqueued, next, err := serv.BackfillVisionPictures(ctx, cursor, batch)
		if err != nil {
			return err
		}
		if next.IsZero() {
			break
		}
		cursor = next
		total += enqueued
		log.Debug("scanned object detection pictures", "enqueued", enqueued, "total", total)
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
	}
	return nil
}

func visionRetryDelay(attempt uint) time.Duration {
	if attempt == 0 {
		attempt = 1
	}
	exponent := min(attempt-1, 8)
	delay := 5 * time.Second * time.Duration(1<<exponent)
	if delay > 10*time.Minute {
		return 10 * time.Minute
	}
	return delay
}
