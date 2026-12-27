package common

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
)

const localKeyAPIKey = "auth_api_key"

// ExtractAPIKey reads the API key from X-API-KEY or Authorization: Bearer <token>.
func ExtractAPIKey(ctx fiber.Ctx) string {
	if key := strings.TrimSpace(ctx.Get("X-API-KEY")); key != "" {
		return key
	}
	auth := strings.TrimSpace(ctx.Get(fiber.HeaderAuthorization))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

// RequireAPIKey returns middleware that authenticates the API key and checks the required permission.
func RequireAPIKey(perm shared.Permission) fiber.Handler {
	return func(ctx fiber.Ctx) error {
		key := ExtractAPIKey(ctx)
		if key == "" {
			return NewError(fiber.StatusUnauthorized, "api key is required")
		}
		serv := MustGetState[*service.Service](ctx, StateKeyService)
		keyEnt, err := serv.GetApiKeyByKey(ctx.RequestCtx(), key)
		if err != nil {
			if errors.Is(err, errs.ErrRecordNotFound) {
				return NewError(fiber.StatusUnauthorized, "invalid api key")
			}
			return err
		}
		if keyEnt == nil {
			return NewError(fiber.StatusUnauthorized, "invalid api key")
		}
		if !keyEnt.HasPermission(perm) {
			return NewError(fiber.StatusForbidden, "api key does not have permission: "+perm.String())
		}
		ctx.Locals(localKeyAPIKey, keyEnt)
		return ctx.Next()
	}
}

// GetAuthenticatedAPIKey returns the API key entity set by RequireAPIKey, if any.
func GetAuthenticatedAPIKey(ctx fiber.Ctx) *entity.ApiKey {
	val := ctx.Locals(localKeyAPIKey)
	if keyEnt, ok := val.(*entity.ApiKey); ok {
		return keyEnt
	}
	return nil
}
