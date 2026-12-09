package positions

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func TestFullQueueDoesNotBlockScanner(t *testing.T) {
	control := gomock.NewController(t)
	repo, gateway, metrics := NewMockstaleTrips(control), NewMockPushGateway(control), NewMockmetrics(control)
	first, waiting, overflow := candidate(), candidate(), candidate()
	var logs bytes.Buffer
	pool := New(testSettings(1, 1), repo, gateway, metrics, noop.NewTracerProvider().Tracer("test"),
		slog.New(slog.NewJSONHandler(&logs, nil)))
	started := make(chan struct{})
	release := make(chan struct{})
	checks := make(chan string, 6)
	results := make(chan string, 3)
	gateway.EXPECT().RequestPosition(gomock.Any(), first.TripID, first.DriverID).
		DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	gateway.EXPECT().RequestPosition(gomock.Any(), waiting.TripID, waiting.DriverID).Return(nil)
	gateway.EXPECT().RequestPosition(gomock.Any(), overflow.TripID, overflow.DriverID).Return(nil)
	metrics.EXPECT().StaleCheck(gomock.Any(), gomock.Any()).Times(6).
		Do(func(_ context.Context, result string) { checks <- result })
	metrics.EXPECT().RequestDropped(gomock.Any())
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(1)).Times(2)
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(4))
	metrics.EXPECT().RequestFinished(gomock.Any(), "success", gomock.Any()).Times(3).
		Do(func(_ context.Context, result string, _ time.Duration) { results <- result })
	gomock.InOrder(
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: []trip.StaleTrip{first}}, nil),
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: []trip.StaleTrip{first, waiting, waiting, overflow}}, nil),
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: []trip.StaleTrip{overflow}}, nil),
	)
	timer, stop, done := startPool(t, pool)
	timer.tick()
	assertCheck(t, checks, queued)
	await(t, started)
	timer.tick()
	for _, outcome := range []string{duplicate, queued, duplicate, dropped} {
		assertCheck(t, checks, outcome)
	}
	if size, active := pool.Snapshot(); size != 1 || active != 1 {
		t.Fatalf("snapshot = (%d, %d), want (1, 1)", size, active)
	}
	close(release)
	await(t, results)
	await(t, results)
	timer.tick()
	assertCheck(t, checks, queued)
	stop()
	await(t, done)
	await(t, results)
	if text := logs.String(); !strings.Contains(text, `"level":"WARN","msg":"position request queue full"`) {
		t.Errorf("missing full-queue warning in %s", text)
	}
}

func TestCancellingPreviousTaskDoesNotCancelNewTask(t *testing.T) {
	control := gomock.NewController(t)
	repo, gateway, metrics := NewMockstaleTrips(control), NewMockPushGateway(control), NewMockmetrics(control)
	blocker, previous := candidate(), candidate()
	replacement := previous
	replacement.DriverID = uuid.New()
	pool := New(testSettings(1, 2), repo, gateway, metrics, noop.NewTracerProvider().Tracer("test"), discardLogger())
	started := make(chan struct{})
	release := make(chan struct{})
	checks := make(chan struct{}, 3)
	gateway.EXPECT().RequestPosition(gomock.Any(), blocker.TripID, blocker.DriverID).
		DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	gateway.EXPECT().RequestPosition(gomock.Any(), replacement.TripID, replacement.DriverID).Return(nil)
	metrics.EXPECT().StaleCheck(gomock.Any(), queued).Times(3).
		Do(func(context.Context, string) { checks <- struct{}{} })
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(1)).Times(3)
	metrics.EXPECT().RequestCancelled(gomock.Any())
	metrics.EXPECT().RequestFinished(gomock.Any(), "success", gomock.Any()).Times(2)
	gomock.InOrder(
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: []trip.StaleTrip{blocker}}, nil),
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: []trip.StaleTrip{previous}}, nil),
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: []trip.StaleTrip{replacement}}, nil),
	)
	timer, stop, done := startPool(t, pool)
	timer.tick()
	await(t, checks)
	await(t, started)
	timer.tick()
	await(t, checks)
	pool.Cancel(t.Context(), previous.TripID)
	if size, _ := pool.Snapshot(); size != 0 {
		t.Fatalf("queue size after cancellation = %d, want 0", size)
	}
	timer.tick()
	await(t, checks)
	stop()
	close(release)
	await(t, done)
}

