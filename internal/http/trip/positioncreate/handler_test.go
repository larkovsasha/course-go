package positioncreate_test

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/larkovsasha/course-go/internal/domain/trip"
	api "github.com/larkovsasha/course-go/internal/generated"
	"github.com/larkovsasha/course-go/internal/http/trip/positioncreate"
)

const requestBody = `{"coordinates":{"latitude":0,"longitude":0},"recorded_at":"2026-11-26T00:00:00Z"}`

func TestCreatePositionResponse(t *testing.T) {
	for _, test := range []struct {
		status int
		err    error
		code   string
	}{
		{status: http.StatusCreated},
		{http.StatusBadRequest, trip.ValidationError{Field: "recorded_at"}, "invalid_request"},
		{http.StatusNotFound, trip.ErrTripNotFound, "trip_not_found"},
		{http.StatusConflict, trip.ErrTripCompleted, "trip_completed"},
		{http.StatusInternalServerError, errors.New("database failed"), "internal_error"},
	} {
		t.Run(http.StatusText(test.status), func(t *testing.T) {
			usecase := NewMockusecase(gomock.NewController(t))
			handler := positioncreate.NewHandler(usecase, slog.New(slog.DiscardHandler))
			id := uuid.New()
			position := trip.Position{TripID: id, RecordedAt: time.Date(2026, time.November, 26, 0, 0, 0, 0, time.UTC)}
			saved := position
			saved.ID = 17
			usecase.EXPECT().Execute(gomock.Any(), position).Return(saved, test.err)
			w := httptest.NewRecorder()
			handler.Handle(w, httptest.NewRequest(http.MethodPost, "/positions", strings.NewReader(requestBody)), id)
			if w.Code != test.status {
				t.Fatalf("status = %d, want %d, response %s", w.Code, test.status, w.Body)
			}
			if test.err != nil {
				assertProblem(t, w, test.code)
				return
			}
			if got := w.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q", got)
			}
			var result api.TripPosition
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Id != saved.ID || result.TripId != id || !result.RecordedAt.Equal(position.RecordedAt) ||
				result.Coordinates.Latitude != 0 || result.Coordinates.Longitude != 0 {
				t.Errorf("position = %+v", result)
			}
		})
	}
}

func TestRejectInvalidPositionBody(t *testing.T) {
	for _, test := range []struct{ name, body string }{
		{"malformed", `{"coordinates":`},
		{"second value", requestBody + `{}`},
		{"extra field", `{"extra":0}`},
		{"extra nested field", `{"coordinates":{"altitude":5}}`},
		{"missing coordinates", `{"recorded_at":"2026-11-26T00:00:00Z"}`},
		{"null coordinates", `{"coordinates":null}`},
		{"missing latitude", `{"coordinates":{"longitude":0}}`},
		{"null longitude", `{"coordinates":{"latitude":0,"longitude":null}}`},
		{"missing recorded_at", `{"coordinates":{"latitude":0,"longitude":0}}`},
		{"invalid recorded_at", `{"coordinates":{"latitude":0,"longitude":0},"recorded_at":"yesterday"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			usecase := NewMockusecase(gomock.NewController(t))
			handler := positioncreate.NewHandler(usecase, slog.New(slog.DiscardHandler))
			w := httptest.NewRecorder()
			handler.Handle(w, httptest.NewRequest(http.MethodPost, "/positions", strings.NewReader(test.body)), uuid.New())
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", w.Code)
			}
			assertProblem(t, w, "invalid_request")
		})
	}
}

func assertProblem(t *testing.T, w *httptest.ResponseRecorder, code string) {
	t.Helper()
	if got := w.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Errorf("Content-Type = %q", got)
	}
	var problem api.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Code != code || int(problem.Status) != w.Code {
		t.Errorf("problem = %+v, want code %q and status %d", problem, code, w.Code)
	}
}
