package positioncreate

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

type Usecase struct {
	repository positionRepository
	txManager  txManager
	pending    pendingRequests
	metrics    positionMetrics
	now        func() time.Time
}

func New(
	repository positionRepository,
	txManager txManager,
	pending pendingRequests,
	metrics positionMetrics,
	now func() time.Time,
) *Usecase {
	return &Usecase{repository: repository, txManager: txManager, pending: pending, metrics: metrics, now: now}
}

func (u *Usecase) Execute(ctx context.Context, position trip.Position) (trip.Position, error) {
	if err := validate(position, u.now()); err != nil {
		return trip.Position{}, err
	}

	var saved trip.Position
	err := u.txManager.Do(ctx, func(txCtx context.Context) error {
		if err := u.repository.AdvanceLastPosition(txCtx, position.TripID, position.RecordedAt); err != nil {
			return fmt.Errorf("update trip position time: %w", err)
		}
		var err error
		saved, err = u.repository.InsertPosition(txCtx, position)
		return err
	})
	if err != nil {
		return trip.Position{}, fmt.Errorf("save trip position: %w", err)
	}

	if u.pending != nil {
		u.pending.Cancel(ctx, position.TripID)
	}
	u.metrics.PositionSaved(ctx)
	return saved, nil
}

func validate(position trip.Position, now time.Time) error {
	if math.IsNaN(position.Latitude) || position.Latitude < -90 || position.Latitude > 90 {
		return trip.ValidationError{Field: "coordinates.latitude", Reason: "must be between -90 and 90"}
	}
	if math.IsNaN(position.Longitude) || position.Longitude < -180 || position.Longitude > 180 {
		return trip.ValidationError{Field: "coordinates.longitude", Reason: "must be between -180 and 180"}
	}
	if position.RecordedAt.After(now.Add(time.Minute)) {
		return trip.ValidationError{Field: "recorded_at", Reason: "must be at most one minute in the future"}
	}
	return nil
}
