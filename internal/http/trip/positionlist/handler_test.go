package positionlist_test

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/larkovsasha/course-go/internal/domain/trip"
	api "github.com/larkovsasha/course-go/internal/generated"
	"github.com/larkovsasha/course-go/internal/http/trip/positionlist"
)

func TestListPositionsResponse(t *testing.T) {
	for _, test := range []struct {
		status int
		err    error
		code   string
	}{
		{status: http.StatusOK},
		{http.StatusNotFound, trip.ErrTripNotFound, "trip_not_found"},
		{http.StatusInternalServerError, errors.New("database failed"), "internal_error"},
	} {
		t.Run(http.StatusText(test.status), func(t *testing.T) {
			usecase := NewMockusecase(gomock.NewController(t))
			handler := positionlist.NewHandler(usecase, slog.New(slog.DiscardHandler))
			id := uuid.New()
			usecase.EXPECT().Execute(gomock.Any(), id, trip.PositionFilter{}).Return(nil, test.err)
			w := httptest.NewRecorder()
			handler.Handle(w, httptest.NewRequest(http.MethodGet, "/positions", nil), id)
			if w.Code != test.status {
				t.Fatalf("status = %d, want %d, response %s", w.Code, test.status, w.Body)
			}
			if test.err == nil {
				if w.Header().Get("Content-Type") != "application/json" || w.Body.String() != "{\"positions\":[]}\n" {
					t.Errorf("expected an empty positions array, got %q", w.Body.String())
				}
				return
			}
			var problem api.Problem
			if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
				t.Fatal(err)
			}
			if w.Header().Get("Content-Type") != "application/problem+json" || problem.Code != test.code {
				t.Errorf("expected problem %q, got %q", test.code, w.Body.String())
			}
		})
	}
}
