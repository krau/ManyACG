package service

import (
	"context"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
)

func (s *Service) CreateApiKey(ctx context.Context, key string, permissions []shared.Permission, description string) (*entity.ApiKey, error) {
	apiKey := &entity.ApiKey{
		Key:         key,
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

func (s *Service) DeleteApiKey(ctx context.Context, key string) error {
	return s.repos.APIKey().DeleteApiKey(ctx, key)
}

func (s *Service) DeleteApiKeyByID(ctx context.Context, id ouid.OUID) error {
	return s.repos.APIKey().DeleteApiKeyByID(ctx, id)
}
