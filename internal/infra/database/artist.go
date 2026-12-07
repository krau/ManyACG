package database

import (
	"context"
	"database/sql/driver"
	"time"

	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/unvgo/ouid"
	"gorm.io/gorm"
)

func (d *DB) GetArtistByID(ctx context.Context, id ouid.OUID) (*entity.Artist, error) {
	artist, err := gorm.G[entity.Artist](d.db).Where("id = ?", id).First(ctx)
	if err != nil {
		return nil, err
	}
	return &artist, nil
}

func (d *DB) GetArtistByUID(ctx context.Context, uid string, source shared.SourceType) (*entity.Artist, error) {
	artist, err := gorm.G[entity.Artist](d.db).Where("uid = ? AND type = ?", uid, source).First(ctx)
	if err != nil {
		return nil, err
	}
	return &artist, nil
}

func (d *DB) UpdateArtist(ctx context.Context, patch *entity.Artist) error {
	_, err := gorm.G[entity.Artist](d.db).Where("id = ?", patch.ID).Updates(ctx, *patch)
	return err
}

func (d *DB) CreateArtist(ctx context.Context, artist *entity.Artist) (*ouid.OUID, error) {
	result := gorm.WithResult()
	err := gorm.G[entity.Artist](d.db, result).Create(ctx, artist)
	if err != nil {
		return nil, err
	}
	return &artist.ID, nil
}

type flexibleTime struct {
	time.Time
}

func (f *flexibleTime) Scan(val any) error {
	f.Time = parseDBTimestamp(val)
	return nil
}

func (f flexibleTime) Value() (driver.Value, error) {
	return f.Time, nil
}

type sitemapArtistRow struct {
	ID        ouid.OUID
	UpdatedAt flexibleTime
	Count     int64
}

func parseDBTimestamp(val any) time.Time {
	switch v := val.(type) {
	case time.Time:
		return v
	case []byte:
		return parseTimestampString(string(v))
	case string:
		return parseTimestampString(v)
	default:
		return time.Time{}
	}
}

func parseTimestampString(raw string) time.Time {
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999+00:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t
		}
	}
	return time.Time{}
}

func (d *DB) sitemapArtistsBase(ctx context.Context) *gorm.DB {
	return d.db.WithContext(ctx).
		Table("artists ar").
		Joins("JOIN artworks a ON a.artist_id = ar.id").
		Where("a.r18 = ?", false).
		Where("EXISTS (SELECT 1 FROM pictures p WHERE p.artwork_id = a.id)")
}

func (d *DB) QuerySitemapArtists(ctx context.Context, offset, limit int) ([]*dto.SitemapArtist, error) {
	q := d.sitemapArtistsBase(ctx).
		Select("ar.id AS id, MAX(a.updated_at) AS updated_at, COUNT(a.id) AS count").
		Group("ar.id").
		Order("count DESC, ar.id ASC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if offset > 0 {
		q = q.Offset(offset)
	}
	var rows []sitemapArtistRow
	if err := q.Scan(&rows).Error; err != nil {
		return nil, err
	}
	res := make([]*dto.SitemapArtist, 0, len(rows))
	for _, row := range rows {
		res = append(res, &dto.SitemapArtist{
			ID:        row.ID,
			UpdatedAt: row.UpdatedAt.Time,
			Count:     row.Count,
		})
	}
	return res, nil
}

func (d *DB) CountSitemapArtists(ctx context.Context) (int64, error) {
	sub := d.sitemapArtistsBase(ctx).
		Select("ar.id").
		Group("ar.id")
	var total int64
	if err := d.db.WithContext(ctx).Table("(?) AS sitemap_artists", sub).Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}
