package grpcserver

import (
	"context"
	"log/slog"
	"net"
	"testing"
	"time"

	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	reflectionv1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	tripv1 "github.com/larkovsasha/course-go/internal/generated/trip/v1"
)

func TestServerHealthReflectionAndRecovery(t *testing.T) {
	server, err := New(tripService{}, slog.New(slog.DiscardHandler), tracenoop.NewTracerProvider().Tracer("test"),
		metricnoop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	listener := bufconn.Listen(1 << 20)
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-served; err != nil {
			t.Errorf("Serve() error = %v", err)
		}
	})
	conn, err := grpc.NewClient("passthrough:///trip-service", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	tripClient := tripv1.NewTripServiceClient(conn)
	_, err = tripClient.GetTrip(ctx, &tripv1.GetTripRequest{TripId: "panic"})
	if status.Code(err) != codes.Internal {
		t.Fatalf("GetTrip panic error = %v, want INTERNAL", err)
	}
	value, err := tripClient.GetTrip(ctx, &tripv1.GetTripRequest{TripId: "next"})
	if err != nil || value.GetId() != "next" {
		t.Fatalf("GetTrip after panic = %v, %v", value, err)
	}
	const service = "tripgo.trip.v1.TripService"
	health, err := healthv1.NewHealthClient(conn).Check(ctx, &healthv1.HealthCheckRequest{Service: service})
	if err != nil || health.GetStatus() != healthv1.HealthCheckResponse_SERVING {
		t.Fatalf("health Check() = %v, %v", health, err)
	}
	reflection, err := reflectionv1.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := reflection.Send(&reflectionv1.ServerReflectionRequest{
		MessageRequest: &reflectionv1.ServerReflectionRequest_ListServices{},
	}); err != nil {
		t.Fatal(err)
	}
	response, err := reflection.Recv()
	if err != nil {
		t.Fatal(err)
	}
	for _, listed := range response.GetListServicesResponse().GetService() {
		if listed.GetName() == service {
			return
		}
	}
	t.Errorf("reflection response %v is missing %s", response, service)
}

type tripService struct {
	tripv1.UnimplementedTripServiceServer
}

func (tripService) GetTrip(_ context.Context, req *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	if req.GetTripId() == "panic" {
		panic("trip lookup panicked")
	}
	return &tripv1.Trip{Id: req.GetTripId()}, nil
}
