package push

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pushv1 "github.com/larkovsasha/course-go/internal/generated/push/v1"
)

func TestGRPCGatewayContractAndStatusCodes(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	stub := &pushStub{requests: make(chan *pushv1.SendPushRequest, 4), codes: make(chan codes.Code, 4)}
	pushv1.RegisterPushServiceServer(server, stub)
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-done; err != nil {
			t.Errorf("run Push Service stub: %v", err)
		}
	})
	gateway, err := NewGRPC(listener.Addr().String(), 2*time.Second, tracenoop.NewTracerProvider().Tracer("test"),
		metricnoop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gateway.Close() })
	tripID, driverID := uuid.New(), uuid.New()
	for _, code := range []codes.Code{codes.OK, codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted} {
		stub.codes <- code
		if err := gateway.RequestPosition(t.Context(), tripID, driverID); status.Code(err) != code {
			t.Fatalf("RequestPosition() error = %v, want %s", err, code)
		}
		request := <-stub.requests
		if _, err := uuid.Parse(request.GetRequestId()); err != nil || request.GetRecipientId() != driverID.String() ||
			request.GetKind() != pushv1.PushKind_PUSH_KIND_REQUEST_POSITION || request.GetData()["trip_id"] != tripID.String() {
			t.Errorf("SendPush() got %v", request)
		}
	}
}

type pushStub struct {
	pushv1.UnimplementedPushServiceServer
	requests chan *pushv1.SendPushRequest
	codes    chan codes.Code
}

func (s *pushStub) SendPush(_ context.Context, request *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	s.requests <- request
	code := <-s.codes
	if code != codes.OK {
		return nil, status.Error(code, "stub failure")
	}
	return &pushv1.SendPushResponse{}, nil
}
