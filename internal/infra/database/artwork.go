package database

import (
	"context"

	"github.com/krau/ManyACG/internal/model/converter"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/model/query"
	"github.com/unvgo/ouid"
	"gorm.io/gorm"
)

func (d *DB) CreateArtwork(ctx context.Context, artwork *entity.Artwork) (*ouid.OUID, error) {
	result := gorm.WithResult()
	err := gorm.G[entity.Artwork](d.db, result).Create(ctx, artwork)
	if err != nil {
		return nil, err
	}
	return &artwork.ID, nil
}

func (d *DB) GetArtworkByID(ctx context.Context, id ouid.OUID) (*entity.Artwork, error) {
	var artwork entity.Artwork
	err := d.db.WithContext(ctx).Model(&entity.Artwork{}).
		Scopes(applyArtworkPreloads()).
		Where("id = ?", id).
		First(&artwork).Error
	if err != nil {
		return nil, err
	}
	return &artwork, nil
}

func (d *DB) GetArtworksByIDs(ctx context.Context, ids []ouid.OUID) ([]*entity.Artwork, error) {
	if len(ids) == 0 {
		return []*entity.Artwork{}, nil
	}
	var artworks []*entity.Artwork
	err := d.db.WithContext(ctx).Model(&entity.Artwork{}).
		Scopes(applyArtworkPreloads()).
		Where("id IN ?", ids).
		Find(&artworks).Error
	if err != nil {
		return nil, err
	}
	return artworks, nil
}

func (d *DB) GetArtworkSearchDocuments(ctx context.Context, ids []ouid.OUID) ([]*dto.ArtworkSearchDocument, error) {
	if len(ids) == 0 {
		return []*dto.ArtworkSearchDocument{}, nil
	}
	var artworks []*entity.Artwork
	err := d.db.WithContext(ctx).Model(&entity.Artwork{}).
		Select("id", "title", "description", "r18", "artist_id").
		Preload("Artist", func(db *gorm.DB) *gorm.DB {
			return db.Select("id", "name")
		}).
		Preload("Tags", func(db *gorm.DB) *gorm.DB {
			return db.Select("id", "name")
		}).
		Preload("Tags.Alias", func(db *gorm.DB) *gorm.DB {
			return db.Select("id", "tag_id", "alias")
		}).
		Where("id IN ?", ids).
		Find(&artworks).Error
	if err != nil {
		return nil, err
	}
	docs := make([]*dto.ArtworkSearchDocument, len(artworks))
	for i, artwork := range artworks {
		docs[i] = converter.EntityArtworkToSearchDocument(artwork)
	}
	return docs, nil
}

func (d *DB) GetArtworkIDs(ctx context.Context, after ouid.OUID, limit int) ([]ouid.OUID, error) {
	que := d.db.WithContext(ctx).Model(&entity.Artwork{}).Order("id ASC").Limit(limit)
	if !after.IsZero() {
		que = que.Where("id > ?", after)
	}
	var ids []ouid.OUID
	if err := que.Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func (d *DB) GetArtworkByURL(ctx context.Context, url string) (*entity.Artwork, error) {
	var artwork entity.Artwork
	err := d.db.WithContext(ctx).Model(&entity.Artwork{}).
		Scopes(applyArtworkPreloads()).
		Where("source_url = ?", url).
		First(&artwork).Error
	if err != nil {
		return nil, err
	}
	return &artwork, nil
}

func (d *DB) DeleteArtworkByID(ctx context.Context, id ouid.OUID) error {
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var pictureIDs []ouid.OUID
		if err := tx.Model(&entity.Picture{}).
			Where("artwork_id = ?", id).
			Pluck("id", &pictureIDs).Error; err != nil {
			return err
		}
		if err := deleteVisionRowsForPictures(tx, pictureIDs); err != nil {
			return err
		}
		res := tx.Where("id = ?", id).Delete(&entity.Artwork{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

func (d *DB) DeleteArtworkByURL(ctx context.Context, url string) error {
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var artwork entity.Artwork
		if err := tx.Select("id").Where("source_url = ?", url).First(&artwork).Error; err != nil {
			return err
		}
		var pictureIDs []ouid.OUID
		if err := tx.Model(&entity.Picture{}).
			Where("artwork_id = ?", artwork.ID).
			Pluck("id", &pictureIDs).Error; err != nil {
			return err
		}
		if err := deleteVisionRowsForPictures(tx, pictureIDs); err != nil {
			return err
		}
		res := tx.Where("id = ?", artwork.ID).Delete(&entity.Artwork{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

// UpdateArtwork updates non-zero fields in the patch.
func (d *DB) UpdateArtwork(ctx context.Context, patch *entity.Artwork) error {
	if patch.ID.IsZero() {
		return gorm.ErrInvalidData
	}
	_, err := gorm.G[entity.Artwork](d.db).Where("id = ?", patch.ID).Updates(ctx, *patch)
	return err
}

// UpdateArtworkByMap updates all given fields in the patch map.
func (d *DB) UpdateArtworkByMap(ctx context.Context, id ouid.OUID, patch map[string]any) error {
	if id.IsZero() {
		return gorm.ErrInvalidData
	}
	if len(patch) == 0 {
		return nil
	}
	return d.db.WithContext(ctx).Model(&entity.Artwork{}).Where("id = ?", id).Updates(patch).Error
}

func (d *DB) UpdateArtworkPictures(ctx context.Context, id ouid.OUID, pics []*entity.Picture) error {
	if id.IsZero() {
		return gorm.ErrInvalidData
	}
	if len(pics) == 0 {
		return gorm.ErrInvalidData
	}
	for _, pic := range pics {
		pic.ArtworkID = id
	}
	var existing entity.Artwork
	if err := d.db.WithContext(ctx).First(&existing, id).Error; err != nil {
		return err
	}
	return d.db.WithContext(ctx).Model(&existing).Association("Pictures").Replace(pics)
}

func (d *DB) UpdateArtworkTags(ctx context.Context, id ouid.OUID, tags []*entity.Tag) error {
	if id.IsZero() {
		return gorm.ErrInvalidData
	}
	var existing entity.Artwork
	if err := d.db.WithContext(ctx).First(&existing, id).Error; err != nil {
		return err
	}
	return d.db.WithContext(ctx).Model(&existing).Association("Tags").Replace(tags)
}

func (d *DB) CountArtworks(ctx context.Context, que query.ArtworksDB) (int64, error) {
	var count int64
	err := d.buildArtworkQuery(ctx, que).Count(&count).Error
	if err != nil {
		return 0, err
	}
	return count, nil
}

func (d *DB) QuerySitemapArtworks(ctx context.Context, offset, limit int) ([]*entity.Artwork, error) {
	q := d.db.WithContext(ctx).Model(&entity.Artwork{}).
		Select("id", "title", "updated_at", "created_at").
		Where("r18 = ?", false).
		Where("EXISTS (SELECT 1 FROM pictures p WHERE p.artwork_id = artworks.id)").
		Preload("Pictures", func(db *gorm.DB) *gorm.DB {
			return db.Select("id", "artwork_id", "thumbnail", "storage_info", "order_index").
				Order("order_index ASC")
		}).
		Order("created_at DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if offset > 0 {
		q = q.Offset(offset)
	}
	var artworks []*entity.Artwork
	if err := q.Find(&artworks).Error; err != nil {
		return nil, err
	}
	return artworks, nil
}
