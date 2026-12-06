package trip

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	domaintrip "github.com/larkovsasha/course-go/internal/domain/trip"
	tripv1 "github.com/larkovsasha/course-go/internal/generated/trip/v1"
	"github.com/larkovsasha/course-go/internal/stream/trippositions"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func TestWatchSendsPointsThenClosesOnFinish(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	hub := trippositions.New(2)
	defer hub.Close()
	id := uuid.New()
	result := make(chan error, 1)
	registered := make(chan struct{})
	points := make(chan *tripv1.Position, 2)
	get := NewMockgetTrip(gomock.NewController(t))
	get.EXPECT().Execute(ctx, id).DoAndReturn(func(context.Context, uuid.UUID) (domaintrip.Trip, error) {
		close(registered)
		return domaintrip.Trip{ID: id, Status: domaintrip.Active}, nil
	})
	svc := New(nil, get, nil, nil, nil, slog.New(slog.DiscardHandler), hub)
	stream := &testPositionStream{ctx: ctx, send: func(point *tripv1.Position) error { points <- point; return nil }}
	go func() {
		result <- svc.WatchTripPositions(&tripv1.WatchTripPositionsRequest{TripId: id.String()}, stream)
	}()
	select {
	case <-registered:
	case <-ctx.Done():
		t.Fatal("watch did not subscribe")
	}
	hub.Publish(domaintrip.Position{ID: 3, TripID: id})
	hub.Finish(id)
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("WatchTripPositions: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("watch did not finish")
	}
	select {
	case point := <-points:
		if point.GetTripId() != id.String() || point.GetId() != 3 {
			t.Errorf("point = %v", point)
		}
	default:
		t.Fatal("watch lost a buffered point on finish")
	}
}

func TestWatchStopsWhenSlowClientFillsBuffer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	hub := trippositions.New(1)
	defer hub.Close()
	id := uuid.New()
	result := make(chan error, 1)
	registered := make(chan struct{})
	sending := make(chan struct{})
	senderStopped := make(chan struct{})
	get := NewMockgetTrip(gomock.NewController(t))
	get.EXPECT().Execute(ctx, id).DoAndReturn(func(context.Context, uuid.UUID) (domaintrip.Trip, error) {
		close(registered)
		return domaintrip.Trip{ID: id, Status: domaintrip.Active}, nil
	})
	svc := New(nil, get, nil, nil, nil, slog.New(slog.DiscardHandler), hub)
	stream := &testPositionStream{ctx: ctx, send: func(*tripv1.Position) error {
		close(sending)
		<-ctx.Done()
		close(senderStopped)
		return ctx.Err()
	}}
	go func() {
		result <- svc.WatchTripPositions(&tripv1.WatchTripPositionsRequest{TripId: id.String()}, stream)
	}()
	select {
	case <-registered:
	case <-ctx.Done():
		t.Fatal("watch did not subscribe")
	}
	hub.Publish(domaintrip.Position{ID: 1, TripID: id})
	select {
	case <-sending:
	case <-ctx.Done():
		t.Fatal("watch did not start sending")
	}
	hub.Publish(domaintrip.Position{ID: 2, TripID: id})
	hub.Publish(domaintrip.Position{ID: 3, TripID: id})
	select {
	case err := <-result:
		if status.Code(err) != codes.ResourceExhausted {
			t.Fatalf("WatchTripPositions = %v, want RESOURCE_EXHAUSTED", err)
		}
	case <-ctx.Done():
		t.Fatal("a blocked Send kept the watch handler open")
	}
	cancel()
	<-senderStopped
}

type testPositionStream struct {
	grpc.ServerStream
	ctx  context.Context
	send func(*tripv1.Position) error
}

func (s *testPositionStream) Context() context.Context      { return s.ctx }
func (s *testPositionStream) Send(p *tripv1.Position) error { return s.send(p) }
func (*testPositionStream) SendHeader(metadata.MD) error    { return nil }
