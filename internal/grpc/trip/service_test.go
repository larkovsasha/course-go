package trip

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	domaintrip "github.com/larkovsasha/course-go/internal/domain/trip"
	tripv1 "github.com/larkovsasha/course-go/internal/generated/trip/v1"
	grpcserver "github.com/larkovsasha/course-go/internal/grpc"
	"github.com/larkovsasha/course-go/internal/usecase/trip/create"
)

func TestTripMethods(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	control := gomock.NewController(t)
	createTrip, getTrip, finishTrip := NewMockcreateTrip(control), NewMockgetTrip(control), NewMockfinishTrip(control)
	add, list := NewMockaddPosition(control), NewMocklistPositions(control)
	service := New(createTrip, getTrip, finishTrip, add, list, slog.New(slog.DiscardHandler), nil)
	client := newTripTestClient(t, service)
	tripID, userID, driverID := uuid.New(), uuid.New(), uuid.New()
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	value := domaintrip.Trip{ID: tripID, UserID: userID, DriverID: driverID, Status: domaintrip.Active, StartedAt: at}
	finished := value
	finished.Status, finished.FinishedAt = domaintrip.Completed, &at
	point := domaintrip.Position{TripID: tripID, RecordedAt: at}
	saved := point
	saved.ID = 10

	createTrip.EXPECT().Execute(gomock.Any(), create.Input{UserID: userID, DriverID: driverID}).Return(value, false, nil)
	getTrip.EXPECT().Execute(gomock.Any(), tripID).Return(value, nil)
	finishTrip.EXPECT().Execute(gomock.Any(), tripID).Return(finished, nil)
	add.EXPECT().Execute(gomock.Any(), point).Return(saved, nil)
	list.EXPECT().Execute(gomock.Any(), tripID, domaintrip.PositionFilter{From: &at, Limit: 1}).Return([]domaintrip.Position{saved}, nil)

	var zero float64
	var price int64
	coords := &tripv1.Coordinates{Latitude: &zero, Longitude: &zero}
	created, err := client.CreateTrip(ctx, &tripv1.CreateTripRequest{
		UserId: userID.String(), DriverId: driverID.String(), StartPoint: coords, EndPoint: coords, Price: &price,
	})
	if err != nil || created.GetId() != tripID.String() || created.GetStatus() != tripv1.TripStatus_TRIP_STATUS_ACTIVE {
		t.Fatalf("CreateTrip() = %v, %v", created, err)
	}
	got, err := client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: tripID.String()})
	if err != nil || got.GetUserId() != userID.String() || !got.GetStartedAt().AsTime().Equal(at) || got.GetFinishedAt() != nil {
		t.Fatalf("GetTrip() = %v, %v", got, err)
	}
	completed, err := client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: tripID.String()})
	if err != nil || completed.GetStatus() != tripv1.TripStatus_TRIP_STATUS_COMPLETED || !completed.GetFinishedAt().AsTime().Equal(at) {
		t.Fatalf("FinishTrip() = %v, %v", completed, err)
	}
	added, err := client.AddPosition(ctx, &tripv1.AddPositionRequest{
		TripId: tripID.String(), Coordinates: coords, RecordedAt: timestamppb.New(at),
	})
	if err != nil || added.GetId() != saved.ID || !added.GetRecordedAt().AsTime().Equal(at) {
		t.Fatalf("AddPosition() = %v, %v", added, err)
	}
	positions, err := client.ListPositions(ctx, &tripv1.ListPositionsRequest{
		TripId: tripID.String(), From: timestamppb.New(at), Limit: 1,
	})
	if err != nil || len(positions.GetPositions()) != 1 || positions.GetPositions()[0].GetId() != saved.ID {
		t.Fatalf("ListPositions() = %v, %v", positions, err)
	}
}

