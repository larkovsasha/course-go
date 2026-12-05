package positionlist

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
	api "github.com/larkovsasha/course-go/internal/generated"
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
	positions, err := h.usecase.Execute(r.Context(), id, trip.PositionFilter{})
	if err != nil {
		domainerror.Write(r.Context(), w, err, r.URL.Path, h.logger)
		return
	}

	response := api.TripPositionsResponse{Positions: make([]api.TripPosition, len(positions))}
	for i, position := range positions {
		response.Positions[i] = triphttp.PositionToAPI(position)
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		h.logger.ErrorContext(r.Context(), "write list positions response", "error", err)
	}
}
