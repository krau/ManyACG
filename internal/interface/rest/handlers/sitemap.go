package handlers

import (
	"fmt"
	"time"

	"github.com/dgraph-io/ristretto/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/interface/rest/common"
	"github.com/krau/ManyACG/internal/interface/rest/utils"
	"github.com/krau/ManyACG/internal/model/query"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/log"
)

type RequestSitemapSummary struct {
	TagMinCount int `query:"tag_min_count" form:"tag_min_count" json:"tag_min_count" validate:"omitempty,min=1" message:"tag_min_count must be at least 1"`
}

type ResponseSitemapSummary struct {
	ArtworksTotal int64 `json:"artworks_total"`
	ArtistsTotal  int64 `json:"artists_total"`
	TagsTotal     int64 `json:"tags_total"`
}

type RequestSitemapPage struct {
	Page     int `query:"page" form:"page" json:"page" validate:"omitempty,min=1" message:"page must be at least 1"`
	PageSize int `query:"page_size" form:"page_size" json:"page_size" validate:"omitempty,min=1,max=2000" message:"page_size must be between 1 and 2000"`
}

type ResponseSitemapArtworkItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updated_at"`
	Image     string `json:"image,omitempty"`
}

type ResponseSitemapArtworks struct {
	Total    int64                        `json:"total"`
	Page     int                          `json:"page"`
	PageSize int                          `json:"page_size"`
	Items    []ResponseSitemapArtworkItem `json:"items"`
}

