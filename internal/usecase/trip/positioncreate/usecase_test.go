package positioncreate_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/larkovsasha/course-go/internal/domain/trip"
	"github.com/larkovsasha/course-go/internal/usecase/trip/positioncreate"
)

func TestSavePositionAfterCommit(t *testing.T) {
	for _, test := range []struct {
		name      string
		latitude  float64
		longitude float64
		insertErr error
		commitErr error
	}{
		{name: "success", latitude: -90, longitude: 180},
		{name: "north and west bounds", latitude: 90, longitude: -180},
		{name: "insert fails", insertErr: errors.New("insert failed")},
		{name: "commit fails", commitErr: errors.New("commit failed")},
	} {
		t.Run(test.name, func(t *testing.T) {
			control := gomock.NewController(t)
			repository := NewMockpositionRepository(control)
			manager := NewMocktxManager(control)
			pending := NewMockpendingRequests(control)
			metrics := NewMockpositionMetrics(control)
			ctx := t.Context()
			txCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			now := time.Date(2026, time.November, 26, 0, 0, 0, 0, time.UTC)
			position := trip.Position{
				TripID: uuid.New(), RecordedAt: now.Add(time.Minute), Latitude: test.latitude, Longitude: test.longitude,
			}
			saved := position
			saved.ID = 42
			gomock.InOrder(
				repository.EXPECT().AdvanceLastPosition(txCtx, position.TripID, position.RecordedAt),
				repository.EXPECT().InsertPosition(txCtx, position).Return(saved, test.insertErr),
			)
			committed := false
			manager.EXPECT().Do(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx func(context.Context) error) error {
				if err := tx(txCtx); err != nil {
					return err
				}
				committed = test.commitErr == nil
				return test.commitErr
			})
			wantErr := test.insertErr
			if wantErr == nil {
				wantErr = test.commitErr
			}
			if wantErr == nil {
				gomock.InOrder(
					pending.EXPECT().Cancel(ctx, position.TripID).Do(func(context.Context, uuid.UUID) {
						if !committed {
							t.Error("cancel called before commit")
						}
					}),
					metrics.EXPECT().PositionSaved(ctx),
				)
			} else {
				saved = trip.Position{}
			}
			usecase := positioncreate.New(repository, manager, pending, metrics, func() time.Time { return now })
			result, err := usecase.Execute(ctx, position)
			if result != saved || !errors.Is(err, wantErr) {
				t.Fatalf("Execute() = (%+v, %v), want (%+v, %v)", result, err, saved, wantErr)
			}
		})
	}
}

func TestRejectInvalidPosition(t *testing.T) {
	now := time.Date(2026, time.November, 26, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		field    string
		position trip.Position
	}{
		{"coordinates.latitude", trip.Position{Latitude: 90.1}},
		{"coordinates.longitude", trip.Position{Longitude: -180.1}},
		{"recorded_at", trip.Position{RecordedAt: now.Add(time.Minute + time.Nanosecond)}},
	} {
		t.Run(test.field, func(t *testing.T) {
			control := gomock.NewController(t)
			usecase := positioncreate.New(
				NewMockpositionRepository(control), NewMocktxManager(control), nil, NewMockpositionMetrics(control),
				func() time.Time { return now },
			)
			var validation trip.ValidationError
			_, err := usecase.Execute(t.Context(), test.position)
			if !errors.As(err, &validation) || validation.Field != test.field {
				t.Errorf("Execute() error = %v, want validation error for %s", err, test.field)
			}
		})
	}
}
