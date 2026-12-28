package handlers

import (
	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/interface/rest/common"
	"github.com/krau/ManyACG/internal/shared"
)

func Register(router fiber.Router, cfg runtimecfg.RestConfig, app runtimecfg.AppConfig, hasTelegramBot bool, mountAdmin bool) {
	router.Get("/myip", MyIP(cfg))
	if app.IsMain() {
		// Legacy aliases kept for backwards compatibility.
		legacyArtworkGroup := router.Group("/artwork")
		legacyArtworkGroup.Get("/fetch", common.RequireAPIKey(shared.PermissionFetchArtwork), HandleFetchArtwork)
		legacyArtworkGroup.Post("/fetch", common.RequireAPIKey(shared.PermissionFetchArtwork), HandleFetchArtwork)
		if hasTelegramBot {
			legacyBotGroup := router.Group("/bot")
			legacyBotGroup.Get("/send_artwork_info", common.RequireAPIKey(shared.PermissionSendArtworkInfo), HandleSendArtworkInfoByTelegramBot)
			legacyBotGroup.Post("/send_artwork_info", common.RequireAPIKey(shared.PermissionSendArtworkInfo), HandleSendArtworkInfoByTelegramBot)
		}
		if mountAdmin {
			RegisterAdmin(router.Group("/admin"), cfg, hasTelegramBot)
		}
	}
	if !app.Capabilities.Has(runtimecfg.CapabilityRead) {
		return
	}

	router.Get("/atom", GenerateAtomFeed)

	artworkGroup := router.Group("/artwork")
	artworkGroup.Get("/random/preview", HandleRandomPreviewArtworks)
	artworkGroup.Get("/random", HandleRandomArtworks)
	artworkGroup.Post("/random", HandleRandomArtworks)
	artworkGroup.Get("/list", GetHandleListArtworks(cfg))
	artworkGroup.Post("/list", GetHandleListArtworks(cfg))
	artworkGroup.Get("/count", HandleCountArtwork)
	artworkGroup.Get("/:id", HandleGetArtworkByID)

	pictureGroup := router.Group("/picture")
	pictureGroup.Get("/objects/:id", HandleGetPictureObjects)
	pictureGroup.Get("/file/:size/:id", NewSizedPictureFileHandler(app.IsMain()))
	pictureGroup.Get("/file/:id", HandleGetPictureFileByID)
	pictureGroup.Get("/random", HandleGetRandomPicture)

	artistGroup := router.Group("/artist")
	artistGroup.Get("/:id", HandleGetArtistByID)

	tagGroup := router.Group("/tag")
	tagGroup.Get("/random", HandleGetRandomTags)
	tagGroup.Get("/popular", GetHandlePopularTags(cfg))

	sitemapGroup := router.Group("/sitemap")
	sitemapGroup.Get("/summary", GetHandleSitemapSummary(cfg))
	sitemapGroup.Get("/artworks", GetHandleSitemapArtworks(cfg))
	sitemapGroup.Get("/artists", GetHandleSitemapArtists(cfg))
}

// RegisterAdmin mounts all programmatic admin/write endpoints under the given router (typically /api/v1/admin).
func RegisterAdmin(admin fiber.Router, cfg runtimecfg.RestConfig, hasTelegramBot bool) {
	admin.Post("/uploads", common.RequireAPIKey(shared.PermissionPostArtwork), HandleStageUpload)
	admin.Delete("/uploads/:upload_id", common.RequireAPIKey(shared.PermissionPostArtwork), HandleDeleteStagedUpload)

	artworks := admin.Group("/artworks")
	artworks.Post("/fetch", common.RequireAPIKey(shared.PermissionFetchArtwork), HandleFetchArtwork)
	artworks.Get("/cache/:cache_id/picture/:index", common.RequireAPIKey(shared.PermissionFetchArtwork), HandleGetCachedArtworkPicture)
	artworks.Delete("/cache", common.RequireAPIKey(shared.PermissionEditArtwork), HandleRefreshArtworkCache)
	artworks.Post("/dedup", common.RequireAnyAPIKey(shared.PermissionFetchArtwork, shared.PermissionPostArtwork), HandleDedupArtwork)
	artworks.Post("/publish", common.RequireAPIKey(shared.PermissionPostArtwork), HandlePublishArtwork)
	artworks.Post("/import", common.RequireAPIKey(shared.PermissionPostArtwork), HandleImportArtwork)
	artworks.Get("/publish/jobs/:job_id", common.RequireAPIKey(shared.PermissionPostArtwork), HandleGetPublishJob)

	artworks.Patch("/:id", common.RequireAPIKey(shared.PermissionEditArtwork), HandlePatchArtwork)
	artworks.Delete("/:id", common.RequireAPIKey(shared.PermissionDeleteArtwork), HandleDeleteArtwork)
	artworks.Delete("/:id/pictures/:picture_id", common.RequireAPIKey(shared.PermissionDeleteArtwork), HandleDeleteArtworkPicture)
	artworks.Post("/:id/autotag", common.RequireAPIKey(shared.PermissionEditArtwork), HandleAutoTagArtwork)
	artworks.Post("/:id/reindex", common.RequireAPIKey(shared.PermissionEditArtwork), HandleReindexArtwork)

	if hasTelegramBot {
		tg := admin.Group("/telegram")
		tg.Post("/artworks/:id/recaption", common.RequireAPIKey(shared.PermissionEditArtwork), HandleRecaptionArtwork)
		tg.Delete("/artworks/:id/messages", common.RequireAPIKey(shared.PermissionDeleteArtwork), HandleDeleteArtworkTelegramMessages)
		tg.Delete("/messages", common.RequireAPIKey(shared.PermissionDeleteArtwork), HandleDeleteTelegramMessages)
		tg.Post("/send_artwork_info", common.RequireAPIKey(shared.PermissionSendArtworkInfo), HandleAdminSendArtworkInfoByTelegramBot)
		tg.Post("/sendto", common.RequireAPIKey(shared.PermissionPostArtwork), HandleSendtoChatByTelegramBot)
	}
}
