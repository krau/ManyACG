package visionqueue

import (
	"container/heap"
	"context"
	"errors"
	"sync"
	"time"

	"github.com/unvgo/ouid"
)

var ErrClosed = errors.New("vision queue is closed")

type Status string

const (
	StatusPending Status = "pending"
	StatusRunning Status = "running"
	StatusFailed  Status = "failed"
)

type Source struct {
	PictureID         ouid.OUID
	PipelineVersion   string
	SourceFingerprint string
}

type Attempt struct {
	PictureID         ouid.OUID
	PipelineVersion   string
	SourceFingerprint string
	Attempts          uint

	generation uint64
}

type Snapshot struct {
	Status    Status
	Attempts  uint
	LastError string
}

type job struct {
	Source

	status      Status
	attempts    uint
	lastError   string
	availableAt time.Time
	generation  uint64
	heapIndex   int
}

type jobHeap []*job

func (h jobHeap) Len() int { return len(h) }

func (h jobHeap) Less(i, j int) bool {
	if h[i].availableAt.Equal(h[j].availableAt) {
		return h[i].PictureID.Hex() < h[j].PictureID.Hex()
	}
	return h[i].availableAt.Before(h[j].availableAt)
}

func (h jobHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIndex = i
	h[j].heapIndex = j
}

func (h *jobHeap) Push(value any) {
	item := value.(*job)
	item.heapIndex = len(*h)
	*h = append(*h, item)
}

func (h *jobHeap) Pop() any {
	old := *h
	last := len(old) - 1
	item := old[last]
	old[last] = nil
	item.heapIndex = -1
	*h = old[:last]
	return item
}

type Queue struct {
	mu     sync.Mutex
	jobs   map[ouid.OUID]*job
	ready  jobHeap
	notify chan struct{}
	closed bool
	now    func() time.Time
	nextID uint64
}

func New() *Queue {
	return &Queue{
		jobs:   make(map[ouid.OUID]*job),
		notify: make(chan struct{}),
		now:    time.Now,
	}
}

func (q *Queue) Enqueue(source Source) {
	q.EnqueueMany([]Source{source})
}

func (q *Queue) EnqueueMany(sources []Source) {
	if len(sources) == 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	now := q.now()
	changed := false
	for _, source := range sources {
		if source.PictureID.IsZero() {
			continue
		}
		existing := q.jobs[source.PictureID]
		if existing == nil {
			item := &job{
				Source:      source,
				status:      StatusPending,
				availableAt: now,
				generation:  q.nextGenerationLocked(),
				heapIndex:   -1,
			}
			q.jobs[source.PictureID] = item
			heap.Push(&q.ready, item)
			changed = true
			continue
		}
		if existing.PipelineVersion == source.PipelineVersion &&
			existing.SourceFingerprint == source.SourceFingerprint {
			continue
		}
		existing.PipelineVersion = source.PipelineVersion
		existing.SourceFingerprint = source.SourceFingerprint
		existing.status = StatusPending
		existing.attempts = 0
		existing.lastError = ""
		existing.availableAt = now
		existing.generation = q.nextGenerationLocked()
		if existing.heapIndex >= 0 {
			heap.Fix(&q.ready, existing.heapIndex)
		} else {
			heap.Push(&q.ready, existing)
		}
		changed = true
	}
	if changed {
		q.signalLocked()
	}
}

func (q *Queue) Next(ctx context.Context) (Attempt, error) {
	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return Attempt{}, ErrClosed
		}
		now := q.now()
		if q.ready.Len() > 0 && !q.ready[0].availableAt.After(now) {
			item := heap.Pop(&q.ready).(*job)
			item.status = StatusRunning
			item.attempts++
			attempt := Attempt{
				PictureID:         item.PictureID,
				PipelineVersion:   item.PipelineVersion,
				SourceFingerprint: item.SourceFingerprint,
				Attempts:          item.attempts,
				generation:        item.generation,
			}
			q.mu.Unlock()
			return attempt, nil
		}
		wait := time.Duration(0)
		if q.ready.Len() > 0 {
			wait = q.ready[0].availableAt.Sub(now)
		}
		notify := q.notify
		q.mu.Unlock()

		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return Attempt{}, ctx.Err()
			case <-notify:
				timer.Stop()
			case <-timer.C:
			}
			continue
		}
		select {
		case <-ctx.Done():
			return Attempt{}, ctx.Err()
		case <-notify:
		}
	}
}