type ResponseSitemapArtistItem struct {
	ID        string `json:"id"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Count     int64  `json:"count"`
}

type ResponseSitemapArtists struct {
	Total    int64                       `json:"total"`
	Page     int                         `json:"page"`
	PageSize int                         `json:"page_size"`
	Items    []ResponseSitemapArtistItem `json:"items"`
}

func sitemapCacheTTLSeconds(cfg runtimecfg.RestConfig) int {
	return max(cfg.Cache.DefaultTTL, 600)
}

func GetHandleSitemapSummary(cfg runtimecfg.RestConfig) fiber.Handler {
	var cache *ristretto.Cache[int, common.Response[ResponseSitemapSummary]]
	var err error
	if !cfg.Cache.Disable {
		cache, err = ristretto.NewCache(&ristretto.Config[int, common.Response[ResponseSitemapSummary]]{
			NumCounters:        128,
			MaxCost:            128,
			BufferItems:        64,
			IgnoreInternalCost: true,
			Cost:               func(common.Response[ResponseSitemapSummary]) int64 { return 1 },
		})
		if err != nil {
			log.Fatalf("failed to create sitemap summary cache: %v", err)
		}
	}
	ttlSeconds := sitemapCacheTTLSeconds(cfg)
	ttl := time.Duration(ttlSeconds) * time.Second

	return func(ctx fiber.Ctx) error {
		req := new(RequestSitemapSummary)
		if err := ctx.Bind().All(req); err != nil {
			return err
		}
		tagMinCount := req.TagMinCount
		if tagMinCount <= 0 {
			tagMinCount = 3
		}

		ctx.Set(fiber.HeaderCacheControl, fmt.Sprintf("public, max-age=%d", ttlSeconds))
		if cache != nil {
			if cached, found := cache.Get(tagMinCount); found {
				return ctx.JSON(cached)
			}
		}

		serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
		reqCtx := ctx.RequestCtx()

		artworksTotal, err := serv.CountArtworks(reqCtx, query.ArtworksDB{
			R18:        shared.R18TypeNone,
			HasPicture: true,
		})
		if err != nil {
			return err
		}
		artistsTotal, err := serv.CountSitemapArtists(reqCtx)
		if err != nil {
			return err
		}
		tagsTotal, err := serv.CountPopularTags(reqCtx, shared.R18TypeNone, tagMinCount)
		if err != nil {
			return err
		}

		resp := common.NewSuccess(ResponseSitemapSummary{
			ArtworksTotal: artworksTotal,
			ArtistsTotal:  artistsTotal,
			TagsTotal:     tagsTotal,
		})
		if cache != nil {
			cache.SetWithTTL(tagMinCount, *resp, 1, ttl)
		}
		return ctx.JSON(resp)
	}
}

func GetHandleSitemapArtworks(cfg runtimecfg.RestConfig) fiber.Handler {
	var cache *ristretto.Cache[string, common.Response[ResponseSitemapArtworks]]
	var err error
	if !cfg.Cache.Disable {
		cache, err = ristretto.NewCache(&ristretto.Config[string, common.Response[ResponseSitemapArtworks]]{
			NumCounters:        512,
			MaxCost:            512,
			BufferItems:        64,
			IgnoreInternalCost: true,
			Cost:               func(common.Response[ResponseSitemapArtworks]) int64 { return 1 },
		})
		if err != nil {
			log.Fatalf("failed to create sitemap artworks cache: %v", err)
		}
	}
	ttlSeconds := sitemapCacheTTLSeconds(cfg)
	ttl := time.Duration(ttlSeconds) * time.Second

	return func(ctx fiber.Ctx) error {
		req := new(RequestSitemapPage)
		if err := ctx.Bind().All(req); err != nil {
			return err
		}
		page := req.Page
		if page <= 0 {
			page = 1
		}
		pageSize := req.PageSize
		if pageSize <= 0 {
			pageSize = 1000
		}
		if pageSize > 1000 {
			pageSize = 1000
		}

		ctx.Set(fiber.HeaderCacheControl, fmt.Sprintf("public, max-age=%d", ttlSeconds))
		cacheKey := fmt.Sprintf("p=%d&ps=%d", page, pageSize)
		if cache != nil {
			if cached, found := cache.Get(cacheKey); found {
				return ctx.JSON(cached)
			}
		}

		serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
		reqCtx := ctx.RequestCtx()

		total, err := serv.CountArtworks(reqCtx, query.ArtworksDB{
			R18:        shared.R18TypeNone,
			HasPicture: true,
		})
		if err != nil {
			return err
		}

		artworks, err := serv.QuerySitemapArtworks(reqCtx, (page-1)*pageSize, pageSize)
		if err != nil {
			return err
		}

		items := make([]ResponseSitemapArtworkItem, 0, len(artworks))
		for _, art := range artworks {
			var imageURL string
			if len(art.Pictures) > 0 {
				thumb, regular := utils.PictureResponseUrl(ctx, art.Pictures[0], cfg)
				if regular != "" {
					imageURL = regular
				} else {
					imageURL = thumb
				}
			}
			ts := art.UpdatedAt
			if ts.IsZero() {
				ts = art.CreatedAt
			}
			items = append(items, ResponseSitemapArtworkItem{
				ID:        art.ID.Hex(),
				Title:     art.Title,
				UpdatedAt: ts.UTC().Format(time.RFC3339),
				Image:     imageURL,
			})
		}

		resp := common.NewSuccess(ResponseSitemapArtworks{
			Total:    total,
			Page:     page,
			PageSize: pageSize,
			Items:    items,
		})
		if cache != nil {
			cache.SetWithTTL(cacheKey, *resp, 1, ttl)
		}
		return ctx.JSON(resp)
	}
}

func GetHandleSitemapArtists(cfg runtimecfg.RestConfig) fiber.Handler {
	var cache *ristretto.Cache[string, common.Response[ResponseSitemapArtists]]
	var err error
	if !cfg.Cache.Disable {
		cache, err = ristretto.NewCache(&ristretto.Config[string, common.Response[ResponseSitemapArtists]]{
			NumCounters:        512,
			MaxCost:            512,
			BufferItems:        64,
			IgnoreInternalCost: true,
			Cost:               func(common.Response[ResponseSitemapArtists]) int64 { return 1 },
		})
		if err != nil {
			log.Fatalf("failed to create sitemap artists cache: %v", err)
		}
	}
	ttlSeconds := sitemapCacheTTLSeconds(cfg)
	ttl := time.Duration(ttlSeconds) * time.Second

	return func(ctx fiber.Ctx) error {
		req := new(RequestSitemapPage)
		if err := ctx.Bind().All(req); err != nil {
			return err
		}
		page := req.Page
		if page <= 0 {
			page = 1
		}
		pageSize := req.PageSize
		if pageSize <= 0 {
			pageSize = 1000
		}

		ctx.Set(fiber.HeaderCacheControl, fmt.Sprintf("public, max-age=%d", ttlSeconds))
		cacheKey := fmt.Sprintf("p=%d&ps=%d", page, pageSize)
		if cache != nil {
			if cached, found := cache.Get(cacheKey); found {
				return ctx.JSON(cached)
			}
		}

		serv := common.MustGetState[*service.Service](ctx, common.StateKeyService)
		reqCtx := ctx.RequestCtx()

		total, err := serv.CountSitemapArtists(reqCtx)
		if err != nil {
			return err
		}
		artists, err := serv.QuerySitemapArtists(reqCtx, (page-1)*pageSize, pageSize)
		if err != nil {
			return err
		}

		items := make([]ResponseSitemapArtistItem, 0, len(artists))
		for _, artist := range artists {
			var updatedAt string
			if !artist.UpdatedAt.IsZero() {
				updatedAt = artist.UpdatedAt.UTC().Format(time.RFC3339)
			}
			items = append(items, ResponseSitemapArtistItem{
				ID:        artist.ID.Hex(),
				UpdatedAt: updatedAt,
				Count:     artist.Count,
			})
		}

		resp := common.NewSuccess(ResponseSitemapArtists{
			Total:    total,
			Page:     page,
			PageSize: pageSize,
			Items:    items,
		})
		if cache != nil {
			cache.SetWithTTL(cacheKey, *resp, 1, ttl)
		}
		return ctx.JSON(resp)
	}
}
