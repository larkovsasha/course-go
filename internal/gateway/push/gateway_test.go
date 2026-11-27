package push

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/larkovsasha/course-go/internal/worker/positions"
)

func TestRequestPositionContract(t *testing.T) {
	tripID, driverID := uuid.New(), uuid.New()
	requests := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/push" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request = %s %s, Content-Type %q", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
		var body struct {
			RequestID   string            `json:"request_id"`
			RecipientID string            `json:"recipient_id"`
			Kind        string            `json:"kind"`
			Data        map[string]string `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode push request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if body.RequestID == "" || body.RecipientID != driverID.String() || body.Kind != "REQUEST_POSITION" ||
			body.Data["trip_id"] != tripID.String() {
			t.Errorf("request body = %+v", body)
		}
		requests <- body.RequestID
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)
	gateway := newTestGateway(t, server.URL, time.Second)
	var consumer positions.PushGateway = gateway
	for range 2 {
		if err := consumer.RequestPosition(t.Context(), tripID, driverID); err != nil {
			t.Fatalf("RequestPosition() error = %v", err)
		}
	}
	first, second := <-requests, <-requests
	if first == second {
		t.Errorf("requests share request_id %q", first)
	}
}

func TestRejectPushStatusWithoutRedirect(t *testing.T) {
	for _, status := range []int{
		http.StatusOK, http.StatusTemporaryRedirect, http.StatusBadRequest, http.StatusTooManyRequests, http.StatusServiceUnavailable,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/redirected" {
					t.Error("followed redirect")
					w.WriteHeader(http.StatusAccepted)
					return
				}
				w.Header().Set("Location", "/redirected")
				w.WriteHeader(status)
			}))
			t.Cleanup(server.Close)
			gateway := newTestGateway(t, server.URL, time.Second)
			err := gateway.RequestPosition(t.Context(), uuid.New(), uuid.New())
			var statusErr *StatusError
			if !errors.As(err, &statusErr) || statusErr.StatusCode != status {
				t.Errorf("RequestPosition() error = %v, want StatusError for %d", err, status)
			}
		})
	}
}

func TestPushRequestCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	gateway := newTestGateway(t, server.URL, 5*time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- gateway.RequestPosition(ctx, uuid.New(), uuid.New()) }()

	select {
	case <-started:
	case err := <-result:
		t.Fatalf("request ended before cancellation: %v", err)
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Errorf("RequestPosition() error = %v, want canceled", err)
	}
}

func TestPushClientTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) { <-release }))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	gateway := newTestGateway(t, server.URL, 50*time.Millisecond)
	if err := gateway.RequestPosition(t.Context(), uuid.New(), uuid.New()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("RequestPosition() error = %v, want deadline exceeded", err)
	}
}

func TestPushClosesResponseBody(t *testing.T) {
	for _, status := range []int{http.StatusAccepted, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			gateway := newTestGateway(t, "http://push.example.test", time.Second)
			body := &trackedBody{Reader: strings.NewReader("body")}
			gateway.client.Transport = roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: status, Body: body}, nil
			})
			err := gateway.RequestPosition(t.Context(), uuid.New(), uuid.New())
			if (err == nil) != (status == http.StatusAccepted) || !body.closed {
				t.Errorf("RequestPosition() error = %v, body closed = %t", err, body.closed)
			}
		})
	}
}

func TestPushSpanPropagatesWorkerTrace(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	propagated := make(chan trace.SpanContext, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		propagated <- trace.SpanContextFromContext(ctx)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)
	gateway := newTestGateway(t, server.URL, time.Second)
	ctx, worker := provider.Tracer("test").Start(t.Context(), "positions.request")
	defer worker.End()
	if err := gateway.RequestPosition(ctx, uuid.New(), uuid.New()); err != nil {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != "push.request_position" {
		t.Fatalf("recorded spans = %v, want Push client span", spans)
	}
	client := spans[0]
	remote := <-propagated
	if client.SpanKind() != trace.SpanKindClient || !client.Parent().Equal(worker.SpanContext()) ||
		!remote.IsRemote() || remote.TraceID() != client.SpanContext().TraceID() || remote.SpanID() != client.SpanContext().SpanID() {
		t.Errorf("Push span parent = %v, propagated = %v", client.Parent(), remote)
	}
}

type trackedBody struct {
	io.Reader
	closed bool
}

func (b *trackedBody) Close() error {
	b.closed = true
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newTestGateway(t *testing.T, address string, timeout time.Duration) *Gateway {
	t.Helper()
	base, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	gateway := New(*base, timeout)
	t.Cleanup(gateway.CloseIdleConnections)
	return gateway
}
