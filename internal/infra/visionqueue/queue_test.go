package visionqueue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/unvgo/ouid"
)

func TestQueueDeduplicatesAndRunsJob(t *testing.T) {
	queue := New()
	pictureID := ouid.New()
	source := Source{
		PictureID:         pictureID,
		PipelineVersion:   "v1",
		SourceFingerprint: "source-1",
	}
	queue.Enqueue(source)
	queue.Enqueue(source)
	if queue.Len() != 1 {
		t.Fatalf("queue length = %d, want 1", queue.Len())
	}
	attempt, err := queue.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if attempt.PictureID != pictureID || attempt.Attempts != 1 {
		t.Fatalf("unexpected attempt: %+v", attempt)
	}
	snapshot := queue.Snapshots([]ouid.OUID{pictureID})[pictureID]
	if snapshot.Status != StatusRunning || snapshot.Attempts != 1 {
		t.Fatalf("unexpected running snapshot: %+v", snapshot)
	}
	if !queue.Complete(attempt) {
		t.Fatal("complete rejected")
	}
	if queue.Len() != 0 {
		t.Fatalf("queue length after complete = %d", queue.Len())
	}
}

func TestQueueRetriesThenFails(t *testing.T) {
	queue := New()
	pictureID := ouid.New()
	queue.Enqueue(Source{PictureID: pictureID, PipelineVersion: "v1", SourceFingerprint: "source-1"})

	first, err := queue.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !queue.Fail(first, errors.New("temporary"), 2, 0) {
		t.Fatal("first fail rejected")
	}
	second, err := queue.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.Attempts != 2 {
		t.Fatalf("second attempts = %d, want 2", second.Attempts)
	}
	if !queue.Fail(second, errors.New("final"), 2, 0) {
		t.Fatal("second fail rejected")
	}
	snapshot := queue.Snapshots([]ouid.OUID{pictureID})[pictureID]
	if snapshot.Status != StatusFailed || snapshot.Attempts != 2 {
		t.Fatalf("unexpected failed snapshot: %+v", snapshot)
	}
}

func TestQueueSourceChangeInvalidatesOldAttempt(t *testing.T) {
	queue := New()
	pictureID := ouid.New()
	queue.Enqueue(Source{PictureID: pictureID, PipelineVersion: "v1", SourceFingerprint: "old"})
	oldAttempt, err := queue.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	queue.Enqueue(Source{PictureID: pictureID, PipelineVersion: "v1", SourceFingerprint: "new"})
	if queue.Complete(oldAttempt) {
		t.Fatal("old attempt completed after source change")
	}
	newAttempt, err := queue.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if newAttempt.SourceFingerprint != "new" || newAttempt.Attempts != 1 {
		t.Fatalf("unexpected new attempt: %+v", newAttempt)
	}
	if !queue.Complete(newAttempt) {
		t.Fatal("new attempt was rejected")
	}
}

func TestQueueCancelAndClose(t *testing.T) {
	queue := New()
	pictureID := ouid.New()
	queue.Enqueue(Source{PictureID: pictureID, PipelineVersion: "v1", SourceFingerprint: "source"})
	if !queue.Cancel(pictureID) {
		t.Fatal("cancel rejected")
	}
	if queue.Len() != 0 {
		t.Fatalf("queue length after cancel = %d", queue.Len())
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	queue.Close()
	if _, err := queue.Next(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Next error = %v, want closed", err)
	}
}

func TestQueueDoesNotReuseGenerationAfterCancel(t *testing.T) {
	queue := New()
	pictureID := ouid.New()
	source := Source{PictureID: pictureID, PipelineVersion: "v1", SourceFingerprint: "source"}
	queue.Enqueue(source)
	oldAttempt, err := queue.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	queue.Cancel(pictureID)
	queue.Enqueue(source)
	newAttempt, err := queue.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if oldAttempt.Attempts != newAttempt.Attempts {
		t.Fatalf("test precondition failed: attempts differ: old=%d new=%d",
			oldAttempt.Attempts, newAttempt.Attempts)
	}
	if queue.Complete(oldAttempt) {
		t.Fatal("old attempt completed a newly created job")
	}
	if !queue.Complete(newAttempt) {
		t.Fatal("new attempt was rejected")
	}
}

func TestQueueActiveLenAndWaitForCapacity(t *testing.T) {
	queue := New()
	pic1, pic2 := ouid.New(), ouid.New()
	queue.Enqueue(Source{PictureID: pic1, PipelineVersion: "v1", SourceFingerprint: "s1"})
	queue.Enqueue(Source{PictureID: pic2, PipelineVersion: "v1", SourceFingerprint: "s2"})
	if queue.ActiveLen() != 2 {
		t.Fatalf("ActiveLen = %d, want 2", queue.ActiveLen())
	}

	// Capacity is full (active=2 >= maxActive=2): WaitForCapacity should block until a job finishes or fails permanently.
	done := make(chan error, 1)
	go func() {
		done <- queue.WaitForCapacity(context.Background(), 2)
	}()
	select {
	case err := <-done:
		t.Fatalf("WaitForCapacity returned early: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	attempt, err := queue.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !queue.Fail(attempt, errors.New("permanent"), 1, 0) {
		t.Fatal("permanent fail rejected")
	}
	if queue.ActiveLen() != 1 {
		t.Fatalf("ActiveLen after permanent fail = %d, want 1", queue.ActiveLen())
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("WaitForCapacity returned error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitForCapacity did not unblock after active count dropped")
	}
}
