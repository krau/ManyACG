package database

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/ncruces/go-sqlite3/gormlite"
	"github.com/unvgo/ouid"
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
	if !gdb.Migrator().HasTable(&entity.PictureVisionResult{}) {
		t.Fatalf("missing table for PictureVisionResult")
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
	pipelineVersion, sourceFingerprint string, objects []entity.CompactVisionObject,
) {
	t.Helper()
	result := &entity.PictureVisionResult{
		Model:       "yolo26m-class16@test",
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
	object := entity.CompactVisionObject{
		ClassID:      2, // head
		SubjectIndex: 0,
		Confidence:   0.9,
		X1:           0.1,
		Y1:           0.2,
		X2:           0.3,
		Y2:           0.4,
	}
	completeVisionResult(t, repository, pictureID, version, "phash-vision",
		[]entity.CompactVisionObject{object})

	// Summary-only read omits binary objects blob.
	summaries, err := repository.GetPictureVisionResultsByPictureIDs(ctx, []ouid.OUID{pictureID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].PipelineVersion != version ||
		summaries[0].ObjectCount != 1 || summaries[0].SubjectCount != 1 ||
		summaries[0].UnassignedCount != 0 || summaries[0].ImageWidth != 1000 ||
		len(summaries[0].Objects) != 0 {
		t.Fatalf("unexpected summary result: %+v", summaries)
	}

	// Full read decodes packed objects accurately.
	results, err := repository.GetPictureVisionResultsByPictureIDs(ctx, []ouid.OUID{pictureID}, true)
	if err != nil {
		t.Fatal(err)
	}
	objects, err := entity.DecodeCompactObjects(results[0].Objects)
	if err != nil {
		t.Fatal(err)
	}
	if len(objects) != 1 || objects[0].ClassID != 2 || objects[0].SubjectIndex != 0 ||
		math.Abs(float64(objects[0].Confidence-0.9)) > 1e-4 ||
		math.Abs(float64(objects[0].X1-0.1)) > 1e-4 ||
		math.Abs(float64(objects[0].Y2-0.4)) > 1e-4 {
		t.Fatalf("unexpected decoded objects: %+v", objects)
	}

	completeVisionResult(t, repository, pictureID, "objects-test-v2", "phash-vision", nil)
	results, err = repository.GetPictureVisionResultsByPictureIDs(ctx, []ouid.OUID{pictureID}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].PipelineVersion != "objects-test-v2" ||
		results[0].ObjectCount != 0 || len(results[0].Objects) != 0 {
		t.Fatalf("result was not replaced: %+v", results)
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
	results, err := repository.GetPictureVisionResultsByPictureIDs(ctx, []ouid.OUID{pictureID}, false)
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

	// When all pictures are up-to-date, SQL LEFT JOIN returns 0 rows immediately.
	sources, next, err = repository.GetVisionPictureSources(ctx, version, ouid.OUID{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 0 || !next.IsZero() {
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
		[]entity.CompactVisionObject{{
			ClassID: 0, SubjectIndex: 0, Confidence: 0.9, X1: 0.1, Y1: 0.1, X2: 0.9, Y2: 0.9,
		}})
	if err := repository.DeletePictureByID(ctx, pictureID); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := repository.db.Model(&entity.PictureVisionResult{}).Where("picture_id = ?", pictureID).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("vision rows remained after picture deletion: %d", n)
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
		[]entity.CompactVisionObject{{
			ClassID: 0, SubjectIndex: 0, Confidence: 0.9, X1: 0.1, Y1: 0.1, X2: 0.9, Y2: 0.9,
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
		[]entity.CompactVisionObject{{
			ClassID: 0, SubjectIndex: 0, Confidence: 0.9, X1: 0.1, Y1: 0.1, X2: 0.9, Y2: 0.9,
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
}

func TestVisionClassMaskBitwiseFiltering(t *testing.T) {
	ctx := context.Background()
	repository := newVisionTestDB(t)
	pic1 := seedVisionPicture(t, repository)
	pic2 := seedVisionPicture(t, repository)
	pic3 := seedVisionPicture(t, repository)

	// pic1: person(0) + face(3) + foot(15)
	completeVisionResult(t, repository, pic1, "v1", "phash-vision", []entity.CompactVisionObject{
		{ClassID: 0, SubjectIndex: 0, Confidence: 0.9, X1: 0.1, Y1: 0.1, X2: 0.9, Y2: 0.9},
		{ClassID: 3, SubjectIndex: 0, Confidence: 0.8, X1: 0.3, Y1: 0.2, X2: 0.5, Y2: 0.4},
		{ClassID: 15, SubjectIndex: 0, Confidence: 0.7, X1: 0.4, Y1: 0.8, X2: 0.6, Y2: 0.95},
	})
	// pic2: person(0) + armpit(6) + genitalia(13)
	completeVisionResult(t, repository, pic2, "v1", "phash-vision", []entity.CompactVisionObject{
		{ClassID: 0, SubjectIndex: 0, Confidence: 0.9, X1: 0.1, Y1: 0.1, X2: 0.9, Y2: 0.9},
		{ClassID: 6, SubjectIndex: 0, Confidence: 0.8, X1: 0.3, Y1: 0.3, X2: 0.4, Y2: 0.4},
		{ClassID: 13, SubjectIndex: 0, Confidence: 0.85, X1: 0.4, Y1: 0.6, X2: 0.5, Y2: 0.7},
	})
	// pic3: empty
	completeVisionResult(t, repository, pic3, "v1", "phash-vision", nil)

	// Verify stored ClassMask in summary read.
	summaries, err := repository.GetPictureVisionResultsByPictureIDs(ctx, []ouid.OUID{pic1, pic2, pic3}, false)
	if err != nil {
		t.Fatal(err)
	}
	masks := map[ouid.OUID]uint32{}
	for _, s := range summaries {
		masks[s.PictureID] = s.ClassMask
	}
	if masks[pic1] != entity.ClassMaskForIDs(0, 3, 15) {
		t.Fatalf("pic1 class_mask = %b, want %b", masks[pic1], entity.ClassMaskForIDs(0, 3, 15))
	}
	if masks[pic3] != 0 {
		t.Fatalf("pic3 class_mask = %b, want 0", masks[pic3])
	}

	// Reverse-lookup artworks having person(0) AND foot(15), excluding genitalia(13).
	requireMask := entity.ClassMaskForIDs(0, 15)
	excludeMask := entity.ClassMaskForIDs(13)
	var matchedPicIDs []ouid.OUID
	if err := repository.db.WithContext(ctx).
		Table("picture_vision_results").
		Where("(class_mask & ?) = ? AND (class_mask & ?) = 0", requireMask, requireMask, excludeMask).
		Pluck("picture_id", &matchedPicIDs).Error; err != nil {
		t.Fatal(err)
	}
	if len(matchedPicIDs) != 1 || matchedPicIDs[0] != pic1 {
		t.Fatalf("bitwise filter matched %v, want [%s]", matchedPicIDs, pic1.Hex())
	}
}
