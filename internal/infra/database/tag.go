package database

import (
	"context"
	"errors"
	"fmt"

	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/unvgo/ouid"
	"gorm.io/gorm"
)

func (d *DB) GetTagByName(ctx context.Context, name string) (*entity.Tag, error) {
	tag, err := gorm.G[entity.Tag](d.db).
		Where("name = ?", name).
		Preload("Alias", nil).
		First(ctx)
	if err != nil {
		return nil, err
	}
	return &tag, nil
}

func (d *DB) GetAliasTagByName(ctx context.Context, name string) (*entity.TagAlias, error) {
	alias, err := gorm.G[entity.TagAlias](d.db).
		Where("alias = ?", name).
		First(ctx)
	if err != nil {
		return nil, err
	}
	return &alias, nil
}

func (d *DB) GetTagByID(ctx context.Context, id ouid.OUID) (*entity.Tag, error) {
	tag, err := gorm.G[entity.Tag](d.db).
		Where("id = ?", id).
		Preload("Alias", nil).
		First(ctx)
	if err != nil {
		return nil, err
	}
	return &tag, nil
}

func (d *DB) GetTagByNameWithAlias(ctx context.Context, name string) (*entity.Tag, error) {
	tag, err := gorm.G[entity.Tag](d.db).
		Where("name = ?", name).
		Preload("Alias", nil).
		First(ctx)
	if err == nil {
		return &tag, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	alias, err := gorm.G[entity.TagAlias](d.db).
		Where("alias = ?", name).
		First(ctx)
	if err != nil {
		return nil, err
	}
	tag, err = gorm.G[entity.Tag](d.db).
		Where("id = ?", alias.TagID).
		Preload("Alias", nil).
		First(ctx)
	if err != nil {
		return nil, err
	}
	return &tag, nil
}

func (d *DB) CreateTag(ctx context.Context, tag *entity.Tag) (*entity.Tag, error) {
	result := gorm.WithResult()
	err := gorm.G[entity.Tag](d.db, result).Create(ctx, tag)
	if err != nil {
		return nil, err
	}
	return tag, nil
}

func (d *DB) UpdateTagAlias(ctx context.Context, id ouid.OUID, alias []*entity.TagAlias) error {
	var tag entity.Tag
	err := d.db.WithContext(ctx).Model(&entity.Tag{}).Where("id = ?", id).First(&tag).Error
	if err != nil {
		return err
	}
	return d.db.WithContext(ctx).Model(&tag).Association("Alias").Replace(alias)
}

func (d *DB) DeleteTagByID(ctx context.Context, id ouid.OUID) error {
	n, err := gorm.G[entity.Tag](d.db).Where("id = ?", id).Delete(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// MigrateTagAlias 迁移别名标签到目标标签，并删除别名标签
//
// 返回受影响的 artwork ids
func (d *DB) MigrateTagAlias(ctx context.Context, aliasTagID, targetTagID ouid.OUID) ([]ouid.OUID, error) {
	var affected []ouid.OUID

	err := d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 所有拥有 aliasTagID 的 artwork_id, 即受影响的 artworks
		rows, err := tx.Raw(`SELECT DISTINCT artwork_id FROM artwork_tags WHERE tag_id = ?`, aliasTagID).Rows()
		if err != nil {
			return fmt.Errorf("select affected artworks: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var aid ouid.OUID
			if err := rows.Scan(&aid); err != nil {
				return fmt.Errorf("scan artwork id: %w", err)
			}
			affected = append(affected, aid)
		}

		if err := tx.Exec(`
			INSERT INTO artwork_tags (artwork_id, tag_id)
			SELECT artwork_id, ?
			FROM artwork_tags
			WHERE tag_id = ?
			AND artwork_id NOT IN (
				SELECT artwork_id FROM artwork_tags WHERE tag_id = ?
			)
		`, targetTagID, aliasTagID, targetTagID).Error; err != nil {
			return fmt.Errorf("insert new tag references: %w", err)
		}

		if err := tx.Exec(`DELETE FROM artwork_tags WHERE tag_id = ?`, aliasTagID).Error; err != nil {
			return fmt.Errorf("delete old tag references: %w", err)
		}

		res := tx.Where("id = ?", aliasTagID).Delete(&entity.Tag{})
		if res.Error != nil {
			return fmt.Errorf("delete alias tag: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return affected, nil
}

// func (d *DB) MigrateTagAlias(ctx context.Context, aliasTagID, targetTagID ouid.OUID) error {
// 	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
// 		// 迁移 aliasTagID 的作品引用到 targetTagID（去重）
// 		if err := tx.Exec(`
// 			INSERT INTO artwork_tags (artwork_id, tag_id)
// 			SELECT artwork_id, ?
// 			FROM artwork_tags
// 			WHERE tag_id = ?
// 			AND artwork_id NOT IN (
// 				SELECT artwork_id FROM artwork_tags WHERE tag_id = ?
// 			)
// 		`, targetTagID, aliasTagID, targetTagID).Error; err != nil {
// 			return fmt.Errorf("insert new tag references: %w", err)
// 		}

// 		// 删除 aliasTagID 的旧关联
// 		if err := tx.Exec(`DELETE FROM artwork_tags WHERE tag_id = ?`, aliasTagID).Error; err != nil {
// 			return fmt.Errorf("delete old tag references: %w", err)
// 		}

// 		// 删除 tag 表中 aliasTagID 的记录
// 		res := tx.Where("id = ?", aliasTagID).Delete(&entity.Tag{})
// 		if res.Error != nil {
// 			return fmt.Errorf("delete alias tag: %w", res.Error)
// 		}
// 		if res.RowsAffected == 0 {
// 			return gorm.ErrRecordNotFound
// 		}
// 		return nil
// 	})
// }

func (d *DB) RandomTags(ctx context.Context, limit int) ([]*entity.Tag, error) {
	var tags []*entity.Tag
	err := d.db.WithContext(ctx).Model(&entity.Tag{}).
		Preload("Alias", nil).
		Order("RANDOM()").
		Limit(limit).
		Find(&tags).Error
	if err != nil {
		return nil, err
	}
	return tags, nil
}

func (d *DB) popularTagsBase(ctx context.Context, r18 shared.R18Type) *gorm.DB {
	q := d.db.WithContext(ctx).
		Table("tags t").
		Joins("JOIN artwork_tags at ON at.tag_id = t.id").
		Joins("JOIN artworks a ON a.id = at.artwork_id").
		Where("EXISTS (SELECT 1 FROM pictures p WHERE p.artwork_id = a.id)")
	if r18 != shared.R18TypeAll {
		q = q.Where("a.r18 = ?", r18 == shared.R18TypeR18)
	}
	return q
}

func (d *DB) PopularTags(ctx context.Context, r18 shared.R18Type, minCount int, limit int) ([]*dto.PopularTag, error) {
	if minCount < 1 {
		minCount = 1
	}
	q := d.popularTagsBase(ctx, r18).
		Select("t.id AS id, t.name AS name, COUNT(DISTINCT a.id) AS count").
		Group("t.id, t.name").
		Having("COUNT(DISTINCT a.id) >= ?", minCount).
		Order("count DESC, t.name ASC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var tags []*dto.PopularTag
	if err := q.Scan(&tags).Error; err != nil {
		return nil, err
	}
	return tags, nil
}

func (d *DB) CountPopularTags(ctx context.Context, r18 shared.R18Type, minCount int) (int64, error) {
	if minCount < 1 {
		minCount = 1
	}
	sub := d.popularTagsBase(ctx, r18).
		Select("t.id").
		Group("t.id").
		Having("COUNT(DISTINCT a.id) >= ?", minCount)
	var total int64
	if err := d.db.WithContext(ctx).Table("(?) AS popular_tags", sub).Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}
