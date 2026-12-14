package database

import (
	"context"
	"fmt"
	"time"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/unvgo/ouid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type visionSourceRow struct {
	ID       ouid.OUID
	Phash    string
	Original string
}

// GetVisionPictureSources returns up to limit pictures after cursor that either
// have no vision result or whose pipeline version or source fingerprint changed.
// Filtering happens in SQL via LEFT JOIN so up-to-date tables complete in one query.
func (d *DB) GetVisionPictureSources(ctx context.Context, pipelineVersion string,
	after ouid.OUID, limit int,
) ([]repo.VisionPictureSource, ouid.OUID, error) {
	if pipelineVersion == "" {
		return nil, ouid.OUID{}, fmt.Errorf("vision pipeline version is empty")
	}
	if limit <= 0 {
		limit = 100
	}
	zeroID := ouid.OUID{}
	query := d.db.WithContext(ctx).
		Table("pictures AS p").
		Select("p.id, p.phash, p.original").
		Joins("LEFT JOIN picture_vision_results AS r ON r.picture_id = p.id").
		Where("p.artwork_id IS NOT NULL AND p.artwork_id <> ?", zeroID).
		Where("(r.picture_id IS NULL OR r.pipeline_version <> ? OR r.source_fingerprint <> COALESCE(NULLIF(p.phash, ''), p.original))", pipelineVersion)
	if !after.IsZero() {
		query = query.Where("p.id > ?", after)
	}
	var rows []visionSourceRow
	if err := query.Order("p.id ASC").Limit(limit).Scan(&rows).Error; err != nil {
		return nil, ouid.OUID{}, err
	}
	if len(rows) == 0 {
		return nil, ouid.OUID{}, nil
	}
	sources := make([]repo.VisionPictureSource, len(rows))
	for i, row := range rows {
		sources[i] = repo.VisionPictureSource{
			PictureID:         row.ID,
			SourceFingerprint: repo.VisionSourceFingerprint(row.Phash, row.Original),
		}
	}
	return sources, rows[len(rows)-1].ID, nil
}

func (d *DB) CompletePictureAnalysis(ctx context.Context, pictureID ouid.OUID,
	pipelineVersion, sourceFingerprint string,
	result *entity.PictureVisionResult, objects []entity.CompactVisionObject,
) error {
	if result == nil {
		return gorm.ErrInvalidData
	}
	now := time.Now()
	packed := entity.EncodeCompactObjects(objects)
	subjects := make(map[int16]struct{}, 4)
	var unassigned uint16
	for _, object := range objects {
		if object.SubjectIndex >= 0 {
			subjects[object.SubjectIndex] = struct{}{}
		} else {
			unassigned++
		}
	}

	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var picture entity.Picture
		if err := tx.Select("id", "phash", "original").
			Where("id = ?", pictureID).
			First(&picture).Error; err != nil {
			return err
		}
		if current := repo.VisionSourceFingerprint(picture.Phash, picture.Original); current != sourceFingerprint {
			return repo.ErrVisionResultStale
		}

		result.PictureID = pictureID
		result.PipelineVersion = pipelineVersion
		result.SourceFingerprint = sourceFingerprint
		result.ObjectCount = uint16(len(objects))
		result.SubjectCount = uint16(len(subjects))
		result.UnassignedCount = unassigned
		result.ClassMask = entity.ComputeClassMask(objects)
		result.AnalyzedAt = now
		result.Objects = packed

		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "picture_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"pipeline_version",
				"model",
				"source_fingerprint",
				"image_width",
				"image_height",
				"object_count",
				"subject_count",
				"unassigned_count",
				"class_mask",
				"analyzed_at",
				"objects",
			}),
		}).Create(result).Error
	})
}

func (d *DB) GetPictureVisionResultsByPictureIDs(ctx context.Context, pictureIDs []ouid.OUID, includeObjects bool) ([]*entity.PictureVisionResult, error) {
	if len(pictureIDs) == 0 {
		return []*entity.PictureVisionResult{}, nil
	}
	query := d.db.WithContext(ctx).Where("picture_id IN ?", pictureIDs)
	if !includeObjects {
		query = query.Select(
			"picture_id",
			"pipeline_version",
			"model",
			"image_width",
			"image_height",
			"object_count",
			"subject_count",
			"unassigned_count",
			"class_mask",
			"analyzed_at",
		)
	}
	var results []*entity.PictureVisionResult
	if err := query.Find(&results).Error; err != nil {
		return nil, err
	}
	return results, nil
}

func deleteVisionRowsForPictures(tx *gorm.DB, pictureIDs []ouid.OUID) error {
	if len(pictureIDs) == 0 {
		return nil
	}
	return tx.Where("picture_id IN ?", pictureIDs).Delete(&entity.PictureVisionResult{}).Error
}
