package positionlist

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

type Usecase struct {
	repository positionRepository
}

func New(repository positionRepository) *Usecase {
	return &Usecase{repository: repository}
}

func (u *Usecase) Execute(ctx context.Context, id uuid.UUID, filter trip.PositionFilter) ([]trip.Position, error) {
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		return nil, trip.ValidationError{Field: "from", Reason: "must not be after to"}
	}
	if _, err := u.repository.GetByID(ctx, id); err != nil {
		return nil, fmt.Errorf("find trip for positions: %w", err)
	}
	return u.repository.ListPositions(ctx, id, filter)
}
