package scheduler

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/model/converter"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
)

func StartPoster(ctx context.Context, cfg runtimecfg.SchedulerConfig, serv *service.Service, onPublished func(context.Context, *service.PublishArtworkResult)) {
	if !cfg.Enable || serv == nil {
		return
	}
	sources := serv.SourcePollers()
	if len(sources) == 0 {
		log.Warn("scheduler: no source pollers registered, not starting")
		return
	}
	dedupPolicy, err := service.ParseDedupPolicy(cfg.DedupPolicy)
	if err != nil {
		log.Warn("scheduler: invalid dedup_policy, falling back to warn", "policy", cfg.DedupPolicy, "err", err)
		dedupPolicy = service.DedupPolicyWarn
	}

	ticker := time.NewTicker(time.Duration(cfg.Interval) * time.Second)
	defer ticker.Stop()
	limit := cfg.Limit
	if limit <= 0 {
		limit = math.MaxInt
	}
	timeout := time.Duration(cfg.Interval-10) * time.Second
	doTask := func() {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		log.Info("scheduler: start fetching new artworks")
		seen := make(map[string]struct{})
		fetcheds := make([]*dto.FetchedArtwork, 0)
		for _, sou := range sources {
			artworks, err := sou.FetchNewArtworks(ctx, limit)
			if err != nil {
				log.Error("fetching new artworks from source", "source", fmt.Sprintf("%T", sou), "err", err)
			}
			if len(artworks) == 0 {
				continue
			}
			log.Info("fetched artworks", "count", len(artworks), "source", fmt.Sprintf("%T", sou))
			for _, artwork := range artworks {
				if artwork == nil || artwork.SourceURL == "" {
					continue
				}
				if _, ok := seen[artwork.SourceURL]; ok {
					continue
				}
				seen[artwork.SourceURL] = struct{}{}
				fetcheds = append(fetcheds, artwork)
			}
		}
		for _, fetchedArtwork := range fetcheds {
			exist, err := serv.GetCachedArtworkByURL(ctx, fetchedArtwork.SourceURL)
			if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
				log.Error("checking cached artwork", "url", fetchedArtwork.SourceURL, "err", err)
				continue
			}
			if err != nil {
				cached, err := serv.CreateCachedArtwork(ctx, converter.DtoFetchedArtworkToEntityCached(fetchedArtwork))
				if err != nil {
					log.Error("creating cached artwork", "url", fetchedArtwork.SourceURL, "err", err)
					continue
				}
				exist = cached
			}
			if exist == nil {
				continue
			}
			if posted, err := serv.GetArtworkByURL(ctx, exist.SourceURL); err == nil && posted != nil {
				continue
			}
			if serv.CheckDeletedByURL(ctx, exist.SourceURL) {
				continue
			}
			data := exist.Artwork.Data()
			if data == nil || len(data.Pictures) == 0 {
				continue
			}

			skipTelegram := cfg.SkipTelegram || !serv.ChannelPublisherAvailable()
			res, err := serv.PublishArtwork(ctx, service.PublishArtworkRequest{
				SourceURL:        exist.SourceURL,
				AutoExcludePromo: cfg.AutoExcludePromo,
				DedupPolicy:      dedupPolicy,
				SkipTelegram:     skipTelegram,
			})
			if err != nil {
				switch {
				case errors.Is(err, errs.ErrArtworkAlreadyExist),
					errors.Is(err, errs.ErrArtworkDeleted),
					errors.Is(err, errs.ErrArtworkPosting):
					log.Debug("scheduler: skipping artwork", "url", exist.SourceURL, "reason", err)
				case errors.Is(err, errs.ErrArtworkDuplicate):
					log.Info("scheduler: skipped duplicate artwork", "url", exist.SourceURL, "err", err)
				default:
					log.Error("posting artwork", "url", exist.SourceURL, "err", err)
				}
				continue
			}
			if onPublished != nil {
				onPublished(ctx, res)
			}
			telegramPosted := res.Telegram != nil && res.Telegram.Posted
			log.Info("posted artwork",
				"url", exist.SourceURL,
				"artwork_id", res.Artwork.ID.Hex(),
				"telegram_posted", telegramPosted,
				"similar_hits", len(res.SimilarPictures),
			)
		}
	}
	doTask()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			doTask()
		}
	}
}
