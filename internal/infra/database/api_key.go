package database

import (
	"context"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/unvgo/ouid"
	"gorm.io/gorm"
)

func (d *DB) CreateApiKey(ctx context.Context, apiKey *entity.ApiKey) (*ouid.OUID, error) {
	result := gorm.WithResult()
	err := gorm.G[entity.ApiKey](d.db, result).Create(ctx, apiKey)
	if err != nil {
		return nil, err
	}
	return &apiKey.ID, nil
}

func (d *DB) GetApiKeyByKey(ctx context.Context, key string) (*entity.ApiKey, error) {
	res, err := gorm.G[entity.ApiKey](d.db).Where("key = ?", key).First(ctx)
	if err != nil {
		return nil, err
	}
	return &res, err
}

func (d *DB) GetApiKeyByID(ctx context.Context, id ouid.OUID) (*entity.ApiKey, error) {
	res, err := gorm.G[entity.ApiKey](d.db).Where("id = ?", id).First(ctx)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func (d *DB) ListApiKeys(ctx context.Context) ([]*entity.ApiKey, error) {
	var keys []*entity.ApiKey
	if err := d.db.WithContext(ctx).Order("id ASC").Find(&keys).Error; err != nil {
		return nil, err
	}
	return keys, nil
}

func (d *DB) DeleteApiKey(ctx context.Context, key string) error {
	n, err := gorm.G[entity.ApiKey](d.db).Where("key = ?", key).Delete(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (d *DB) DeleteApiKeyByID(ctx context.Context, id ouid.OUID) error {
	n, err := gorm.G[entity.ApiKey](d.db).Where("id = ?", id).Delete(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
