package positions

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

func TestScannerReadsAllThreeBatchesWhenQueueHasCapacity(t *testing.T) {
	control := gomock.NewController(t)
	repo, metrics := NewMockstaleTrips(control), NewMockmetrics(control)
	pool := New(testSettings(1, 250), repo, NewMockPushGateway(control), metrics,
		noop.NewTracerProvider().Tracer("test"), discardLogger())
	trips := staleCandidates(250)
	first := nextPage(trips[:100])
	second := nextPage(trips[100:200])
	gomock.InOrder(
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(first, nil),
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, first.Next).Return(second, nil),
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, second.Next).
			Return(trip.StaleTripPage{Trips: trips[200:]}, nil),
	)
	metrics.EXPECT().StaleCheck(gomock.Any(), queued).Times(250)
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(250))
	pool.check(t.Context())
	if size, _ := pool.Snapshot(); size != 250 {
		t.Errorf("queue size = %d, want 250", size)
	}
}

func TestScannerStopsAfterFirstBatchWhenQueueRejectsTask(t *testing.T) {
	control := gomock.NewController(t)
	repo, metrics := NewMockstaleTrips(control), NewMockmetrics(control)
	pool := New(testSettings(1, 50), repo, NewMockPushGateway(control), metrics,
		noop.NewTracerProvider().Tracer("test"), discardLogger())
	trips := staleCandidates(250)
	gomock.InOrder(
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(nextPage(trips[:100]), nil),
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{}, nil),
	)
	metrics.EXPECT().StaleCheck(gomock.Any(), queued).Times(50)
	metrics.EXPECT().StaleCheck(gomock.Any(), dropped)
	metrics.EXPECT().RequestDropped(gomock.Any())
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(100))
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(0))
	pool.check(t.Context())
	if size, _ := pool.Snapshot(); size != 50 {
		t.Errorf("queue size = %d, want 50", size)
	}
	pool.check(t.Context())
}

func TestScannerRecordsEvictionAndEndsTick(t *testing.T) {
	control := gomock.NewController(t)
	repo, metrics := NewMockstaleTrips(control), NewMockmetrics(control)
	var logs bytes.Buffer
	pool := New(testSettings(1, 1), repo, NewMockPushGateway(control), metrics,
		noop.NewTracerProvider().Tracer("test"), slog.New(slog.NewJSONHandler(&logs, nil)))
	trips := staleCandidates(100)
	previous := candidate()
	previous.FreshnessAt = trips[0].FreshnessAt.Add(time.Second)
	pool.queue.enqueue(&task{tripID: previous.TripID, freshnessAt: previous.FreshnessAt})
	repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(nextPage(trips), nil)
	gomock.InOrder(
		metrics.EXPECT().StaleCheck(gomock.Any(), queued),
		metrics.EXPECT().StaleCheck(gomock.Any(), dropped),
		metrics.EXPECT().RequestDropped(gomock.Any()),
		metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(100)),
	)
	pool.check(t.Context())
	pool.queue.stop()
	if item := pool.queue.take(t.Context()); item == nil || item.tripID != trips[0].TripID {
		t.Fatalf("first task = %v, want oldest incoming trip %s", item, trips[0].TripID)
	}
	if text := logs.String(); !strings.Contains(text, `"level":"WARN"`) || !strings.Contains(text, previous.TripID.String()) {
		t.Errorf("expected warning for evicted trip, got %s", text)
	}
}

func staleCandidates(count int) []trip.StaleTrip {
	start := time.Date(2026, time.November, 26, 0, 0, 0, 0, time.UTC)
	trips := make([]trip.StaleTrip, count)
	for i := range trips {
		trips[i] = candidate()
		trips[i].FreshnessAt = start.Add(time.Duration(i) * time.Second)
	}
	return trips
}

func nextPage(trips []trip.StaleTrip) trip.StaleTripPage {
	last := trips[len(trips)-1]
	cutoff := trips[0].FreshnessAt.Truncate(time.Hour).Add(time.Hour)
	return trip.StaleTripPage{
		Trips: trips,
		Next:  &trip.StaleTripCursor{Cutoff: cutoff, FreshnessAt: last.FreshnessAt, TripID: last.TripID},
	}
}
