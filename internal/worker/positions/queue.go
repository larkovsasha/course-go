package positions

import (
	"bytes"
	"container/heap"
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
)

const (
	queued    = "queued"
	duplicate = "duplicate"
	dropped   = "dropped"
)

type task struct {
	tripID      uuid.UUID
	driverID    uuid.UUID
	freshnessAt time.Time
	scanSpan    trace.SpanContext
	index       int // -1 outside the heap
}

type taskHeap []*task

func (h taskHeap) Len() int { return len(h) }

func (h taskHeap) Less(i, j int) bool {
	a, b := h[i], h[j]
	if order := a.freshnessAt.Compare(b.freshnessAt); order != 0 {
		return order < 0
	}
	return bytes.Compare(a.tripID[:], b.tripID[:]) < 0
}

func (h taskHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}

func (h *taskHeap) Push(value any) {
	item := value.(*task)
	item.index = len(*h)
	*h = append(*h, item)
}

func (h *taskHeap) Pop() any {
	index := len(*h) - 1
	item := (*h)[index]
	(*h)[index] = nil
	*h = (*h)[:index]
	item.index = -1
	return item
}

type queue struct {
	mu      sync.Mutex
	tasks   taskHeap
	pending map[uuid.UUID]*task
	limit   int
	ready   chan struct{}
	done    chan struct{}
	closed  bool
}

func newQueue(size int) *queue {
	return &queue{
		pending: make(map[uuid.UUID]*task), limit: size, ready: make(chan struct{}, 1), done: make(chan struct{}),
	}
}

func (q *queue) enqueue(item *task) (string, *task) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, exists := q.pending[item.tripID]; exists {
		return duplicate, nil
	}

	var evicted *task
	if len(q.tasks) == q.limit {
		newest := 0
		for i := 1; i < len(q.tasks); i++ {
			if q.tasks.Less(newest, i) {
				newest = i
			}
		}
		if !item.freshnessAt.Before(q.tasks[newest].freshnessAt) {
			return dropped, item
		}
		evicted = q.remove(newest)
	}
	heap.Push(&q.tasks, item)
	q.pending[item.tripID] = item
	q.signalReady()
	return queued, evicted
}

func (q *queue) take(ctx context.Context) *task {
	for {
		q.mu.Lock()
		if ctx.Err() != nil {
			q.mu.Unlock()
			return nil
		}
		if len(q.tasks) > 0 {
			item := heap.Pop(&q.tasks).(*task)
			if len(q.tasks) > 0 {
				q.signalReady()
			}
			q.mu.Unlock()
			return item
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-q.done:
		case <-q.ready:
		}
	}
}

func (q *queue) signalReady() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

func (q *queue) stop() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	close(q.done)
}

func (q *queue) release(item *task) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.pending, item.tripID)
}

func (q *queue) cancel(tripID uuid.UUID) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if item := q.pending[tripID]; item != nil && item.index >= 0 {
		q.remove(item.index)
		return true
	}
	return false
}

func (q *queue) remove(index int) *task {
	item := heap.Remove(&q.tasks, index).(*task)
	delete(q.pending, item.tripID)
	return item
}

func (q *queue) size() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.tasks)
}
