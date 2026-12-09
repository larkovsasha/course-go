package trip

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domaintrip "github.com/larkovsasha/course-go/internal/domain/trip"
	tripv1 "github.com/larkovsasha/course-go/internal/generated/trip/v1"
	"github.com/larkovsasha/course-go/internal/stream/trippositions"
)

type Service struct {
	tripv1.UnimplementedTripServiceServer
	create createTrip
	get    getTrip
	finish finishTrip
	add    addPosition
	list   listPositions
	logger *slog.Logger
	watch  *trippositions.Hub
}

func New(create createTrip, get getTrip, finish finishTrip, add addPosition, list listPositions, logger *slog.Logger, watch *trippositions.Hub) *Service {
	return &Service{create: create, get: get, finish: finish, add: add, list: list, logger: logger, watch: watch}
}

func (s *Service) CreateTrip(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	input, err := createInput(req)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	value, _, err := s.create.Execute(ctx, input)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return tripToProto(value), nil
}

func (s *Service) GetTrip(ctx context.Context, req *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	id, err := parseID("trip_id", req.GetTripId())
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	value, err := s.get.Execute(ctx, id)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return tripToProto(value), nil
}

func (s *Service) FinishTrip(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	id, err := parseID("trip_id", req.GetTripId())
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	value, err := s.finish.Execute(ctx, id)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return tripToProto(value), nil
}

func (s *Service) AddPosition(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	input, err := positionInput(req)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	value, err := s.add.Execute(ctx, input)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return positionToProto(value), nil
}

func (s *Service) ListPositions(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	id, err := parseID("trip_id", req.GetTripId())
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	filter, err := positionFilter(req)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	values, err := s.list.Execute(ctx, id, filter)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	positions := make([]*tripv1.Position, len(values))
	for i, value := range values {
		positions[i] = positionToProto(value)
	}
	return &tripv1.ListPositionsResponse{Positions: positions}, nil
}

func (s *Service) rpcError(ctx context.Context, err error) error {
	var validation domaintrip.ValidationError
	switch {
	case errors.As(err, &validation):
		return status.Error(codes.InvalidArgument, validation.Error())
	case errors.Is(err, domaintrip.ErrTripNotFound):
		return status.Error(codes.NotFound, "trip not found")
	case errors.Is(err, domaintrip.ErrTripCompleted):
		return status.Error(codes.FailedPrecondition, "trip completed")
	case errors.Is(err, domaintrip.ErrDriverBusy):
		return status.Error(codes.AlreadyExists, "driver is busy")
	default:
		s.logger.ErrorContext(ctx, "gRPC trip request failed", "error", err)
		return status.Error(codes.Internal, "internal error")
	}
}
