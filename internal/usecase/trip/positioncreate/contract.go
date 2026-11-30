//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test

package positioncreate

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

type positionRepository interface {
	AdvanceLastPosition(ctx context.Context, id uuid.UUID, recordedAt time.Time) error
	InsertPosition(ctx context.Context, position trip.Position) (trip.Position, error)
}

type txManager interface {
	Do(ctx context.Context, callback func(context.Context) error) error
}

type pendingRequests interface {
	Cancel(ctx context.Context, tripID uuid.UUID)
}

type positionMetrics interface {
	PositionSaved(ctx context.Context)
}
