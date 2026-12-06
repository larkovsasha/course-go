package trippositions

import (
	"errors"
	"sync"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

var (
	ErrSlowSubscriber = errors.New("position subscriber could not keep up")
	ErrStopping       = errors.New("position streams shutting down")
)

type Hub struct {
	mu     sync.Mutex
	trips  map[uuid.UUID]map[*Subscription]struct{}
	size   int
	closed bool
}

type Subscription struct {
	tripID uuid.UUID
	points chan trip.Position
	done   chan struct{}
	err    error
}

func New(size int) *Hub {
	return &Hub{trips: make(map[uuid.UUID]map[*Subscription]struct{}), size: size}
}

func (s *Subscription) Points() <-chan trip.Position { return s.points }
func (s *Subscription) Done() <-chan struct{}        { return s.done }

// Err is available after Done closes.
func (s *Subscription) Err() error { return s.err }

func (h *Hub) Subscribe(tripID uuid.UUID) *Subscription {
	s := &Subscription{tripID: tripID, points: make(chan trip.Position, h.size), done: make(chan struct{})}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		s.end(ErrStopping)
		return s
	}
	if h.trips[tripID] == nil {
		h.trips[tripID] = make(map[*Subscription]struct{})
	}
	h.trips[tripID][s] = struct{}{}
	return s
}

func (h *Hub) Unsubscribe(s *Subscription) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.trips[s.tripID][s]; ok {
		h.remove(s, nil)
	}
}

func (h *Hub) Publish(point trip.Position) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.trips[point.TripID] {
		select {
		case s.points <- point:
		default:
			h.remove(s, ErrSlowSubscriber)
		}
	}
}

func (h *Hub) Finish(tripID uuid.UUID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.trips[tripID] {
		s.end(nil)
	}
	delete(h.trips, tripID)
}

func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for _, subscribers := range h.trips {
		for s := range subscribers {
			s.end(ErrStopping)
		}
	}
	clear(h.trips)
}

func (h *Hub) remove(s *Subscription, err error) {
	subscribers := h.trips[s.tripID]
	delete(subscribers, s)
	if len(subscribers) == 0 {
		delete(h.trips, s.tripID)
	}
	s.end(err)
}

func (s *Subscription) end(err error) {
	s.err = err
	close(s.done)
	close(s.points)
}
