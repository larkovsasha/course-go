package trippositions

import (
	"context"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

type positionCreator interface {
	Execute(context.Context, trip.Position) (trip.Position, error)
}

type tripFinisher interface {
	Execute(context.Context, uuid.UUID) (trip.Trip, error)
}

type PositionCreator struct {
	creator positionCreator
	hub     *Hub
}

type TripFinisher struct {
	finisher tripFinisher
	hub      *Hub
}

func (h *Hub) ObservePositions(creator positionCreator) *PositionCreator {
	return &PositionCreator{creator: creator, hub: h}
}

func (h *Hub) ObserveFinishes(finisher tripFinisher) *TripFinisher {
	return &TripFinisher{finisher: finisher, hub: h}
}

func (o *PositionCreator) Execute(ctx context.Context, point trip.Position) (trip.Position, error) {
	saved, err := o.creator.Execute(ctx, point)
	if err == nil {
		o.hub.Publish(saved)
	}
	return saved, err
}

func (o *TripFinisher) Execute(ctx context.Context, id uuid.UUID) (trip.Trip, error) {
	finished, err := o.finisher.Execute(ctx, id)
	if err == nil {
		o.hub.Finish(id)
	}
	return finished, err
}
