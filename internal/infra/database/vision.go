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

func (d *DB) GetVisionPictureSources(ctx context.Context, pipelineVersion string,
	after ouid.OUID, limit int,
) ([]repo.VisionPictureSource, ouid.OUID, error) {
	if pipelineVersion == "" {
		return nil, ouid.OUID{}, fmt.Errorf("vision pipeline version is empty")
	}
	if limit <= 0 {
		limit = 100
	}
	var pictures []*entity.Picture
	query := d.db.WithContext(ctx).
		Model(&entity.Picture{}).
		Select("id", "artwork_id", "phash", "original")
	if !after.IsZero() {
		query = query.Where("id > ?", after)
	}
	if err := query.Order("id ASC").Limit(limit).Find(&pictures).Error; err != nil {
		return nil, ouid.OUID{}, err
	}
	if len(pictures) == 0 {
		return nil, ouid.OUID{}, nil
	}
	pictureIDs := make([]ouid.OUID, 0, len(pictures))
	for _, picture := range pictures {
		pictureIDs = append(pictureIDs, picture.ID)
	}
	var results []*entity.PictureVisionResult
	if err := d.db.WithContext(ctx).
		Select("picture_id", "pipeline_version", "source_fingerprint").
		Where("picture_id IN ?", pictureIDs).
		Find(&results).Error; err != nil {
		return nil, ouid.OUID{}, err
	}
	resultByPicture := make(map[ouid.OUID]*entity.PictureVisionResult, len(results))
	for _, result := range results {
		resultByPicture[result.PictureID] = result
	}
	sources := make([]repo.VisionPictureSource, 0)
	for _, picture := range pictures {
		if picture.ArtworkID.IsZero() {
			continue
		}
		fingerprint := repo.VisionSourceFingerprint(picture.Phash, picture.Original)
		result := resultByPicture[picture.ID]
		if result != nil &&
			result.PipelineVersion == pipelineVersion &&
			result.SourceFingerprint == fingerprint {
			continue
		}
		sources = append(sources, repo.VisionPictureSource{
			PictureID:         picture.ID,
			SourceFingerprint: fingerprint,
		})
	}
	return sources, pictures[len(pictures)-1].ID, nil
}

func (d *DB) CompletePictureAnalysis(ctx context.Context, pictureID ouid.OUID,
	pipelineVersion, sourceFingerprint string,
	result *entity.PictureVisionResult, objects []*entity.PictureObject,
) error {
	if result == nil {
		return gorm.ErrInvalidData
	}
	now := time.Now()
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

		if err := tx.Where("picture_id = ?", pictureID).Delete(&entity.PictureObject{}).Error; err != nil {
			return err
		}
		result.PictureID = pictureID
		result.PipelineVersion = pipelineVersion
		result.SourceFingerprint = sourceFingerprint
		result.ObjectCount = uint(len(objects))
		subjects := make(map[int]struct{})
		result.UnassignedCount = 0
		for _, object := range objects {
			if object.SubjectIndex >= 0 {
				subjects[object.SubjectIndex] = struct{}{}
			} else {
				result.UnassignedCount++
			}
		}
		result.SubjectCount = uint(len(subjects))
		result.AnalyzedAt = now
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "picture_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"pipeline_version",
				"source_fingerprint",
				"image_width",
				"image_height",
				"object_count",
				"subject_count",
				"unassigned_count",
				"analyzed_at",
			}),
		}).Create(result).Error; err != nil {
			return err
		}
		for _, object := range objects {
			object.PictureID = pictureID
		}
		if len(objects) > 0 {
			if err := tx.CreateInBatches(objects, 200).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (d *DB) GetPictureVisionResultsByPictureIDs(ctx context.Context, pictureIDs []ouid.OUID) ([]*entity.PictureVisionResult, error) {
	if len(pictureIDs) == 0 {
		return []*entity.PictureVisionResult{}, nil
	}
	var results []*entity.PictureVisionResult
	if err := d.db.WithContext(ctx).
		Where("picture_id IN ?", pictureIDs).
		Find(&results).Error; err != nil {
		return nil, err
	}
	return results, nil
}

func (d *DB) GetPictureObjectsByPictureIDs(ctx context.Context, pictureIDs []ouid.OUID) ([]*entity.PictureObject, error) {
	if len(pictureIDs) == 0 {
		return []*entity.PictureObject{}, nil
	}
	var objects []*entity.PictureObject
	if err := d.db.WithContext(ctx).
		Where("picture_id IN ?", pictureIDs).
		Order("picture_id ASC, subject_index ASC, kind ASC, confidence DESC, x1 ASC, y1 ASC").
		Find(&objects).Error; err != nil {
		return nil, err
	}
	return objects, nil
}

func deleteVisionRowsForPictures(tx *gorm.DB, pictureIDs []ouid.OUID) error {
	if len(pictureIDs) == 0 {
		return nil
	}
	if err := tx.Where("picture_id IN ?", pictureIDs).Delete(&entity.PictureObject{}).Error; err != nil {
		return err
	}
	return tx.Where("picture_id IN ?", pictureIDs).Delete(&entity.PictureVisionResult{}).Error
}
