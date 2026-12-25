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

func (d *DB) IncreaseApiKeyUsed(ctx context.Context, key string) error {
	return d.db.WithContext(ctx).Model(&entity.ApiKey{}).Where("key = ?", key).Update("used", gorm.Expr("used + ?", 1)).Error
}

// TryConsumeApiKeyQuota atomically increments used iff quota is unlimited (0) or used < quota.
func (d *DB) TryConsumeApiKeyQuota(ctx context.Context, key string) (bool, error) {
	res := d.db.WithContext(ctx).Model(&entity.ApiKey{}).
		Where("key = ? AND (quota = 0 OR used < quota)", key).
		Update("used", gorm.Expr("used + ?", 1))
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

func (d *DB) AddApiKeyQuota(ctx context.Context, key string, quota int) error {
	if quota == 0 {
		_, err := d.GetApiKeyByKey(ctx, key)
		return err
	}
	res := d.db.WithContext(ctx).Model(&entity.ApiKey{}).Where("key = ?", key).Update("quota", gorm.Expr("quota + ?", quota))
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		if _, err := d.GetApiKeyByKey(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// AdjustApiKeyQuota atomically applies a signed delta to a finite API key quota
// (requiring quota > 0 and quota + delta > 0). Returns the updated key entity.
func (d *DB) AdjustApiKeyQuota(ctx context.Context, key string, delta int) (*entity.ApiKey, bool, error) {
	if delta == 0 {
		ent, err := d.GetApiKeyByKey(ctx, key)
		if err != nil {
			return nil, false, err
		}
		if ent.Quota == 0 {
			return ent, false, nil
		}
		return ent, true, nil
	}
	res := d.db.WithContext(ctx).Model(&entity.ApiKey{}).
		Where("key = ? AND quota > 0 AND quota + ? > 0", key, delta).
		Update("quota", gorm.Expr("quota + ?", delta))
	if res.Error != nil {
		return nil, false, res.Error
	}
	ent, err := d.GetApiKeyByKey(ctx, key)
	if err != nil {
		return nil, false, err
	}
	return ent, res.RowsAffected == 1, nil
}

func (d *DB) SetApiKeyQuota(ctx context.Context, key string, quota int) error {
	res := d.db.WithContext(ctx).Model(&entity.ApiKey{}).Where("key = ?", key).Update("quota", quota)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		if _, err := d.GetApiKeyByKey(ctx, key); err != nil {
			return err
		}
	}
	return nil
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
