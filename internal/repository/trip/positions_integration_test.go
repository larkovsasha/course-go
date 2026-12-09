//go:build integration

package trip_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	domaintrip "github.com/larkovsasha/course-go/internal/domain/trip"
	api "github.com/larkovsasha/course-go/internal/generated"
	"github.com/larkovsasha/course-go/internal/http/router"
	createhandler "github.com/larkovsasha/course-go/internal/http/trip/positioncreate"
	listhandler "github.com/larkovsasha/course-go/internal/http/trip/positionlist"
	"github.com/larkovsasha/course-go/internal/infra/postgres/transaction"
	"github.com/larkovsasha/course-go/internal/infra/telemetry"
	triprepository "github.com/larkovsasha/course-go/internal/repository/trip"
	"github.com/larkovsasha/course-go/internal/usecase/trip/positioncreate"
	"github.com/larkovsasha/course-go/internal/usecase/trip/positionlist"
)

func TestPositionRoutes(t *testing.T) {
	pool := newTestPool(t)
	repository := triprepository.NewRepository(pool, testQueryTimeout)
	value := validTrip()
	cleanupTrip(t, pool, value.ID)
	if err := repository.Create(t.Context(), value); err != nil {
		t.Fatal(err)
	}
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	tripMetrics, err := telemetry.NewTripMetrics(provider, repository)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tripMetrics.Close() })
	httpMetrics, err := telemetry.NewHTTPMetrics(provider)
	if err != nil {
		t.Fatal(err)
	}
	manager := transaction.NewManager(pool, testQueryTimeout)
	logger := slog.New(slog.DiscardHandler)
	create := createhandler.NewHandler(positioncreate.New(repository, manager, nil, tripMetrics, time.Now), logger)
	list := listhandler.NewHandler(positionlist.New(repository), logger)
	handler := router.New(router.NewHandler(nil, nil, nil, nil, create, list), logger, httpMetrics)
	path := "/api/v1/trips/" + value.ID.String() + "/positions"
	first := value.StartedAt.Truncate(time.Microsecond)
	older := first.Add(-time.Minute)

	for _, recorded := range []time.Time{first, older, older} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, positionRequest(t, path, recorded))
		if w.Code != http.StatusCreated {
			t.Fatalf("POST status = %d, response = %s", w.Code, w.Body)
		}
	}
	if err := value.Finish(time.Now()); err != nil {
		t.Fatal(err)
	}
	last, err := repository.Finish(t.Context(), value)
	if err != nil || last == nil || !last.Equal(first) {
		t.Fatalf("finish last_position_at = %v, error = %v, want %v", last, err, first)
	}

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	var route api.TripPositionsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &route); err != nil {
		t.Fatal(err)
	}
	points := route.Positions
	if w.Code != http.StatusOK || len(points) != 3 || !points[0].RecordedAt.Equal(older) ||
		!points[1].RecordedAt.Equal(older) || points[0].Id >= points[1].Id || !points[2].RecordedAt.Equal(first) {
		t.Errorf("GET status = %d, route = %+v", w.Code, route)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, positionRequest(t, path, first))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"trip_completed"`) {
		t.Errorf("POST for completed trip status = %d, response = %s", w.Code, w.Body)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, "/api/v1/trips/invalid/positions", nil))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"invalid_request"`) {
			t.Errorf("%s invalid UUID status = %d, response = %s", method, w.Code, w.Body)
		}
	}
	assertPositionsSaved(t, reader, len(points))
}

func TestRollbackPositionAndFreshness(t *testing.T) {
	pool := newTestPool(t)
	repository := triprepository.NewRepository(pool, testQueryTimeout)
	manager := transaction.NewManager(pool, testQueryTimeout)
	value := validTrip()
	cleanupTrip(t, pool, value.ID)
	if err := repository.Create(t.Context(), value); err != nil {
		t.Fatal(err)
	}
	updateSucceeded := false
	err := manager.Do(t.Context(), func(ctx context.Context) error {
		if err := repository.AdvanceLastPosition(ctx, value.ID, value.StartedAt); err != nil {
			return err
		}
		updateSucceeded = true
		_, err := repository.InsertPosition(ctx, domaintrip.Position{TripID: value.ID, Latitude: 91, RecordedAt: value.StartedAt})
		return err
	})
	if !updateSucceeded || err == nil {
		t.Fatalf("expected failed insert after successful update, updated = %t, error = %v", updateSucceeded, err)
	}
	stored, err := repository.GetByID(t.Context(), value.ID)
	if err != nil || stored.LastPositionAt != nil {
		t.Fatalf("GetByID() last_position_at = %v, error = %v", stored.LastPositionAt, err)
	}
	points, err := repository.ListPositions(t.Context(), value.ID, domaintrip.PositionFilter{})
	if err != nil || len(points) != 0 {
		t.Fatalf("ListPositions() = (%+v, %v), want empty", points, err)
	}
}

