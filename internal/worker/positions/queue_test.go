package positions

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPriorityQueueTakesOldestAcrossTicks(t *testing.T) {
	queue := newQueue(3)
	firstTickOldest := queuedAt(5)
	firstTickNewest := queuedAt(10)
	secondTickOldest := queuedAt(0)
	for _, item := range []*task{firstTickNewest, firstTickOldest, secondTickOldest} {
		if result, evicted := queue.enqueue(item); result != queued || evicted != nil {
			t.Fatalf("enqueue() = %s, %v, want queued", result, evicted)
		}
	}
	queue.stop()
	for _, want := range []*task{secondTickOldest, firstTickOldest, firstTickNewest} {
		if got := queue.take(t.Context()); got != want {
			t.Fatalf("take() = %v, want %v", got, want)
		}
		queue.release(want)
	}
	if item := queue.take(t.Context()); item != nil {
		t.Fatalf("take() after drain = %v, want nil", item)
	}
}

func TestPriorityQueueEvictsNewestWhenFull(t *testing.T) {
	queue := newQueue(2)
	oldest, newest := queuedAt(1), queuedAt(3)
	replacement, newer := queuedAt(2), queuedAt(4)
	queue.enqueue(oldest)
	queue.enqueue(newest)
	if result, evicted := queue.enqueue(replacement); result != queued || evicted != newest {
		t.Fatalf("enqueue replacement = %s, %v, want newest evicted", result, evicted)
	}
	if result, rejected := queue.enqueue(newer); result != dropped || rejected != newer {
		t.Fatalf("enqueue newer = %s, %v, want incoming rejected", result, rejected)
	}
	if queue.cancel(newest.tripID) || queue.cancel(newer.tripID) {
		t.Fatal("evicted or rejected task remained pending")
	}
	queue.stop()
	for _, want := range []*task{oldest, replacement} {
		if got := queue.take(t.Context()); got != want {
			t.Fatalf("take() = %v, want %v", got, want)
		}
	}
}

func queuedAt(second int) *task {
	return &task{tripID: uuid.New(), freshnessAt: time.Unix(int64(second), 0)}
}
