package tripcommands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
	"github.com/larkovsasha/course-go/internal/usecase/trip/create"
)

var ErrInvalidJSON = errors.New("invalid command JSON")

type createTrip interface {
	Execute(ctx context.Context, commandID uuid.UUID, input create.Input) (bool, error)
}

type Handler struct {
	create createTrip
}

func New(create createTrip) *Handler { return &Handler{create: create} }

type coordinates struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

type command struct {
	ID         uuid.UUID    `json:"command_id"`
	UserID     uuid.UUID    `json:"user_id"`
	DriverID   uuid.UUID    `json:"driver_id"`
	StartPoint *coordinates `json:"start_point"`
	EndPoint   *coordinates `json:"end_point"`
	Price      *int64       `json:"price"`
	IssuedAt   *time.Time   `json:"issued_at"`
}

func (h *Handler) Handle(ctx context.Context, value []byte) (bool, error) {
	var msg command
	if err := json.Unmarshal(value, &msg); err != nil {
		return false, ErrInvalidJSON
	}
	if err := msg.validate(); err != nil {
		return false, err
	}
	return h.create.Execute(ctx, msg.ID, create.Input{
		UserID: msg.UserID, DriverID: msg.DriverID, Price: *msg.Price,
		StartLatitude: *msg.StartPoint.Latitude, StartLongitude: *msg.StartPoint.Longitude,
		EndLatitude: *msg.EndPoint.Latitude, EndLongitude: *msg.EndPoint.Longitude,
	})
}

func (c command) validate() error {
	const required = "must be provided"
	for _, id := range []struct {
		name  string
		value uuid.UUID
	}{{"command_id", c.ID}, {"user_id", c.UserID}, {"driver_id", c.DriverID}} {
		if id.value == uuid.Nil {
			return trip.ValidationError{Field: id.name, Reason: "must be a non-zero UUID"}
		}
	}
	if c.IssuedAt == nil {
		return trip.ValidationError{Field: "issued_at", Reason: required}
	}
	if c.Price == nil {
		return trip.ValidationError{Field: "price", Reason: required}
	}
	if err := trip.ValidatePrice(*c.Price); err != nil {
		return err
	}
	for _, point := range []struct {
		name  string
		value *coordinates
	}{{"start_point", c.StartPoint}, {"end_point", c.EndPoint}} {
		if point.value == nil || point.value.Latitude == nil || point.value.Longitude == nil {
			return trip.ValidationError{Field: point.name, Reason: fmt.Sprintf("latitude and longitude %s", required)}
		}
		if err := trip.ValidateCoordinates(point.name, *point.value.Latitude, *point.value.Longitude); err != nil {
			return err
		}
	}
	return nil
}
