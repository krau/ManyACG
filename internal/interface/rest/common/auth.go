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

func requireAPIKeyMiddleware(perm shared.Permission, checkQuota bool) fiber.Handler {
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
		if checkQuota && !keyEnt.CanUse() {
			return NewError(fiber.StatusForbidden, "api key quota exceeded")
		}
		ctx.Locals(localKeyAPIKey, keyEnt)
		return ctx.Next()
	}
}

// RequireAPIKey returns middleware that authenticates the API key, checks the required permission,
// and verifies quota. Call ConsumeAPIKeyQuota inside the handler after input validation succeeds.
func RequireAPIKey(perm shared.Permission) fiber.Handler {
	return requireAPIKeyMiddleware(perm, true)
}

// RequireAPIKeyAllowExhausted authenticates the key and checks permission without failing when
// quota is exhausted (used for read-only job polling so callers with quota=1 can poll their submitted job).
func RequireAPIKeyAllowExhausted(perm shared.Permission) fiber.Handler {
	return requireAPIKeyMiddleware(perm, false)
}

// GetAuthenticatedAPIKey returns the API key entity set by RequireAPIKey, if any.
func GetAuthenticatedAPIKey(ctx fiber.Ctx) *entity.ApiKey {
	val := ctx.Locals(localKeyAPIKey)
	if keyEnt, ok := val.(*entity.ApiKey); ok {
		return keyEnt
	}
	return nil
}

// ConsumeAPIKeyQuota atomically consumes one unit of quota for the authenticated API key,
// returning 403 Forbidden if concurrent requests exhausted the quota.
func ConsumeAPIKeyQuota(ctx fiber.Ctx) error {
	keyEnt := GetAuthenticatedAPIKey(ctx)
	if keyEnt == nil {
		return nil
	}
	serv, ok := GetState[*service.Service](ctx, StateKeyService)
	if !ok || serv == nil {
		return nil
	}
	consumed, err := serv.TryConsumeApiKeyQuota(ctx.RequestCtx(), keyEnt.Key)
	if err != nil {
		return err
	}
	if !consumed {
		return NewError(fiber.StatusForbidden, "api key quota exceeded")
	}
	return nil
}
