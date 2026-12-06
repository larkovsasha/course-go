package trip

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	domaintrip "github.com/larkovsasha/course-go/internal/domain/trip"
	tripv1 "github.com/larkovsasha/course-go/internal/generated/trip/v1"
	"github.com/larkovsasha/course-go/internal/stream/trippositions"
)

func (s *Service) WatchTripPositions(req *tripv1.WatchTripPositionsRequest, stream tripv1.TripService_WatchTripPositionsServer) error {
	ctx := stream.Context()
	id, err := parseID("trip_id", req.GetTripId())
	if err != nil {
		return s.rpcError(ctx, err)
	}
	// Subscribe before reading the trip so a concurrent finish cannot leave the stream open.
	subscription := s.watch.Subscribe(id)
	defer s.watch.Unsubscribe(subscription)
	value, err := s.get.Execute(ctx, id)
	if err != nil {
		return s.rpcError(ctx, err)
	}
	if value.Status == domaintrip.Completed {
		return nil
	}
	if err := stream.SendHeader(metadata.MD{}); err != nil {
		return err
	}
	sent := make(chan error, 1)
	go func() { sent <- sendPositions(stream, subscription) }()
	select {
	case err := <-sent:
		return err
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	case <-subscription.Done():
		if err := watchError(subscription.Err()); err != nil {
			// Returning a status closes the transport stream and unblocks a pending Send.
			return err
		}
		return drainPositions(ctx, sent)
	}
}

func sendPositions(stream tripv1.TripService_WatchTripPositionsServer, subscription *trippositions.Subscription) error {
	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case point, ok := <-subscription.Points():
			if !ok {
				return watchError(subscription.Err())
			}
			select {
			case <-subscription.Done():
				if err := watchError(subscription.Err()); err != nil {
					return err
				}
			default:
			}
			if err := stream.Send(positionToProto(point)); err != nil {
				return err
			}
		}
	}
}

func watchError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, trippositions.ErrSlowSubscriber) {
		return status.Error(codes.ResourceExhausted, err.Error())
	}
	return status.Error(codes.Unavailable, err.Error())
}

func drainPositions(ctx context.Context, sent <-chan error) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	select {
	case err := <-sent:
		return err
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}
