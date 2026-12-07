//go:build integration

package trip_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	metricnoop "go.opentelemetry.io/otel/metric/noop"

	"github.com/larkovsasha/course-go/internal/infra/postgres/transaction"
	"github.com/larkovsasha/course-go/internal/infra/telemetry"
	triprepository "github.com/larkovsasha/course-go/internal/repository/trip"
	"github.com/larkovsasha/course-go/internal/usecase/trip/create"
)

func TestCommandInboxRollsBackAndSerializesDuplicates(t *testing.T) {
	ctx := t.Context()
	pool := newTestPool(t)
	repo := triprepository.NewRepository(pool, testQueryTimeout)
	history := triprepository.NewHistoryRepository(pool, testQueryTimeout)
	manager := transaction.NewManager(pool, testQueryTimeout)
	metrics, err := telemetry.NewTripMetrics(metricnoop.NewMeterProvider(), repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metrics.Close() })
	inbox := triprepository.NewCommandInbox(pool, testQueryTimeout)
	creator := create.New(repo, history, nil, manager, metrics, slog.New(slog.DiscardHandler), time.Hour)
	commandID, driverID := uuid.New(), uuid.New()
	input := create.Input{UserID: uuid.New(), DriverID: driverID}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), testQueryTimeout)
		defer cancel()
		if _, err := pool.Exec(cleanup, "DELETE FROM trips WHERE driver_id = $1", driverID); err != nil {
			t.Errorf("delete test command trip: %v", err)
		}
	})
	writeFailure := errors.New("test inbox write failed")
	if duplicate, err := create.NewCommand(creator, failingInbox{inbox, writeFailure}).Execute(ctx, commandID, input); duplicate || !errors.Is(err, writeFailure) {
		t.Fatalf("failed inbox execution = %t, %v", duplicate, err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM trips WHERE driver_id = $1", driverID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("trip count after rollback = %d, %v", count, err)
	}

	const attempts = 4
	results := make(chan bool, attempts)
	failures := make(chan error, attempts)
	start := make(chan struct{})
	var workers sync.WaitGroup
	command := create.NewCommand(creator, inbox)
	for range attempts {
		workers.Go(func() {
			<-start
			duplicate, err := command.Execute(ctx, commandID, input)
			results <- duplicate
			failures <- err
		})
	}
	close(start)
	workers.Wait()
	var duplicates int
	for range attempts {
		if err := <-failures; err != nil {
			t.Fatalf("concurrent command failed: %v", err)
		}
		if <-results {
			duplicates++
		}
	}
	if duplicates != attempts-1 {
		t.Fatalf("duplicate results = %d, want %d", duplicates, attempts-1)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM processed_commands AS c
		JOIN trips AS t ON t.id = c.trip_id
		JOIN trip_status_history AS h ON h.trip_id = t.id
		WHERE c.command_id = $1 AND t.driver_id = $2 AND h.to_status = 'active'`, commandID, driverID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("committed inbox, trip and history rows = %d, %v", count, err)
	}
}

type failingInbox struct {
	*triprepository.CommandInbox
	err error
}

func (i failingInbox) MarkProcessed(context.Context, uuid.UUID, uuid.UUID) error { return i.err }
