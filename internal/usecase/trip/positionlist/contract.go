//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test

package positionlist

import (
	"context"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

type positionRepository interface {
	GetByID(ctx context.Context, id uuid.UUID) (trip.Trip, error)
	ListPositions(ctx context.Context, id uuid.UUID, filter trip.PositionFilter) ([]trip.Position, error)
}
