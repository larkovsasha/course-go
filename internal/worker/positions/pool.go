package positions

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

type Settings struct {
	CheckInterval  time.Duration
	StaleAfter     time.Duration
	RequestTimeout time.Duration
	Workers        int
	QueueSize      int
	ScanBatchSize  int
}

type Pool struct {
	settings  Settings
	repo      staleTrips
	gateway   PushGateway
	metrics   metrics
	tracer    trace.Tracer
	logger    *slog.Logger
	newTicker func(time.Duration) ticker
	queue     *queue
	active    atomic.Int64
}

func New(settings Settings, repo staleTrips, gateway PushGateway, metrics metrics, tracer trace.Tracer, logger *slog.Logger) *Pool {
	return &Pool{
		settings: settings,
		repo:     repo,
		gateway:  gateway,
		metrics:  metrics,
		tracer:   tracer,
		logger:   logger,
		newTicker: func(interval time.Duration) ticker {
			return systemTicker{time.NewTicker(interval)}
		},
		queue: newQueue(settings.QueueSize),
	}
}

type systemTicker struct{ *time.Ticker }

func (t systemTicker) Ticks() <-chan time.Time { return t.C }

// Run is called once. Cancelling scanCtx stops ingestion and drains the queue.
// Cancelling workerCtx also interrupts requests and stops draining.
func (p *Pool) Run(scanCtx, workerCtx context.Context) {
	p.logger.InfoContext(scanCtx, "position polling started", "workers", p.settings.Workers)
	defer p.logger.InfoContext(scanCtx, "position polling stopped")

	var workers sync.WaitGroup
	for range p.settings.Workers {
		workers.Go(func() { p.work(workerCtx) })
	}

	p.scan(scanCtx)
	p.queue.stop()
	workers.Wait()
}

func (p *Pool) scan(ctx context.Context) {
	timer := p.newTicker(p.settings.CheckInterval)
	defer timer.Stop()
	ticks := timer.Ticks()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok || ctx.Err() != nil {
				return
			}
			p.check(ctx)
		}
	}
}

func (p *Pool) check(ctx context.Context) {
	ctx, span := p.tracer.Start(ctx, "positions.scan")
	defer span.End()
	var rowsRead int64
	defer func() { p.metrics.ScanRowsRead(ctx, rowsRead) }()

	var cursor *trip.StaleTripCursor
	for ctx.Err() == nil {
		page, err := p.repo.FindStaleTrips(ctx, p.settings.StaleAfter, p.settings.ScanBatchSize, cursor)
		if err != nil {
			if ctx.Err() == nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, "stale trip query failed")
				p.logger.ErrorContext(ctx, "query stale trips", "error", err)
			}
			return
		}
		rowsRead += int64(len(page.Trips))
		for _, candidate := range page.Trips {
			if ctx.Err() != nil || p.enqueue(ctx, candidate, span.SpanContext()) {
				return
			}
		}
		cursor = page.Next
		if cursor == nil {
			return
		}
	}
}

func (p *Pool) enqueue(ctx context.Context, candidate trip.StaleTrip, span trace.SpanContext) bool {
	result, discarded := p.queue.enqueue(&task{
		tripID: candidate.TripID, driverID: candidate.DriverID, freshnessAt: candidate.FreshnessAt, scanSpan: span,
	})
	p.metrics.StaleCheck(ctx, result)
	if discarded == nil {
		return false
	}
	if result == queued {
		p.metrics.StaleCheck(ctx, dropped)
	}
	p.metrics.RequestDropped(ctx)
	p.logger.WarnContext(ctx, "position request queue full", "trip_id", discarded.tripID)
	return true
}

func (p *Pool) work(ctx context.Context) {
	for item := p.queue.take(ctx); item != nil; item = p.queue.take(ctx) {
		p.process(ctx, item)
	}
}

func (p *Pool) process(ctx context.Context, task *task) {
	ctx, span := p.tracer.Start(ctx, "positions.request", trace.WithNewRoot(), trace.WithLinks(trace.Link{SpanContext: task.scanSpan}))
	defer span.End()

	startedAt := time.Now()
	defer func() {
		if panicValue := recover(); panicValue != nil {
			duration := time.Since(startedAt)
			span.RecordError(fmt.Errorf("push request panicked: %v", panicValue))
			span.SetStatus(codes.Error, "push request panicked")
			p.logger.ErrorContext(ctx, "position request panicked", "trip_id", task.tripID,
				"panic", panicValue, "stack", string(debug.Stack()))
			p.metrics.RequestFinished(ctx, "error", duration)
		}
	}()

	duration, err := p.request(ctx, task)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "push request failed")
		p.logger.WarnContext(ctx, "request trip position", "trip_id", task.tripID, "error", err)
		p.metrics.RequestFinished(ctx, "error", duration)
		return
	}
	p.metrics.RequestFinished(ctx, "success", duration)
}

func (p *Pool) request(ctx context.Context, task *task) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, p.settings.RequestTimeout)
	defer cancel()
	p.active.Add(1)
	defer p.active.Add(-1)
	defer p.queue.release(task)
	startedAt := time.Now()
	err := p.gateway.RequestPosition(ctx, task.tripID, task.driverID)
	return time.Since(startedAt), err
}

func (p *Pool) Snapshot() (queued, active int64) {
	return int64(p.queue.size()), p.active.Load()
}

func (p *Pool) Cancel(ctx context.Context, tripID uuid.UUID) {
	if p.queue.cancel(tripID) {
		p.metrics.RequestCancelled(ctx)
	}
}
