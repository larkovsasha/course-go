package telemetry

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type positionPool interface {
	Snapshot() (queued, active int64)
}

type PositionMetrics struct {
	meter     metric.Meter
	checks    metric.Int64Counter
	rowsRead  metric.Int64Histogram
	requests  metric.Int64Counter
	cancelled metric.Int64Counter
	duration  metric.Float64Histogram
	queue     metric.Int64ObservableGauge
	workers   metric.Int64ObservableGauge
}

func NewPositionMetrics(provider metric.MeterProvider) (*PositionMetrics, error) {
	meter := provider.Meter("trip-service/positions")
	checks, err := meter.Int64Counter("tripgo.stale_checks")
	if err != nil {
		return nil, fmt.Errorf("create stale check metric: %w", err)
	}
	rowsRead, err := meter.Int64Histogram("tripgo.stale_checks.rows_read")
	if err != nil {
		return nil, fmt.Errorf("create stale check rows read metric: %w", err)
	}
	requests, err := meter.Int64Counter("tripgo.position_requests")
	if err != nil {
		return nil, fmt.Errorf("create position request metric: %w", err)
	}
	cancelled, err := meter.Int64Counter("tripgo.position_requests.cancelled")
	if err != nil {
		return nil, fmt.Errorf("create cancelled position request metric: %w", err)
	}
	duration, err := meter.Float64Histogram("tripgo.position_requests.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create position request duration metric: %w", err)
	}
	queue, err := meter.Int64ObservableGauge("tripgo.position_requests.queue.size")
	if err != nil {
		return nil, fmt.Errorf("create position queue size metric: %w", err)
	}
	workers, err := meter.Int64ObservableGauge("tripgo.position_requests.workers.active")
	if err != nil {
		return nil, fmt.Errorf("create active position worker metric: %w", err)
	}
	return &PositionMetrics{
		meter:     meter,
		checks:    checks,
		rowsRead:  rowsRead,
		requests:  requests,
		cancelled: cancelled,
		duration:  duration,
		queue:     queue,
		workers:   workers,
	}, nil
}

func (m *PositionMetrics) ObservePool(pool positionPool) (metric.Registration, error) {
	return m.meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		queued, active := pool.Snapshot()
		observer.ObserveInt64(m.queue, queued)
		observer.ObserveInt64(m.workers, active)
		return nil
	}, m.queue, m.workers)
}

func (m *PositionMetrics) StaleCheck(ctx context.Context, result string) {
	m.checks.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}

func (m *PositionMetrics) ScanRowsRead(ctx context.Context, count int64) {
	m.rowsRead.Record(ctx, count)
}

func (m *PositionMetrics) RequestFinished(ctx context.Context, result string, duration time.Duration) {
	attrs := metric.WithAttributes(attribute.String("result", result))
	m.requests.Add(ctx, 1, attrs)
	m.duration.Record(ctx, duration.Seconds(), attrs)
}

func (m *PositionMetrics) RequestDropped(ctx context.Context) {
	m.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "dropped")))
}

func (m *PositionMetrics) RequestCancelled(ctx context.Context) {
	m.cancelled.Add(ctx, 1)
}
