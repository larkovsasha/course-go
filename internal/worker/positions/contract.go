//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package positions

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

type PushGateway interface {
	RequestPosition(ctx context.Context, tripID, driverID uuid.UUID) error
}

type staleTrips interface {
	FindStaleTrips(ctx context.Context, staleAfter time.Duration, batchSize int, cursor *trip.StaleTripCursor) (trip.StaleTripPage, error)
}

type metrics interface {
	StaleCheck(ctx context.Context, result string)
	ScanRowsRead(ctx context.Context, count int64)
	RequestFinished(ctx context.Context, result string, duration time.Duration)
	RequestDropped(ctx context.Context)
	RequestCancelled(ctx context.Context)
}

type ticker interface {
	Ticks() <-chan time.Time
	Stop()
}