func TestPoolDrainsWithFixedWorkerCount(t *testing.T) {
	const workerCount = 2
	const taskCount = 7
	control := gomock.NewController(t)
	repo, gateway, metrics := NewMockstaleTrips(control), NewMockPushGateway(control), NewMockmetrics(control)
	pool := New(testSettings(workerCount, taskCount), repo, gateway, metrics, noop.NewTracerProvider().Tracer("test"), discardLogger())
	trips := make([]trip.StaleTrip, taskCount)
	started := make(chan struct{}, taskCount)
	checks := make(chan struct{}, taskCount)
	release := make(chan struct{})
	for i := range trips {
		trips[i] = candidate()
		gateway.EXPECT().RequestPosition(gomock.Any(), trips[i].TripID, trips[i].DriverID).
			DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
				started <- struct{}{}
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
	}
	repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: trips}, nil)
	metrics.EXPECT().StaleCheck(gomock.Any(), queued).Times(taskCount).
		Do(func(context.Context, string) { checks <- struct{}{} })
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(taskCount))
	metrics.EXPECT().RequestFinished(gomock.Any(), "success", gomock.Any()).Times(taskCount)

	timer, stop, done := startPool(t, pool)
	timer.tick()
	for range taskCount {
		await(t, checks)
	}
	for range workerCount {
		await(t, started)
	}
	if size, active := pool.Snapshot(); size != taskCount-workerCount || active != workerCount {
		t.Fatalf("snapshot before drain = (%d, %d)", size, active)
	}
	stop()
	await(t, timer.stopped)
	close(release)
	await(t, done)
	if size, active := pool.Snapshot(); size != 0 || active != 0 {
		t.Fatalf("snapshot after drain = (%d, %d)", size, active)
	}
}

func TestPushFailuresDoNotStopWorker(t *testing.T) {
	control := gomock.NewController(t)
	repo, gateway, metrics := NewMockstaleTrips(control), NewMockPushGateway(control), NewMockmetrics(control)
	trips := staleCandidates(3)
	failed, slow, succeeding := trips[0], trips[1], trips[2]
	settings := testSettings(1, 3)
	settings.RequestTimeout = 20 * time.Millisecond
	pool := New(settings, repo, gateway, metrics, noop.NewTracerProvider().Tracer("test"), discardLogger())
	results := make(chan string, 3)
	repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: trips}, nil)
	gomock.InOrder(
		gateway.EXPECT().RequestPosition(gomock.Any(), failed.TripID, failed.DriverID).Return(errors.New("push offline")),
		gateway.EXPECT().RequestPosition(gomock.Any(), slow.TripID, slow.DriverID).
			DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
				<-ctx.Done()
				return ctx.Err()
			}),
		gateway.EXPECT().RequestPosition(gomock.Any(), succeeding.TripID, succeeding.DriverID).Return(nil),
	)
	metrics.EXPECT().StaleCheck(gomock.Any(), queued).Times(3)
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(3))
	metrics.EXPECT().RequestFinished(gomock.Any(), gomock.Any(), gomock.Any()).Times(3).
		Do(func(_ context.Context, result string, _ time.Duration) { results <- result })
	timer, stop, done := startPool(t, pool)
	timer.tick()
	for _, want := range []string{"error", "error", "success"} {
		assertCheck(t, results, want)
	}
	stop()
	await(t, done)
}

func TestPushPanicDoesNotStopWorker(t *testing.T) {
	control := gomock.NewController(t)
	repo, gateway, metrics := NewMockstaleTrips(control), NewMockPushGateway(control), NewMockmetrics(control)
	trips := staleCandidates(2)
	first, second := trips[0], trips[1]
	var logs bytes.Buffer
	pool := New(testSettings(1, 2), repo, gateway, metrics, noop.NewTracerProvider().Tracer("test"),
		slog.New(slog.NewJSONHandler(&logs, nil)))
	results := make(chan string, 3)
	gomock.InOrder(
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: trips}, nil),
		repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: trips[:1]}, nil),
	)
	gomock.InOrder(
		gateway.EXPECT().RequestPosition(gomock.Any(), first.TripID, first.DriverID).
			DoAndReturn(func(context.Context, uuid.UUID, uuid.UUID) error { panic("push gateway panic") }),
		gateway.EXPECT().RequestPosition(gomock.Any(), second.TripID, second.DriverID).Return(nil),
		gateway.EXPECT().RequestPosition(gomock.Any(), first.TripID, first.DriverID).Return(nil),
	)
	metrics.EXPECT().StaleCheck(gomock.Any(), queued).Times(3)
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(2))
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(1))
	metrics.EXPECT().RequestFinished(gomock.Any(), gomock.Any(), gomock.Any()).Times(3).
		Do(func(_ context.Context, result string, _ time.Duration) { results <- result })

	timer, stop, done := startPool(t, pool)
	timer.tick()
	assertCheck(t, results, "error")
	assertCheck(t, results, "success")
	timer.tick()
	assertCheck(t, results, "success")
	stop()
	await(t, done)
	if size, active := pool.Snapshot(); size != 0 || active != 0 {
		t.Errorf("snapshot = (%d, %d), want (0, 0)", size, active)
	}
	if text := logs.String(); !strings.Contains(text, `"level":"ERROR","msg":"position request panicked"`) ||
		!strings.Contains(text, `"trip_id":"`+first.TripID.String()+`"`) ||
		!strings.Contains(text, `"panic":"push gateway panic"`) ||
		!strings.Contains(text, `"stack":"goroutine `) || !strings.Contains(text, ".RequestPosition(") {
		t.Errorf("expected panic log with trip ID and stack, got %s", text)
	}
}

