package database

import (
	"context"
	"errors"
	"testing"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/ncruces/go-sqlite3/gormlite"
	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newVisionTestDB(t *testing.T) *DB {
	t.Helper()
	gdb, err := gorm.Open(gormlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := gdb.AutoMigrate(
		&entity.Artist{},
		&entity.Artwork{},
		&entity.Picture{},
		&entity.PictureVisionResult{},
		&entity.PictureObject{},
	); err != nil {
		t.Fatal(err)
	}
	return &DB{db: gdb}
}

func TestVisionSchemaMigratesWithApplicationModels(t *testing.T) {
	gdb, err := gorm.Open(gormlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := gdb.AutoMigrate(schemaModels...); err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{
		&entity.PictureVisionResult{},
		&entity.PictureObject{},
	} {
		if !gdb.Migrator().HasTable(model) {
			t.Fatalf("missing table for %T", model)
		}
	}
}

func seedVisionPicture(t *testing.T, repository *DB) ouid.OUID {
	t.Helper()
	artist := &entity.Artist{
		Name:     "vision artist",
		Type:     "pixiv",
		UID:      "vision-artist",
		Username: "vision-artist",
	}
	if err := repository.db.Create(artist).Error; err != nil {
		t.Fatal(err)
	}
	artwork := &entity.Artwork{
		Title:      "vision",
		SourceType: "pixiv",
		SourceURL:  "https://example.test/vision/" + ouid.New().Hex(),
		ArtistID:   artist.ID,
	}
	if err := repository.db.Create(artwork).Error; err != nil {
		t.Fatal(err)
	}
	picture := &entity.Picture{
		ArtworkID: artwork.ID,
		Original:  "https://example.test/vision.jpg",
		Phash:     "phash-vision",
		Width:     1000,
		Height:    1500,
	}
	if err := repository.db.Create(picture).Error; err != nil {
		t.Fatal(err)
	}
	return picture.ID
}

func completeVisionResult(t *testing.T, repository *DB, pictureID ouid.OUID,
	pipelineVersion, sourceFingerprint string, objects []*entity.PictureObject,
) {
	t.Helper()
	result := &entity.PictureVisionResult{
		ImageWidth:  1000,
		ImageHeight: 1500,
	}
	if err := repository.CompletePictureAnalysis(
		context.Background(), pictureID, pipelineVersion, sourceFingerprint, result, objects,
	); err != nil {
		t.Fatal(err)
	}
}

func TestVisionResultLifecycle(t *testing.T) {
	ctx := context.Background()
	repository := newVisionTestDB(t)
	pictureID := seedVisionPicture(t, repository)
	version := "objects-test-v1"
	object := &entity.PictureObject{
		Detector:     "head",
		Model:        "head_detect_v2.0_n@test",
		Label:        "head",
		Kind:         "head",
		DisplayName:  "Head",
		SubjectIndex: 0,
		Confidence:   0.9,
		X1:           0.1,
		Y1:           0.2,
		X2:           0.3,
		Y2:           0.4,
		Attributes:   datatypes.NewJSONType(map[string]any{"source": "test"}),
	}
	completeVisionResult(t, repository, pictureID, version, "phash-vision",
		[]*entity.PictureObject{object})

	results, err := repository.GetPictureVisionResultsByPictureIDs(ctx, []ouid.OUID{pictureID})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].PipelineVersion != version ||
		results[0].ObjectCount != 1 || results[0].SubjectCount != 1 ||
		results[0].UnassignedCount != 0 || results[0].ImageWidth != 1000 {
		t.Fatalf("unexpected result: %+v", results)
	}
	objects, err := repository.GetPictureObjectsByPictureIDs(ctx, []ouid.OUID{pictureID})
	if err != nil {
		t.Fatal(err)
	}
	if len(objects) != 1 || objects[0].Kind != "head" ||
		objects[0].Attributes.Data()["source"] != "test" {
		t.Fatalf("unexpected objects: %+v", objects)
	}

	completeVisionResult(t, repository, pictureID, "objects-test-v2", "phash-vision", nil)
	results, err = repository.GetPictureVisionResultsByPictureIDs(ctx, []ouid.OUID{pictureID})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].PipelineVersion != "objects-test-v2" ||
		results[0].ObjectCount != 0 {
		t.Fatalf("result was not replaced: %+v", results)
	}
	objects, err = repository.GetPictureObjectsByPictureIDs(ctx, []ouid.OUID{pictureID})
	if err != nil {
		t.Fatal(err)
	}
	if len(objects) != 0 {
		t.Fatalf("objects were not replaced: %+v", objects)
	}
}

func TestVisionCompleteRejectsStaleSource(t *testing.T) {
	ctx := context.Background()
	repository := newVisionTestDB(t)
	pictureID := seedVisionPicture(t, repository)
	if err := repository.db.Model(&entity.Picture{}).
		Where("id = ?", pictureID).
		Update("phash", "phash-changed").Error; err != nil {
		t.Fatal(err)
	}
	result := &entity.PictureVisionResult{ImageWidth: 1000, ImageHeight: 1500}
	err := repository.CompletePictureAnalysis(
		ctx, pictureID, "objects-stale", "phash-vision", result, nil,
	)
	if !errors.Is(err, repo.ErrVisionResultStale) {
		t.Fatalf("Complete error = %v, want stale", err)
	}
	results, err := repository.GetPictureVisionResultsByPictureIDs(ctx, []ouid.OUID{pictureID})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Fatalf("stale result was written: %+v", results)
	}
}

