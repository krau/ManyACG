package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDeleteImage(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)

	// Add 3 images
	for i := range 3 {
		tx, _ := d.Begin(ctx)
		id, _ := d.AddImage(ctx, tx, []byte{byte(i + 1), 0, 0, 0}, "/img", "", "", "")
		d.AddVector(ctx, tx, id, make([]byte, 32))
		d.AddVectorStats(ctx, tx, id, 1)
		tx.Commit()
	}

	// Delete image 2
	if _, err := d.DeleteImage(ctx, 2); err != nil {
		t.Fatalf("DeleteImage(2): %v", err)
	}

	// Image 2 should be gone
	var path string
	err := d.sql.QueryRowContext(ctx, "SELECT path FROM image WHERE id = 2").Scan(&path)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected ErrNoRows, got %v", err)
	}

	// Vector and stats for image 2 should be gone
	var count int
	d.sql.QueryRowContext(ctx, "SELECT COUNT(*) FROM vector WHERE id = 2").Scan(&count)
	if count != 0 {
		t.Fatalf("vector count for deleted image = %d want 0", count)
	}
	d.sql.QueryRowContext(ctx, "SELECT COUNT(*) FROM vector_stats WHERE id = 2").Scan(&count)
	if count != 0 {
		t.Fatalf("vector_stats count for deleted image = %d want 0", count)
	}

	// Images 1 and 3 should still exist
	imgCount, _, err := d.GetCount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if imgCount != 2 {
		t.Fatalf("image count after delete = %d want 2", imgCount)
	}

	// Delete non-existent image returns ErrNoRows
	_, err = d.DeleteImage(ctx, 999)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("DeleteImage(999): expected ErrNoRows, got %v", err)
	}

	// Orphan vector id that belonged to deleted image 2 must not remap to image 3
	_, err = d.GetImageIDByVectorID(ctx, 2)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("orphan vid 2: expected ErrNoRows, got id/err %v", err)
	}
	// Remaining images still map correctly
	imgID, err := d.GetImageIDByVectorID(ctx, 1)
	if err != nil || imgID != 1 {
		t.Fatalf("vid 1 -> %d err=%v want 1", imgID, err)
	}
	imgID, err = d.GetImageIDByVectorID(ctx, 3)
	if err != nil || imgID != 3 {
		t.Fatalf("vid 3 -> %d err=%v want 3", imgID, err)
	}
}

func TestGetImage(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)

	tx, _ := d.Begin(ctx)
	id, _ := d.AddImage(ctx, tx, []byte{0xAB, 0xCD}, "/test.jpg", "", "", "")
	d.AddVector(ctx, tx, id, make([]byte, 32))
	d.AddVectorStats(ctx, tx, id, 5)
	tx.Commit()

	img, err := d.GetImage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if img.ID != id {
		t.Errorf("ID = %d want %d", img.ID, id)
	}
	if img.Path != "/test.jpg" {
		t.Errorf("Path = %q want /test.jpg", img.Path)
	}

	_, err = d.GetImage(ctx, 999)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected ErrNoRows, got %v", err)
	}
}

func TestAddVectorStatsMonotonicAfterDeleteTail(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)

	add := func(b byte, n int64) int64 {
		tx, err := d.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		id, err := d.AddImage(ctx, tx, []byte{b, 1, 2, 3}, "/img", "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := d.AddVector(ctx, tx, id, make([]byte, n*32)); err != nil {
			t.Fatal(err)
		}
		if err := d.AddVectorStats(ctx, tx, id, n); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return id
	}

	id1 := add(1, 10)
	id2 := add(2, 10)
	rng2, err := d.GetVectorIDRange(ctx, id2)
	if err != nil {
		t.Fatal(err)
	}
	if rng2.Lo != 11 || rng2.Hi != 20 {
		t.Fatalf("id2 range = %+v want [11,20]", rng2)
	}

	// Delete the tail image (id2); next image must NOT reuse [11,20].
	if _, err := d.DeleteImage(ctx, id2); err != nil {
		t.Fatal(err)
	}
	id3 := add(3, 5)
	rng3, err := d.GetVectorIDRange(ctx, id3)
	if err != nil {
		t.Fatal(err)
	}
	if rng3.Lo <= rng2.Hi {
		t.Fatalf("vector id range regressed after tail delete: id3=%+v overlaps deleted id2=%+v", rng3, rng2)
	}
	if rng3.Lo != 21 || rng3.Hi != 25 {
		t.Fatalf("id3 range = %+v want [21,25]", rng3)
	}

	// Verify cursor pagination returns unindexed rows in ascending ID order.
	rows, err := d.GetVectorsUnindexedAfter(ctx, 0, 1)
	if err != nil || len(rows) != 1 || rows[0].ID != id1 {
		t.Fatalf("first page = %+v err=%v want id=%d", rows, err, id1)
	}
	rows, err = d.GetVectorsUnindexedAfter(ctx, rows[0].ID, 10)
	if err != nil || len(rows) != 1 || rows[0].ID != id3 {
		t.Fatalf("second page = %+v err=%v want id=%d", rows, err, id3)
	}
}
