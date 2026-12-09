package telemetry

import (
	"context"
	"maps"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestPositionMetrics(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	metrics, err := NewPositionMetrics(provider)
	if err != nil {
		t.Fatal(err)
	}
	registration, err := metrics.ObservePool(positionSnapshot{queued: 10, active: 4})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	metrics.StaleCheck(ctx, "queued")
	metrics.StaleCheck(ctx, "duplicate")
	metrics.StaleCheck(ctx, "dropped")
	metrics.ScanRowsRead(ctx, 100)
	metrics.ScanRowsRead(ctx, 250)
	metrics.RequestFinished(ctx, "success", 350*time.Millisecond)
	metrics.RequestFinished(ctx, "error", time.Second)
	metrics.RequestDropped(ctx)
	metrics.RequestCancelled(ctx)

	data := readMetrics(t, reader)
	assertPositionGauge(t, data, "tripgo.position_requests.queue.size", 10)
	assertPositionGauge(t, data, "tripgo.position_requests.workers.active", 4)
	assertPositionCounter(t, data, "tripgo.stale_checks", map[string]int64{"queued": 1, "duplicate": 1, "dropped": 1})
	assertPositionCounter(t, data, "tripgo.position_requests", map[string]int64{"success": 1, "error": 1, "dropped": 1})
	assertPositionCounter(t, data, "tripgo.position_requests.cancelled", map[string]int64{"": 1})
	const rowsName = "tripgo.stale_checks.rows_read"
	rows, ok := data[rowsName].Data.(metricdata.Histogram[int64])
	if !ok || len(rows.DataPoints) != 1 || rows.DataPoints[0].Count != 2 || rows.DataPoints[0].Sum != 350 {
		t.Errorf("scan rows metric = %#v, want two values totaling 350", data[rowsName])
	}
	const durationName = "tripgo.position_requests.duration"
	histogram, ok := data[durationName].Data.(metricdata.Histogram[float64])
	if !ok || data[durationName].Unit != "s" {
		t.Fatalf("duration = %#v, want histogram in seconds", data[durationName])
	}
	durations := make(map[string]float64)
	for _, point := range histogram.DataPoints {
		result, _ := point.Attributes.Value(attribute.Key("result"))
		if point.Count != 1 {
			t.Errorf("%s duration count = %d, want 1", result.AsString(), point.Count)
		}
		durations[result.AsString()] = point.Sum
	}
	if !maps.Equal(durations, map[string]float64{"success": 0.35, "error": 1}) {
		t.Errorf("durations = %v, want observations only for attempted requests", durations)
	}
	if err := registration.Unregister(); err != nil {
		t.Fatal(err)
	}
	if _, exists := readMetrics(t, reader)["tripgo.position_requests.queue.size"]; exists {
		t.Error("pool gauge was exported after unregistering its callback")
	}
}

type positionSnapshot struct{ queued, active int64 }

func (s positionSnapshot) Snapshot() (queued, active int64) { return s.queued, s.active }

func readMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var resource metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &resource); err != nil {
		t.Fatal(err)
	}
	result := make(map[string]metricdata.Metrics)
	for _, scope := range resource.ScopeMetrics {
		for _, metric := range scope.Metrics {
			result[metric.Name] = metric
		}
	}
	return result
}

func assertPositionGauge(t *testing.T, data map[string]metricdata.Metrics, name string, want int64) {
	t.Helper()
	gauge, ok := data[name].Data.(metricdata.Gauge[int64])
	if !ok || len(gauge.DataPoints) != 1 || gauge.DataPoints[0].Value != want {
		t.Errorf("%s = %#v, want gauge with value %d", name, data[name].Data, want)
	}
}

func assertPositionCounter(t *testing.T, data map[string]metricdata.Metrics, name string, want map[string]int64) {
	t.Helper()
	counter, ok := data[name].Data.(metricdata.Sum[int64])
	if !ok || !counter.IsMonotonic {
		t.Fatalf("%s = %#v, want monotonic counter", name, data[name].Data)
	}
	got := make(map[string]int64)
	for _, point := range counter.DataPoints {
		result, _ := point.Attributes.Value(attribute.Key("result"))
		got[result.AsString()] = point.Value
	}
	if !maps.Equal(got, want) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}
