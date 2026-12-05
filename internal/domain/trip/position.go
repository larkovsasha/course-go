package trip

import (
	"time"

	"github.com/google/uuid"
)

type Position struct {
	ID         int64
	TripID     uuid.UUID
	Latitude   float64
	Longitude  float64
	RecordedAt time.Time
}

type PositionFilter struct {
	From  *time.Time
	To    *time.Time
	Limit uint64
}

type StaleTrip struct {
	TripID      uuid.UUID
	DriverID    uuid.UUID
	FreshnessAt time.Time
}

type StaleTripCursor struct {
	Cutoff      time.Time
	FreshnessAt time.Time
	TripID      uuid.UUID
}

type StaleTripPage struct {
	Trips []StaleTrip
	Next  *StaleTripCursor
}
