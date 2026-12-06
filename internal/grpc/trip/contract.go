//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package trip

import (
	"context"

	"github.com/google/uuid"

	domaintrip "github.com/larkovsasha/course-go/internal/domain/trip"
	"github.com/larkovsasha/course-go/internal/usecase/trip/create"
)

type createTrip interface {
	Execute(context.Context, create.Input) (domaintrip.Trip, bool, error)
}

type getTrip interface {
	Execute(context.Context, uuid.UUID) (domaintrip.Trip, error)
}

type finishTrip interface {
	Execute(context.Context, uuid.UUID) (domaintrip.Trip, error)
}

type addPosition interface {
	Execute(context.Context, domaintrip.Position) (domaintrip.Position, error)
}

type listPositions interface {
	Execute(context.Context, uuid.UUID, domaintrip.PositionFilter) ([]domaintrip.Position, error)
}
