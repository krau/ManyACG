package handlers

import (
	"fmt"
	"time"

	"github.com/dgraph-io/ristretto/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/interface/rest/common"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/log"
)

type RequestRandomTags struct {
	Limit int `json:"limit" query:"limit" form:"limit" validate:"omitempty,min=1,max=200" message:"limit must be between 1 and 200"`
}

type ResponseTag struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Alias []string `json:"alias"`
}

type RequestPopularTags struct {
	Limit    int `json:"limit" query:"limit" form:"limit" validate:"omitempty,min=1,max=1000" message:"limit must be between 1 and 1000"`
	MinCount int `json:"min_count" query:"min_count" form:"min_count" validate:"omitempty,min=1" message:"min_count must be at least 1"`
	R18      int `json:"r18" query:"r18" form:"r18" validate:"gte=0,lte=2" message:"r18 must be 0 (no R18), 1 (only R18) or 2 (both)"`
}

type ResponsePopularTag struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

func HandleGetRandomTags(ctx fiber.Ctx) error {
	requestCtx := ctx.RequestCtx()
	req := new(RequestRandomTags)
	if err := ctx.Bind().All(req); err != nil {
		return err
	}
	serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
	limit := req.Limit
	if limit <= 0 {
		limit = 10
	}
	tags, err := serv.RandomTags(requestCtx, limit)
	if err != nil {
		return err
	}
	var res []ResponseTag
	for _, tag := range tags {
		var alias []string
		for _, a := range tag.Alias {
			alias = append(alias, a.Alias)
		}
		res = append(res, ResponseTag{
			ID:    tag.ID.Hex(),
			Name:  tag.Name,
			Alias: alias,
		})
	}
	return ctx.JSON(common.NewSuccess(res))
}

func GetHandlePopularTags(cfg runtimecfg.RestConfig) fiber.Handler {
	var cache *ristretto.Cache[string, common.Response[[]ResponsePopularTag]]
	var err error
	if !cfg.Cache.Disable {
		cache, err = ristretto.NewCache(&ristretto.Config[string, common.Response[[]ResponsePopularTag]]{
			NumCounters:        1e3,
			MaxCost:            1e3,
			BufferItems:        64,
			IgnoreInternalCost: true,
			Cost:               func(common.Response[[]ResponsePopularTag]) int64 { return 1 },
		})
		if err != nil {
			log.Fatalf("failed to create popular tags cache: %v", err)
		}
	}
	ttlSeconds := max(cfg.Cache.DefaultTTL, 300)
	ttl := time.Duration(ttlSeconds) * time.Second

	return func(ctx fiber.Ctx) error {
		req := new(RequestPopularTags)
		if err := ctx.Bind().All(req); err != nil {
			return err
		}
		limit := req.Limit
		if limit <= 0 {
			limit = 30
		}
		minCount := req.MinCount
		if minCount <= 0 {
			minCount = 1
		}

		ctx.Set(fiber.HeaderCacheControl, fmt.Sprintf("public, max-age=%d", ttlSeconds))
		cacheKey := fmt.Sprintf("r18=%d&min=%d&limit=%d", req.R18, minCount, limit)
		if cache != nil {
			if cached, found := cache.Get(cacheKey); found {
				return ctx.JSON(cached)
			}
		}

		serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
		tags, err := serv.PopularTags(ctx.RequestCtx(), shared.R18TypeFromInt(req.R18), minCount, limit)
		if err != nil {
			return err
		}
		res := make([]ResponsePopularTag, 0, len(tags))
		for _, tag := range tags {
			res = append(res, ResponsePopularTag{
				ID:    tag.ID.Hex(),
				Name:  tag.Name,
				Count: tag.Count,
			})
		}
		resp := common.NewSuccess(res)
		if cache != nil {
			cache.SetWithTTL(cacheKey, *resp, 1, ttl)
		}
		return ctx.JSON(resp)
	}
}
