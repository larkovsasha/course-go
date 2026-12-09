package trip

import (
	domaintrip "github.com/larkovsasha/course-go/internal/domain/trip"
	api "github.com/larkovsasha/course-go/internal/generated"
)

func ToAPI(value domaintrip.Trip) api.Trip {
	return api.Trip{
		Id:       value.ID,
		UserId:   value.UserID,
		DriverId: value.DriverID,
		StartPoint: api.Coordinates{
			Latitude:  value.StartLatitude,
			Longitude: value.StartLongitude,
		},
		EndPoint: api.Coordinates{
			Latitude:  value.EndLatitude,
			Longitude: value.EndLongitude,
		},
		Price:          value.Price,
		Status:         api.TripStatus(value.Status),
		StartedAt:      value.StartedAt,
		FinishedAt:     value.FinishedAt,
		LastPositionAt: value.LastPositionAt,
	}
}

func PositionToAPI(value domaintrip.Position) api.TripPosition {
	return api.TripPosition{
		Id:         value.ID,
		TripId:     value.TripID,
		RecordedAt: value.RecordedAt,
		Coordinates: api.Coordinates{
			Latitude:  value.Latitude,
			Longitude: value.Longitude,
		},
	}
}
