//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test

package positioncreate

import (
	"context"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

type usecase interface {
	Execute(ctx context.Context, position trip.Position) (trip.Position, error)
}
