package trippositions

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

func TestHubBroadcastsAndClosesSlowSubscriber(t *testing.T) {
	hub := New(1)
	id := uuid.New()
	fast := hub.Subscribe(id)
	slow := hub.Subscribe(id)
	unrelated := hub.Subscribe(uuid.New())
	t.Cleanup(hub.Close)
	first := trip.Position{ID: 1, TripID: id}
	second := trip.Position{ID: 2, TripID: id}
	hub.Publish(first)
	assertPoint(t, fast, first)
	hub.Publish(second)
	assertPoint(t, fast, second)
	assertEnded(t, slow, ErrSlowSubscriber)
	assertPoint(t, slow, first)
	select {
	case point := <-unrelated.Points():
		t.Fatalf("unrelated trip received point %+v", point)
	default:
	}
	hub.Finish(id)
	assertEnded(t, fast, nil)
	hub.Unsubscribe(slow)
	hub.Close()
	assertEnded(t, unrelated, ErrStopping)
	assertEnded(t, hub.Subscribe(id), ErrStopping)
}

func assertPoint(t *testing.T, s *Subscription, want trip.Position) {
	t.Helper()
	select {
	case point := <-s.Points():
		if point != want {
			t.Errorf("point = %+v, want %+v", point, want)
		}
	default:
		t.Fatal("subscriber did not get a point")
	}
}

func assertEnded(t *testing.T, s *Subscription, want error) {
	t.Helper()
	select {
	case <-s.Done():
		if !errors.Is(s.Err(), want) {
			t.Errorf("subscription err = %v, want %v", s.Err(), want)
		}
	default:
		t.Fatal("subscription did not end")
	}
}