func TestScannerDoesNotOverlapChecks(t *testing.T) {
	control := gomock.NewController(t)
	repo, gateway, metrics := NewMockstaleTrips(control), NewMockPushGateway(control), NewMockmetrics(control)
	firstStarted := make(chan struct{})
	firstFinished := make(chan struct{})
	release := make(chan struct{})
	secondStarted := make(chan struct{})
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(0)).Times(2)
	repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).DoAndReturn(func(ctx context.Context, _ time.Duration, _ int, _ *trip.StaleTripCursor) (trip.StaleTripPage, error) {
		close(firstStarted)
		defer close(firstFinished)
		select {
		case <-release:
			return trip.StaleTripPage{}, errors.New("test query error")
		case <-ctx.Done():
			return trip.StaleTripPage{}, ctx.Err()
		}
	})
	repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).DoAndReturn(func(ctx context.Context, _ time.Duration, _ int, _ *trip.StaleTripCursor) (trip.StaleTripPage, error) {
		select {
		case <-firstFinished:
		default:
			t.Error("second scan started before first finished")
		}
		close(secondStarted)
		<-ctx.Done()
		return trip.StaleTripPage{}, ctx.Err()
	})
	pool := New(testSettings(1, 1), repo, gateway, metrics, noop.NewTracerProvider().Tracer("test"), discardLogger())
	timer, stop, done := startPool(t, pool)
	timer.tick()
	await(t, firstStarted)
	timer.tick()
	close(release)
	await(t, secondStarted)
	stop()
	await(t, timer.stopped)
	await(t, done)
}

func TestWorkerSpanLinksToScan(t *testing.T) {
	control := gomock.NewController(t)
	repo, gateway, metrics := NewMockstaleTrips(control), NewMockPushGateway(control), NewMockmetrics(control)
	point := candidate()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	pool := New(testSettings(1, 1), repo, gateway, metrics, provider.Tracer("test"), discardLogger())
	checked := make(chan struct{})
	repo.EXPECT().FindStaleTrips(gomock.Any(), time.Minute, 100, nil).Return(trip.StaleTripPage{Trips: []trip.StaleTrip{point}}, nil)
	metrics.EXPECT().StaleCheck(gomock.Any(), queued).Do(func(context.Context, string) { close(checked) })
	metrics.EXPECT().ScanRowsRead(gomock.Any(), int64(1))
	gateway.EXPECT().RequestPosition(gomock.Any(), point.TripID, point.DriverID).Return(nil)
	metrics.EXPECT().RequestFinished(gomock.Any(), "success", gomock.Any())
	timer, stop, done := startPool(t, pool)
	timer.tick()
	await(t, checked)
	stop()
	await(t, done)
	spans := make(map[string]sdktrace.ReadOnlySpan)
	for _, span := range recorder.Ended() {
		spans[span.Name()] = span
	}
	scan, worker := spans["positions.scan"], spans["positions.request"]
	if scan == nil || worker == nil {
		t.Fatalf("expected scan and worker spans, got %v", spans)
	}
	links := worker.Links()
	if worker.Parent().IsValid() || len(links) != 1 || !links[0].SpanContext.Equal(scan.SpanContext()) {
		t.Fatalf("worker parent = %v, links = %v", worker.Parent(), links)
	}
}

func testSettings(workers, size int) Settings {
	return Settings{
		CheckInterval:  30 * time.Second,
		StaleAfter:     time.Minute,
		RequestTimeout: 3 * time.Second,
		Workers:        workers,
		QueueSize:      size,
		ScanBatchSize:  100,
	}
}

func candidate() trip.StaleTrip { return trip.StaleTrip{TripID: uuid.New(), DriverID: uuid.New()} }

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

type manualTicker struct {
	ticks   chan time.Time
	stopped chan struct{}
}

func (t *manualTicker) Ticks() <-chan time.Time { return t.ticks }
func (t *manualTicker) Stop()                   { close(t.stopped) }
func (t *manualTicker) tick()                   { t.ticks <- time.Now() }

func startPool(t *testing.T, pool *Pool) (*manualTicker, context.CancelFunc, <-chan struct{}) {
	t.Helper()
	timer := &manualTicker{ticks: make(chan time.Time, 1), stopped: make(chan struct{})}
	pool.newTicker = func(time.Duration) ticker { return timer }
	scanCtx, stopScan := context.WithCancel(t.Context())
	workerCtx, stopWorkers := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		pool.Run(scanCtx, workerCtx)
	}()
	t.Cleanup(func() {
		stopScan()
		stopWorkers()
		await(t, done)
	})
	return timer, stopScan, done
}

func assertCheck(t *testing.T, ch <-chan string, want string) {
	t.Helper()
	if got := await(t, ch); got != want {
		t.Fatalf("result = %q, want %q", got, want)
	}
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for test event")
		var zero T
		return zero
	}
}