func TestVisionBackfillSourcesUseCursorAndFingerprint(t *testing.T) {
	ctx := context.Background()
	repository := newVisionTestDB(t)
	seedVisionPicture(t, repository)
	seedVisionPicture(t, repository)
	seedVisionPicture(t, repository)
	version := "objects-cursor"

	var expected []ouid.OUID
	if err := repository.db.Model(&entity.Picture{}).
		Order("id ASC").
		Pluck("id", &expected).Error; err != nil {
		t.Fatal(err)
	}
	sources, next, err := repository.GetVisionPictureSources(ctx, version, ouid.OUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || next != expected[0] {
		t.Fatalf("first page: sources=%d next=%s", len(sources), next.Hex())
	}
	completeVisionResult(t, repository, expected[0], version, "phash-vision", nil)

	sources, next, err = repository.GetVisionPictureSources(ctx, version, next, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || next != expected[1] {
		t.Fatalf("second page: sources=%d next=%s", len(sources), next.Hex())
	}
	completeVisionResult(t, repository, expected[1], version, "phash-vision", nil)
	completeVisionResult(t, repository, expected[2], version, "phash-vision", nil)

	sources, next, err = repository.GetVisionPictureSources(ctx, version, ouid.OUID{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 0 || next != expected[2] {
		t.Fatalf("up-to-date scan: sources=%d next=%s", len(sources), next.Hex())
	}
	if err := repository.db.Model(&entity.Picture{}).
		Where("id = ?", expected[1]).
		Update("phash", "phash-changed").Error; err != nil {
		t.Fatal(err)
	}
	sources, _, err = repository.GetVisionPictureSources(ctx, version, ouid.OUID{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || sources[0].PictureID != expected[1] ||
		sources[0].SourceFingerprint != "phash-changed" {
		t.Fatalf("changed source was not selected: %+v", sources)
	}
}

func TestDeletePictureRemovesVisionRows(t *testing.T) {
	ctx := context.Background()
	repository := newVisionTestDB(t)
	pictureID := seedVisionPicture(t, repository)
	completeVisionResult(t, repository, pictureID, "objects-delete", "phash-vision",
		[]*entity.PictureObject{{
			Detector: "person", Model: "person@test", Label: "person", Kind: "person",
			SubjectIndex: 0, Confidence: 0.9, X1: 0.1, Y1: 0.1, X2: 0.9, Y2: 0.9,
			Attributes: datatypes.NewJSONType(map[string]any{}),
		}})
	if err := repository.DeletePictureByID(ctx, pictureID); err != nil {
		t.Fatal(err)
	}
	for _, countRow := range []func() (int64, error){
		func() (int64, error) {
			var n int64
			err := repository.db.Model(&entity.PictureVisionResult{}).Where("picture_id = ?", pictureID).Count(&n).Error
			return n, err
		},
		func() (int64, error) {
			var n int64
			err := repository.db.Model(&entity.PictureObject{}).Where("picture_id = ?", pictureID).Count(&n).Error
			return n, err
		},
	} {
		n, err := countRow()
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("vision rows remained after picture deletion: %d", n)
		}
	}
}

func TestDeleteArtworkRemovesVisionRows(t *testing.T) {
	ctx := context.Background()
	repository := newVisionTestDB(t)
	pictureID := seedVisionPicture(t, repository)
	picture, err := repository.GetPictureByID(ctx, pictureID)
	if err != nil {
		t.Fatal(err)
	}
	completeVisionResult(t, repository, pictureID, "objects-delete-artwork", "phash-vision",
		[]*entity.PictureObject{{
			Detector: "person", Model: "person@test", Label: "person", Kind: "person",
			SubjectIndex: 0, Confidence: 0.9, X1: 0.1, Y1: 0.1, X2: 0.9, Y2: 0.9,
			Attributes: datatypes.NewJSONType(map[string]any{}),
		}})
	if err := repository.DeleteArtworkByID(ctx, picture.ArtworkID); err != nil {
		t.Fatal(err)
	}
	for _, countRow := range []func() (int64, error){
		func() (int64, error) {
			var count int64
			err := repository.db.Model(&entity.Picture{}).Where("id = ?", pictureID).Count(&count).Error
			return count, err
		},
		func() (int64, error) {
			var count int64
			err := repository.db.Model(&entity.PictureVisionResult{}).Where("picture_id = ?", pictureID).Count(&count).Error
			return count, err
		},
		func() (int64, error) {
			var count int64
			err := repository.db.Model(&entity.PictureObject{}).Where("picture_id = ?", pictureID).Count(&count).Error
			return count, err
		},
	} {
		count, err := countRow()
		if err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("rows remained after artwork deletion: %d", count)
		}
	}
}

func TestUpdateArtworkPicturesPreservesDroppedPictureData(t *testing.T) {
	ctx := context.Background()
	repository := newVisionTestDB(t)
	oldPictureID := seedVisionPicture(t, repository)
	oldPicture, err := repository.GetPictureByID(ctx, oldPictureID)
	if err != nil {
		t.Fatal(err)
	}
	completeVisionResult(t, repository, oldPictureID, "objects-replace-pictures", "phash-vision",
		[]*entity.PictureObject{{
			Detector: "person", Model: "person@test", Label: "person", Kind: "person",
			SubjectIndex: 0, Confidence: 0.9, X1: 0.1, Y1: 0.1, X2: 0.9, Y2: 0.9,
			Attributes: datatypes.NewJSONType(map[string]any{}),
		}})

	newPicture := &entity.Picture{
		ArtworkID: oldPicture.ArtworkID,
		Original:  "https://example.test/replacement.jpg",
		Phash:     "phash-replacement",
		Width:     800,
		Height:    1200,
	}
	if err := repository.db.Create(newPicture).Error; err != nil {
		t.Fatal(err)
	}
	if err := repository.UpdateArtworkPictures(ctx, oldPicture.ArtworkID, []*entity.Picture{newPicture}); err != nil {
		t.Fatal(err)
	}
	dropped, err := repository.GetPictureByID(ctx, oldPictureID)
	if err != nil {
		t.Fatalf("dropped picture was deleted: %v", err)
	}
	if !dropped.ArtworkID.IsZero() {
		t.Fatalf("dropped picture still belongs to artwork: %s", dropped.ArtworkID.Hex())
	}
	var resultCount int64
	if err := repository.db.Model(&entity.PictureVisionResult{}).
		Where("picture_id = ?", oldPictureID).
		Count(&resultCount).Error; err != nil {
		t.Fatal(err)
	}
	if resultCount != 1 {
		t.Fatalf("dropped picture vision result was deleted: %d", resultCount)
	}
	var objectCount int64
	if err := repository.db.Model(&entity.PictureObject{}).
		Where("picture_id = ?", oldPictureID).
		Count(&objectCount).Error; err != nil {
		t.Fatal(err)
	}
	if objectCount != 1 {
		t.Fatalf("dropped picture objects were deleted: %d", objectCount)
	}
}
