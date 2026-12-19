package database

import (
	"context"

	"github.com/corona10/goimagehash"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/model/query"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func (d *DB) GetPictureByID(ctx context.Context, id ouid.OUID) (*entity.Picture, error) {
	pic, err := gorm.G[entity.Picture](d.db).
		Where("id = ?", id).
		Preload("Artwork", nil).
		First(ctx)
	if err != nil {
		return nil, err
	}
	return &pic, nil
}

// DeletePictureByID removes a picture and its vision data in one transaction.
func (d *DB) DeletePictureByID(ctx context.Context, id ouid.OUID) error {
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := deleteVisionRowsForPictures(tx, []ouid.OUID{id}); err != nil {
			return err
		}
		res := tx.Where("id = ?", id).Delete(&entity.Picture{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

func (d *DB) ReorderArtworkPicturesByID(ctx context.Context, artworkID ouid.OUID) error {
	// 将 artwork 的 pictures 的 order_index 重设为连续的数字, 从 0 开始
	var pictures []entity.Picture
	err := d.db.WithContext(ctx).Model(&entity.Picture{}).Where("artwork_id = ?", artworkID).Order("order_index ASC").Find(&pictures).Error
	if err != nil {
		return err
	}
	for i := range pictures {
		pictures[i].OrderIndex = uint(i)
	}
	return d.db.WithContext(ctx).Save(&pictures).Error
}

func (d *DB) QueryPicturesByPhash(ctx context.Context, que query.PicturesPhash) ([]*entity.Picture, error) {
	input := que.Input
	inputHash, err := goimagehash.ImageHashFromString(input)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.WithContext(ctx).Model(&entity.Picture{}).
		Select("id", "artwork_id", "phash").
		Where("phash IS NOT NULL AND phash <> ''").Rows()
	if err != nil {
		return nil, err
	}

	type phashRow struct {
		ID        ouid.OUID
		ArtworkID ouid.OUID
		Phash     string
	}
	var matched []phashRow
	for rows.Next() {
		var row phashRow
		if err := rows.Scan(&row.ID, &row.ArtworkID, &row.Phash); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if row.Phash == "" {
			continue
		}
		picHash, err := goimagehash.ImageHashFromString(row.Phash)
		if err != nil {
			continue
		}
		distance, err := inputHash.Distance(picHash)
		if err != nil {
			continue
		}
		if distance <= que.Distance {
			matched = append(matched, row)
			if que.Limit > 0 && len(matched) >= que.Limit {
				break
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	result := make([]*entity.Picture, 0, len(matched))
	for _, m := range matched {
		pic, err := d.GetPictureByID(ctx, m.ID)
		if err != nil {
			continue
		}
		aw, err := d.GetArtworkByID(ctx, m.ArtworkID)
		if err != nil {
			continue
		}
		pic.Artwork = aw
		result = append(result, pic)
	}
	return result, nil
}

func (d *DB) UpdatePictureTelegramInfoByID(ctx context.Context, id ouid.OUID, tgInfo *shared.TelegramInfo) (*entity.Picture, error) {
	pic, err := d.GetPictureByID(ctx, id)
	if err != nil {
		return nil, err
	}
	pic.TelegramInfo = datatypes.NewJSONType(*tgInfo)
	err = d.db.WithContext(ctx).Save(pic).Error
	if err != nil {
		return nil, err
	}
	return pic, nil
}

// RandomPictures implements repo.Picture.
func (d *DB) RandomPictures(ctx context.Context, limit int) ([]*entity.Picture, error) {
	var pics []*entity.Picture
	err := d.db.WithContext(ctx).Model(&entity.Picture{}).Order("RANDOM()").
		Limit(limit).
		Preload("Artwork", nil).
		Find(&pics).Error
	if err != nil {
		return nil, err
	}
	return pics, nil
}

func (d *DB) SavePicture(ctx context.Context, pic *entity.Picture) error {
	return d.db.WithContext(ctx).Save(pic).Error
}