func TestFindStaleTrips(t *testing.T) {
	pool := newTestPool(t)
	repository := triprepository.NewRepository(pool, testQueryTimeout)
	now := time.Now().UTC().Truncate(time.Microsecond)
	fixtures := make(map[uuid.UUID]bool)
	var want []uuid.UUID
	for _, test := range []struct {
		age      time.Duration
		pointAge time.Duration
		finished bool
		stale    bool
	}{
		{age: 10 * time.Minute, stale: true},
		{age: 10 * time.Minute, stale: true},
		{age: 9 * time.Minute, pointAge: 6 * time.Minute, stale: true},
		{age: 8 * time.Minute, pointAge: 10 * time.Second},
		{age: 7 * time.Minute, finished: true},
		{age: 20 * time.Second},
	} {
		value := validTrip()
		value.StartedAt = now.Add(-test.age)
		fixtures[value.ID] = true
		cleanupTrip(t, pool, value.ID)
		if test.finished {
			if err := value.Finish(now); err != nil {
				t.Fatal(err)
			}
		}
		if err := repository.Create(t.Context(), value); err != nil {
			t.Fatal(err)
		}
		if test.pointAge != 0 {
			if err := repository.AdvanceLastPosition(t.Context(), value.ID, now.Add(-test.pointAge)); err != nil {
				t.Fatal(err)
			}
		}
		if test.stale {
			want = append(want, value.ID)
		}
	}
	slices.SortFunc(want[:2], func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	page, err := repository.FindStaleTrips(t.Context(), time.Minute, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]uuid.UUID, 0, len(want))
	for _, task := range page.Trips {
		if fixtures[task.TripID] {
			got = append(got, task.TripID)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("stale trip IDs = %v, want %v", got, want)
	}
}

func TestContinueStaleTripBatchWithEqualFreshness(t *testing.T) {
	pool := newTestPool(t)
	repository := triprepository.NewRepository(pool, testQueryTimeout)
	ctx := t.Context()
	freshnessAt := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	const batchSize = 2
	const tripCount = 5
	fixtures := make(map[uuid.UUID]uuid.UUID)
	want := make([]uuid.UUID, 0, tripCount)
	for range tripCount {
		value := validTrip()
		value.StartedAt = freshnessAt
		cleanupTrip(t, pool, value.ID)
		if err := repository.Create(ctx, value); err != nil {
			t.Fatal(err)
		}
		fixtures[value.ID] = value.DriverID
		want = append(want, value.ID)
	}
	slices.SortFunc(want, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })

	page, err := repository.FindStaleTrips(ctx, time.Minute, batchSize, nil)
	if err != nil || page.Next == nil {
		t.Fatalf("expected first batch with a cursor: %v, error %v", page, err)
	}
	cutoff := page.Next.Cutoff
	got := make([]uuid.UUID, 0, tripCount)
	for {
		for _, candidate := range page.Trips {
			if driver, exists := fixtures[candidate.TripID]; exists {
				if driver != candidate.DriverID || !candidate.FreshnessAt.Equal(freshnessAt) {
					t.Errorf("unexpected candidate: %+v", candidate)
				}
				got = append(got, candidate.TripID)
			}
		}
		if page.Next == nil || page.Next.FreshnessAt.After(freshnessAt) {
			break
		}
		if !page.Next.Cutoff.Equal(cutoff) {
			t.Fatalf("cutoff changed from %v to %v", cutoff, page.Next.Cutoff)
		}
		// A recomputed cutoff with this threshold would exclude all fixtures.
		page, err = repository.FindStaleTrips(ctx, 40*365*24*time.Hour, batchSize, page.Next)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("IDs from batches = %v, want %v exactly once in order", got, want)
	}
}

func TestFinishAndPositionSerialize(t *testing.T) {
	pool := newTestPool(t)
	repository := triprepository.NewRepository(pool, testQueryTimeout)
	manager := transaction.NewManager(pool, testQueryTimeout)
	metrics, err := telemetry.NewTripMetrics(noop.NewMeterProvider(), repository)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metrics.Close() })
	usecase := positioncreate.New(repository, manager, nil, metrics, time.Now)
	value := validTrip()
	cleanupTrip(t, pool, value.ID)
	if err := repository.Create(t.Context(), value); err != nil {
		t.Fatal(err)
	}
	if err := value.Finish(time.Now()); err != nil {
		t.Fatal(err)
	}
	recorded := value.StartedAt.Truncate(time.Microsecond)
	start := make(chan struct{})
	saved := make(chan error, 1)
	finished := make(chan error, 1)
	var lastPositionAt *time.Time
	go func() {
		<-start
		_, err := usecase.Execute(t.Context(), domaintrip.Position{TripID: value.ID, RecordedAt: recorded})
		saved <- err
	}()
	go func() {
		<-start
		var err error
		lastPositionAt, err = repository.Finish(t.Context(), value)
		finished <- err
	}()
	close(start)
	saveErr, finishErr := <-saved, <-finished
	if finishErr != nil {
		t.Fatal(finishErr)
	}
	points, err := repository.ListPositions(t.Context(), value.ID, domaintrip.PositionFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if saveErr == nil {
		if len(points) != 1 || lastPositionAt == nil || !lastPositionAt.Equal(recorded) {
			t.Fatalf("saved point must precede finish, points = %+v, last_position_at = %v", points, lastPositionAt)
		}
	} else if !errors.Is(saveErr, domaintrip.ErrTripCompleted) || len(points) != 0 || lastPositionAt != nil {
		t.Fatalf("expected a rejected position after finish, points = %+v, last_position_at = %v, error = %v", points, lastPositionAt, saveErr)
	}
}

func positionRequest(t *testing.T, path string, at time.Time) *http.Request {
	t.Helper()
	body := fmt.Sprintf(`{"coordinates":{"latitude":0,"longitude":0},"recorded_at":%q}`, at.Format(time.RFC3339Nano))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func assertPositionsSaved(t *testing.T, reader *sdkmetric.ManualReader, want int) {
	t.Helper()
	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &metrics); err != nil {
		t.Fatal(err)
	}
	for _, scope := range metrics.ScopeMetrics {
		for _, instrument := range scope.Metrics {
			if instrument.Name == "tripgo.positions.saved" {
				counter, ok := instrument.Data.(metricdata.Sum[int64])
				if !ok || len(counter.DataPoints) != 1 || counter.DataPoints[0].Value != int64(want) {
					t.Errorf("saved metric = %#v, want %d committed points", instrument.Data, want)
				}
				return
			}
		}
	}
	t.Error("tripgo.positions.saved was not exported")
}
