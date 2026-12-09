package create

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

type commandInbox interface {
	LockAndCheck(ctx context.Context, commandID uuid.UUID) (bool, error)
	MarkProcessed(ctx context.Context, commandID, tripID uuid.UUID) error
}

type Command struct {
	creator *Usecase
	inbox   commandInbox
}

func NewCommand(creator *Usecase, inbox commandInbox) *Command {
	return &Command{creator: creator, inbox: inbox}
}

func (c *Command) Execute(ctx context.Context, commandID uuid.UUID, input Input) (bool, error) {
	var value trip.Trip
	var duplicate bool
	err := c.creator.txManager.Do(ctx, func(txCtx context.Context) error {
		seen, err := c.inbox.LockAndCheck(txCtx, commandID)
		if err != nil || seen {
			duplicate = seen
			return err
		}
		value = buildTrip(input, time.Now())
		if err := c.creator.storeTrip(txCtx, value); err != nil {
			return err
		}
		return c.inbox.MarkProcessed(txCtx, commandID, value.ID)
	})
	if err != nil {
		return false, fmt.Errorf("create trip from command: %w", err)
	}
	if !duplicate {
		c.creator.recordCreated(ctx, value)
	}
	return duplicate, nil
}
