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

func (u *Usecase) Execute(ctx context.Context, id uuid.UUID) ([]trip.Position, error) {
	if _, err := u.repository.GetByID(ctx, id); err != nil {
		return nil, fmt.Errorf("find trip for positions: %w", err)
	}
	return u.repository.ListPositions(ctx, id)
}
