package trip

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/larkovsasha/course-go/internal/infra/postgres"
)

type CommandInbox struct {
	pool    *pgxpool.Pool
	timeout time.Duration
}

func NewCommandInbox(pool *pgxpool.Pool, timeout time.Duration) *CommandInbox {
	return &CommandInbox{pool: pool, timeout: timeout}
}

func (r *CommandInbox) LockAndCheck(ctx context.Context, commandID uuid.UUID) (bool, error) {
	executor := postgres.GetExecutor(ctx, r.pool)
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	if _, err := executor.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))", commandID.String()); err != nil {
		return false, fmt.Errorf("lock trip command: %w", err)
	}
	// Read after taking the lock so this statement sees the previous transaction's commit.
	var seen bool
	if err := executor.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM processed_commands WHERE command_id = $1)", commandID).Scan(&seen); err != nil {
		return false, fmt.Errorf("check trip command inbox: %w", err)
	}
	return seen, nil
}

func (r *CommandInbox) MarkProcessed(ctx context.Context, commandID, tripID uuid.UUID) error {
	executor := postgres.GetExecutor(ctx, r.pool)
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	if _, err := executor.Exec(ctx, "INSERT INTO processed_commands (command_id, trip_id) VALUES ($1, $2)", commandID, tripID); err != nil {
		return fmt.Errorf("record processed trip command: %w", err)
	}
	return nil
}
