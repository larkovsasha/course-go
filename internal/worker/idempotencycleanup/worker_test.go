package idempotencycleanup_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/larkovsasha/course-go/internal/worker/idempotencycleanup"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func TestCleanupStopsWithContext(t *testing.T) {
	repository := NewMockrepository(gomock.NewController(t))
	started, done := make(chan struct{}), make(chan struct{})
	repository.EXPECT().DeleteExpired(gomock.Any()).DoAndReturn(func(ctx context.Context) (int64, error) {
		close(started)
		<-ctx.Done()
		return 0, ctx.Err()
	})
	worker := idempotencycleanup.New(repository, time.Hour, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		defer close(done)
		worker.Run(ctx)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not stop")
	}
}
