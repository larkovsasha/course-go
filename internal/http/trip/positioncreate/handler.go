package positioncreate

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
	"github.com/larkovsasha/course-go/internal/http/domainerror"
	triphttp "github.com/larkovsasha/course-go/internal/http/trip"
)

type Handler struct {
	usecase usecase
	logger  *slog.Logger
}

func NewHandler(usecase usecase, logger *slog.Logger) *Handler {
	return &Handler{usecase: usecase, logger: logger}
}

func (h *Handler) Handle(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	position, err := decode(r.Body, id)
	if err != nil {
		domainerror.Write(r.Context(), w, err, r.URL.Path, h.logger)
		return
	}

	result, err := h.usecase.Execute(r.Context(), position)
	if err != nil {
		domainerror.Write(r.Context(), w, err, r.URL.Path, h.logger)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(triphttp.PositionToAPI(result)); err != nil {
		h.logger.ErrorContext(r.Context(), "write create position response", "error", err)
	}
}

func decode(body io.Reader, id uuid.UUID) (trip.Position, error) {
	var input struct {
		Coordinates *struct {
			Latitude  *float64 `json:"latitude"`
			Longitude *float64 `json:"longitude"`
		} `json:"coordinates"`
		RecordedAt *time.Time `json:"recorded_at"`
	}
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return trip.Position{}, trip.ValidationError{Reason: "request body contains invalid JSON or recorded_at"}
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return trip.Position{}, trip.ValidationError{Reason: "request body must contain exactly one JSON object"}
	}

	const required = "must not be null"
	switch {
	case input.Coordinates == nil:
		return trip.Position{}, trip.ValidationError{Field: "coordinates", Reason: required}
	case input.Coordinates.Latitude == nil:
		return trip.Position{}, trip.ValidationError{Field: "coordinates.latitude", Reason: required}
	case input.Coordinates.Longitude == nil:
		return trip.Position{}, trip.ValidationError{Field: "coordinates.longitude", Reason: required}
	case input.RecordedAt == nil:
		return trip.Position{}, trip.ValidationError{Field: "recorded_at", Reason: required}
	}

	return trip.Position{
		TripID:     id,
		Latitude:   *input.Coordinates.Latitude,
		Longitude:  *input.Coordinates.Longitude,
		RecordedAt: *input.RecordedAt,
	}, nil
}
