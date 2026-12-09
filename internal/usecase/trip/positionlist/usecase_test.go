package positionlist_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/larkovsasha/course-go/internal/domain/trip"
	"github.com/larkovsasha/course-go/internal/usecase/trip/positionlist"
)

func TestListPositionsForCompletedTrip(t *testing.T) {
	repository := NewMockpositionRepository(gomock.NewController(t))
	id := uuid.New()
	ctx := t.Context()
	position := trip.Position{ID: 49, TripID: id}
	gomock.InOrder(
		repository.EXPECT().GetByID(ctx, id).Return(trip.Trip{ID: id, Status: trip.Completed}, nil),
		repository.EXPECT().ListPositions(ctx, id, trip.PositionFilter{}).Return([]trip.Position{position}, nil),
	)
	result, err := positionlist.New(repository).Execute(ctx, id, trip.PositionFilter{})
	if err != nil || len(result) != 1 || result[0] != position {
		t.Fatalf("Execute() = (%+v, %v)", result, err)
	}
}

func TestListPositionsForMissingTrip(t *testing.T) {
	repository := NewMockpositionRepository(gomock.NewController(t))
	id := uuid.New()
	repository.EXPECT().GetByID(t.Context(), id).Return(trip.Trip{}, trip.ErrTripNotFound)
	_, err := positionlist.New(repository).Execute(t.Context(), id, trip.PositionFilter{})
	if !errors.Is(err, trip.ErrTripNotFound) {
		t.Errorf("Execute() error = %v, want trip not found", err)
	}
}
