package trip

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	domaintrip "github.com/larkovsasha/course-go/internal/domain/trip"
	tripv1 "github.com/larkovsasha/course-go/internal/generated/trip/v1"
	"github.com/larkovsasha/course-go/internal/usecase/trip/create"
)

const required = "must be provided"

func createInput(req *tripv1.CreateTripRequest) (create.Input, error) {
	userID, err := parseID("user_id", req.GetUserId())
	if err != nil {
		return create.Input{}, err
	}
	driverID, err := parseID("driver_id", req.GetDriverId())
	if err != nil {
		return create.Input{}, err
	}
	if req.Price == nil {
		return create.Input{}, domaintrip.ValidationError{Field: "price", Reason: required}
	}
	if err := domaintrip.ValidatePrice(*req.Price); err != nil {
		return create.Input{}, err
	}
	start := req.GetStartPoint()
	if err := requireCoordinates("start_point", start); err != nil {
		return create.Input{}, err
	}
	if err := domaintrip.ValidateCoordinates("start_point", start.GetLatitude(), start.GetLongitude()); err != nil {
		return create.Input{}, err
	}
	end := req.GetEndPoint()
	if err := requireCoordinates("end_point", end); err != nil {
		return create.Input{}, err
	}
	if err := domaintrip.ValidateCoordinates("end_point", end.GetLatitude(), end.GetLongitude()); err != nil {
		return create.Input{}, err
	}
	return create.Input{
		UserID:         userID,
		DriverID:       driverID,
		StartLatitude:  start.GetLatitude(),
		StartLongitude: start.GetLongitude(),
		EndLatitude:    end.GetLatitude(),
		EndLongitude:   end.GetLongitude(),
		Price:          req.GetPrice(),
	}, nil
}

func positionInput(req *tripv1.AddPositionRequest) (domaintrip.Position, error) {
	id, err := parseID("trip_id", req.GetTripId())
	if err != nil {
		return domaintrip.Position{}, err
	}
	coordinates := req.GetCoordinates()
	if err := requireCoordinates("coordinates", coordinates); err != nil {
		return domaintrip.Position{}, err
	}
	recordedAt, err := parseTimestamp("recorded_at", req.GetRecordedAt())
	if err != nil {
		return domaintrip.Position{}, err
	}
	if recordedAt == nil {
		return domaintrip.Position{}, domaintrip.ValidationError{Field: "recorded_at", Reason: required}
	}
	return domaintrip.Position{
		TripID: id, Latitude: coordinates.GetLatitude(), Longitude: coordinates.GetLongitude(), RecordedAt: *recordedAt,
	}, nil
}

func positionFilter(req *tripv1.ListPositionsRequest) (domaintrip.PositionFilter, error) {
	from, err := parseTimestamp("from", req.GetFrom())
	if err != nil {
		return domaintrip.PositionFilter{}, err
	}
	to, err := parseTimestamp("to", req.GetTo())
	if err != nil {
		return domaintrip.PositionFilter{}, err
	}
	limit := req.GetLimit()
	if limit < 0 {
		return domaintrip.PositionFilter{}, domaintrip.ValidationError{Field: "limit", Reason: "must be greater than or equal to 0"}
	}
	return domaintrip.PositionFilter{From: from, To: to, Limit: uint64(limit)}, nil
}

func parseID(field, text string) (uuid.UUID, error) {
	id, err := uuid.Parse(text)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, domaintrip.ValidationError{Field: field, Reason: "must be a non-zero UUID"}
	}
	return id, nil
}

func requireCoordinates(field string, value *tripv1.Coordinates) error {
	switch {
	case value == nil:
		return domaintrip.ValidationError{Field: field, Reason: required}
	case value.Latitude == nil:
		return domaintrip.ValidationError{Field: field + ".latitude", Reason: required}
	case value.Longitude == nil:
		return domaintrip.ValidationError{Field: field + ".longitude", Reason: required}
	default:
		return nil
	}
}

func parseTimestamp(field string, value *timestamppb.Timestamp) (*time.Time, error) {
	if value == nil {
		return nil, nil
	}
	if err := value.CheckValid(); err != nil {
		return nil, domaintrip.ValidationError{Field: field, Reason: "must be a valid timestamp"}
	}
	result := value.AsTime()
	return &result, nil
}

func timestampToProto(value *time.Time) *timestamppb.Timestamp {
	if value == nil || value.IsZero() {
		return nil
	}
	return timestamppb.New(*value)
}

func tripToProto(value domaintrip.Trip) *tripv1.Trip {
	status := tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED
	switch value.Status {
	case domaintrip.Active:
		status = tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case domaintrip.Completed:
		status = tripv1.TripStatus_TRIP_STATUS_COMPLETED
	}
	return &tripv1.Trip{
		Id:             value.ID.String(),
		UserId:         value.UserID.String(),
		DriverId:       value.DriverID.String(),
		StartPoint:     &tripv1.Coordinates{Latitude: &value.StartLatitude, Longitude: &value.StartLongitude},
		EndPoint:       &tripv1.Coordinates{Latitude: &value.EndLatitude, Longitude: &value.EndLongitude},
		Price:          value.Price,
		Status:         status,
		StartedAt:      timestampToProto(&value.StartedAt),
		FinishedAt:     timestampToProto(value.FinishedAt),
		LastPositionAt: timestampToProto(value.LastPositionAt),
	}
}

func positionToProto(value domaintrip.Position) *tripv1.Position {
	return &tripv1.Position{
		Id:          value.ID,
		TripId:      value.TripID.String(),
		Coordinates: &tripv1.Coordinates{Latitude: &value.Latitude, Longitude: &value.Longitude},
		RecordedAt:  timestampToProto(&value.RecordedAt),
	}
}