func TestRPCErrorCodes(t *testing.T) {
	control := gomock.NewController(t)
	createTrip, getTrip, finishTrip := NewMockcreateTrip(control), NewMockgetTrip(control), NewMockfinishTrip(control)
	add, list := NewMockaddPosition(control), NewMocklistPositions(control)
	service := New(createTrip, getTrip, finishTrip, add, list, slog.New(slog.DiscardHandler), nil)
	client := newTripTestClient(t, service)

	tripID, userID, driverID := uuid.New(), uuid.New(), uuid.New()
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var zero float64
	var price int64
	coords := &tripv1.Coordinates{Latitude: &zero, Longitude: &zero}

	type usecaseFailure struct {
		cause error
		code  codes.Code
	}
	notFound := usecaseFailure{domaintrip.ErrTripNotFound, codes.NotFound}
	completed := usecaseFailure{domaintrip.ErrTripCompleted, codes.FailedPrecondition}
	internal := usecaseFailure{errors.New("private database details"), codes.Internal}

	for _, method := range []struct {
		name        string
		callInvalid func(context.Context) error
		callFailing func(context.Context, error) error
		failures    []usecaseFailure
	}{
		{
			name: "CreateTrip",
			callInvalid: func(ctx context.Context) error {
				_, err := client.CreateTrip(ctx, &tripv1.CreateTripRequest{
					UserId: userID.String(), DriverId: driverID.String(), StartPoint: coords, EndPoint: coords,
				})
				return err
			},
			callFailing: func(ctx context.Context, cause error) error {
				createTrip.EXPECT().Execute(gomock.Any(), create.Input{UserID: userID, DriverID: driverID}).
					Return(domaintrip.Trip{}, false, cause)
				_, err := client.CreateTrip(ctx, &tripv1.CreateTripRequest{
					UserId: userID.String(), DriverId: driverID.String(), StartPoint: coords, EndPoint: coords, Price: &price,
				})
				return err
			},
			failures: []usecaseFailure{{domaintrip.ErrDriverBusy, codes.AlreadyExists}, internal},
		},
		{
			name: "GetTrip",
			callInvalid: func(ctx context.Context) error {
				_, err := client.GetTrip(ctx, &tripv1.GetTripRequest{})
				return err
			},
			callFailing: func(ctx context.Context, cause error) error {
				getTrip.EXPECT().Execute(gomock.Any(), tripID).Return(domaintrip.Trip{}, cause)
				_, err := client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: tripID.String()})
				return err
			},
			failures: []usecaseFailure{notFound, internal},
		},
		{
			name: "FinishTrip",
			callInvalid: func(ctx context.Context) error {
				_, err := client.FinishTrip(ctx, &tripv1.FinishTripRequest{})
				return err
			},
			callFailing: func(ctx context.Context, cause error) error {
				finishTrip.EXPECT().Execute(gomock.Any(), tripID).Return(domaintrip.Trip{}, cause)
				_, err := client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: tripID.String()})
				return err
			},
			failures: []usecaseFailure{notFound, completed, internal},
		},
		{
			name: "AddPosition",
			callInvalid: func(ctx context.Context) error {
				_, err := client.AddPosition(ctx, &tripv1.AddPositionRequest{TripId: tripID.String(), RecordedAt: timestamppb.New(at)})
				return err
			},
			callFailing: func(ctx context.Context, cause error) error {
				add.EXPECT().Execute(gomock.Any(), domaintrip.Position{TripID: tripID, RecordedAt: at}).
					Return(domaintrip.Position{}, cause)
				_, err := client.AddPosition(ctx, &tripv1.AddPositionRequest{
					TripId: tripID.String(), Coordinates: coords, RecordedAt: timestamppb.New(at),
				})
				return err
			},
			failures: []usecaseFailure{
				{domaintrip.ValidationError{Field: "coordinates.latitude", Reason: "must be between -90 and 90"}, codes.InvalidArgument},
				notFound, completed, internal,
			},
		},
		{
			name: "ListPositions",
			callInvalid: func(ctx context.Context) error {
				_, err := client.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: tripID.String(), Limit: -1})
				return err
			},
			callFailing: func(ctx context.Context, cause error) error {
				list.EXPECT().Execute(gomock.Any(), tripID, domaintrip.PositionFilter{}).Return(nil, cause)
				_, err := client.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: tripID.String()})
				return err
			},
			failures: []usecaseFailure{
				{domaintrip.ValidationError{Field: "from", Reason: "must not be after to"}, codes.InvalidArgument},
				notFound, internal,
			},
		},
	} {
		t.Run(method.name, func(t *testing.T) {
			t.Run("invalid request", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				if err := method.callInvalid(ctx); status.Code(err) != codes.InvalidArgument {
					t.Errorf("invalid request returned %v, want INVALID_ARGUMENT", err)
				}
			})
			for _, failure := range method.failures {
				t.Run(failure.code.String(), func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
					defer cancel()
					err := method.callFailing(ctx, fmt.Errorf("usecase: %w", failure.cause))
					if status.Code(err) != failure.code {
						t.Fatalf("RPC error = %v, want %s", err, failure.code)
					}
					if failure.code == codes.Internal && status.Convert(err).Message() != "internal error" {
						t.Errorf("internal error exposed details: %v", err)
					}
				})
			}
		})
	}
}

func newTripTestClient(t *testing.T, service *Service) tripv1.TripServiceClient {
	t.Helper()
	server, err := grpcserver.New(service, slog.New(slog.DiscardHandler), tracenoop.NewTracerProvider().Tracer("test"),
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
	return tripv1.NewTripServiceClient(conn)
}

func TestPositionTimestampValidation(t *testing.T) {
	service := New(nil, nil, nil, nil, nil, slog.New(slog.DiscardHandler), nil)
	var zero float64
	for _, stamp := range []*timestamppb.Timestamp{nil, {Nanos: -1}} {
		_, err := service.AddPosition(t.Context(), &tripv1.AddPositionRequest{
			TripId: uuid.NewString(), Coordinates: &tripv1.Coordinates{Latitude: &zero, Longitude: &zero}, RecordedAt: stamp,
		})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("AddPosition(%v) error = %v, want INVALID_ARGUMENT", stamp, err)
		}
	}
	var zeroTime time.Time
	if timestampToProto(nil) != nil || timestampToProto(&zeroTime) != nil {
		t.Error("absent or zero output timestamp must be omitted")
	}
}