func (q *Queue) Complete(attempt Attempt) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.currentAttemptLocked(attempt)
	if item == nil {
		return false
	}
	delete(q.jobs, item.PictureID)
	q.signalLocked()
	return true
}

func (q *Queue) Fail(attempt Attempt, err error, maxAttempts uint, retryDelay time.Duration) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.currentAttemptLocked(attempt)
	if item == nil {
		return false
	}
	message := "unknown error"
	if err != nil {
		message = err.Error()
	}
	item.lastError = message
	if maxAttempts > 0 && item.attempts >= maxAttempts {
		item.status = StatusFailed
		q.signalLocked()
		return true
	}
	item.status = StatusPending
	item.availableAt = q.now().Add(retryDelay)
	heap.Push(&q.ready, item)
	q.signalLocked()
	return true
}

func (q *Queue) Discard(attempt Attempt) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.currentAttemptLocked(attempt)
	if item == nil {
		return false
	}
	delete(q.jobs, item.PictureID)
	q.signalLocked()
	return true
}

func (q *Queue) Cancel(pictureID ouid.OUID) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.jobs[pictureID]
	if item == nil {
		return false
	}
	if item.heapIndex >= 0 {
		heap.Remove(&q.ready, item.heapIndex)
	}
	delete(q.jobs, pictureID)
	q.signalLocked()
	return true
}

func (q *Queue) Snapshots(pictureIDs []ouid.OUID) map[ouid.OUID]Snapshot {
	result := make(map[ouid.OUID]Snapshot)
	if len(pictureIDs) == 0 {
		return result
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, pictureID := range pictureIDs {
		item := q.jobs[pictureID]
		if item == nil {
			continue
		}
		result[pictureID] = Snapshot{
			Status:    item.status,
			Attempts:  item.attempts,
			LastError: item.lastError,
		}
	}
	return result
}

func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.jobs)
}

// ActiveLen returns the number of pending or running jobs (excluding permanently failed jobs).
func (q *Queue) ActiveLen() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.activeLenLocked()
}

// WaitForCapacity blocks until ActiveLen drops below maxActive, ctx is canceled, or the queue closes.
func (q *Queue) WaitForCapacity(ctx context.Context, maxActive int) error {
	if maxActive <= 0 {
		return nil
	}
	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return ErrClosed
		}
		if q.activeLenLocked() < maxActive {
			q.mu.Unlock()
			return nil
		}
		notify := q.notify
		q.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-notify:
		}
	}
}

func (q *Queue) activeLenLocked() int {
	active := 0
	for _, item := range q.jobs {
		if item.status != StatusFailed {
			active++
		}
	}
	return active
}

func (q *Queue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.closed = true
	q.signalLocked()
}

func (q *Queue) currentAttemptLocked(attempt Attempt) *job {
	item := q.jobs[attempt.PictureID]
	if item == nil ||
		item.generation != attempt.generation ||
		item.status != StatusRunning ||
		item.attempts != attempt.Attempts ||
		item.PipelineVersion != attempt.PipelineVersion ||
		item.SourceFingerprint != attempt.SourceFingerprint {
		return nil
	}
	return item
}

func (q *Queue) signalLocked() {
	close(q.notify)
	q.notify = make(chan struct{})
}

func (q *Queue) nextGenerationLocked() uint64 {
	q.nextID++
	return q.nextID
}
