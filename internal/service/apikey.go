package service

import (
	"context"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
)

func (s *Service) CreateApiKey(ctx context.Context, key string, quota int, permissions []shared.Permission, description string) (*entity.ApiKey, error) {
	apiKey := &entity.ApiKey{
		Key:         key,
		Quota:       quota,
		Used:        0,
		Permissions: datatypes.NewJSONSlice(permissions),
		Description: description,
	}
	_, err := s.repos.APIKey().CreateApiKey(ctx, apiKey)
	if err != nil {
		return nil, err
	}
	return s.repos.APIKey().GetApiKeyByKey(ctx, key)
}

func (s *Service) GetApiKeyByKey(ctx context.Context, key string) (*entity.ApiKey, error) {
	return s.repos.APIKey().GetApiKeyByKey(ctx, key)
}

func (s *Service) GetApiKeyByID(ctx context.Context, id ouid.OUID) (*entity.ApiKey, error) {
	return s.repos.APIKey().GetApiKeyByID(ctx, id)
}

func (s *Service) ListApiKeys(ctx context.Context) ([]*entity.ApiKey, error) {
	return s.repos.APIKey().ListApiKeys(ctx)
}

func (s *Service) IncreaseApiKeyUsed(ctx context.Context, key string) error {
	return s.repos.APIKey().IncreaseApiKeyUsed(ctx, key)
}

func (s *Service) TryConsumeApiKeyQuota(ctx context.Context, key string) (bool, error) {
	return s.repos.APIKey().TryConsumeApiKeyQuota(ctx, key)
}

func (s *Service) AddApiKeyQuota(ctx context.Context, key string, quota int) error {
	return s.repos.APIKey().AddApiKeyQuota(ctx, key, quota)
}

func (s *Service) AdjustApiKeyQuota(ctx context.Context, key string, delta int) (*entity.ApiKey, bool, error) {
	return s.repos.APIKey().AdjustApiKeyQuota(ctx, key, delta)
}

func (s *Service) SetApiKeyQuota(ctx context.Context, key string, quota int) error {
	return s.repos.APIKey().SetApiKeyQuota(ctx, key, quota)
}

func (s *Service) DeleteApiKey(ctx context.Context, key string) error {
	return s.repos.APIKey().DeleteApiKey(ctx, key)
}

func (s *Service) DeleteApiKeyByID(ctx context.Context, id ouid.OUID) error {
	return s.repos.APIKey().DeleteApiKeyByID(ctx, id)
}
