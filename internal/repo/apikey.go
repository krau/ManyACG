package repo

import (
	"context"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/unvgo/ouid"
)

type APIKey interface {
	CreateApiKey(ctx context.Context, apikey *entity.ApiKey) (*ouid.OUID, error)
	GetApiKeyByKey(ctx context.Context, key string) (*entity.ApiKey, error)
	GetApiKeyByID(ctx context.Context, id ouid.OUID) (*entity.ApiKey, error)
	ListApiKeys(ctx context.Context) ([]*entity.ApiKey, error)
	IncreaseApiKeyUsed(ctx context.Context, key string) error
	TryConsumeApiKeyQuota(ctx context.Context, key string) (bool, error)
	AddApiKeyQuota(ctx context.Context, key string, quota int) error
	AdjustApiKeyQuota(ctx context.Context, key string, delta int) (*entity.ApiKey, bool, error)
	SetApiKeyQuota(ctx context.Context, key string, quota int) error
	DeleteApiKey(ctx context.Context, key string) error
	DeleteApiKeyByID(ctx context.Context, id ouid.OUID) error
}
