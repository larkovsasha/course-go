package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func TestShutdownDrainsHTTPBeforeStoppingScanner(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	requestStarted := make(chan struct{})
	requestFinished := make(chan struct{})
	releaseHTTP := make(chan struct{})
	allowDrain := make(chan struct{})
	scannerStopped := make(chan struct{})
	workersStopped := make(chan struct{})
	cleanupStopped := make(chan struct{})
	resourcesClosed := make(chan struct{})
	shutdownStarted := make(chan struct{})

	app := &Container{
		server: &http.Server{
			ReadHeaderTimeout: time.Second,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(requestStarted)
				defer close(requestFinished)
				select {
				case <-releaseHTTP:
					w.WriteHeader(http.StatusNoContent)
				case <-r.Context().Done():
					t.Error("HTTP request interrupted before deadline")
				}
			}),
		},
		runCleanup: func(ctx context.Context) {
			<-ctx.Done()
			close(cleanupStopped)
		},
		runPositions: func(scanCtx, workerCtx context.Context) {
			<-scanCtx.Done()
			assertClosed(t, requestFinished, "HTTP handler")
			close(scannerStopped)
			select {
			case <-allowDrain:
			case <-workerCtx.Done():
				t.Error("workers interrupted before draining")
			}
			close(workersStopped)
		},
		closeResources: func(ctx context.Context) {
			assertClosed(t, workersStopped, "workers")
			assertClosed(t, cleanupStopped, "cleanup")
			if ctx.Err() != nil {
				t.Error("expected time left to close resources")
			}
			close(resourcesClosed)
		},
		logger:          slog.New(slog.DiscardHandler),
		shutdownTimeout: 2 * time.Second,
	}
	app.server.RegisterOnShutdown(func() { close(shutdownStarted) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- app.run(ctx, func() error { return app.server.Serve(listener) }) }()
	client := &http.Client{Timeout: 3 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	response := make(chan error, 1)
	go func() {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+listener.Addr().String(), nil)
		if err != nil {
			response <- err
			return
		}
		resp, err := client.Do(req)
		if err == nil {
			err = resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent {
				err = fmt.Errorf("HTTP status = %d, want 204", resp.StatusCode)
			}
		}
		response <- err
	}()
	await(t, requestStarted)
	cancel()
	await(t, shutdownStarted)
	close(releaseHTTP)
	await(t, scannerStopped)
	close(allowDrain)
	if err := await(t, response); err != nil {
		t.Error(err)
	}
	if err := await(t, result); err != nil {
		t.Error(err)
	}
	assertClosed(t, resourcesClosed, "resources")
}

func TestShutdownForcesWorkerAtDeadline(t *testing.T) {
	started := make(chan struct{})
	forceStopped := make(chan struct{})
	resume := make(chan struct{})
	cleaned := make(chan struct{})
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(resume) }) })
	app := &Container{
		server:     &http.Server{Addr: "127.0.0.1:0", ReadHeaderTimeout: time.Second},
		runCleanup: func(ctx context.Context) { <-ctx.Done() },
		runPositions: func(scanCtx, workerCtx context.Context) {
			close(started)
			<-scanCtx.Done()
			<-workerCtx.Done()
			close(forceStopped)
			<-resume
		},
		closeResources:  func(context.Context) { close(cleaned) },
		logger:          slog.New(slog.DiscardHandler),
		shutdownTimeout: 35 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- app.Run(ctx) }()
	await(t, started)
	cancel()
	if err := await(t, result); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run() error = %v, want shutdown deadline exceeded", err)
	}
	await(t, forceStopped)
	release.Do(func() { close(resume) })
	await(t, cleaned)
}

func TestStartupErrorStopsBackgroundWork(t *testing.T) {
	cleaned := make(chan struct{})
	app := &Container{
		server:     &http.Server{ReadHeaderTimeout: time.Second},
		runCleanup: func(ctx context.Context) { <-ctx.Done() },
		runPositions: func(scanCtx, _ context.Context) {
			<-scanCtx.Done()
		},
		closeResources:  func(context.Context) { close(cleaned) },
		logger:          slog.New(slog.DiscardHandler),
		shutdownTimeout: time.Second,
	}
	wantErr := errors.New("address occupied")
	if err := app.run(t.Context(), func() error { return wantErr }); !errors.Is(err, wantErr) {
		t.Errorf("Run() error = %v, want %v", err, wantErr)
	}
	assertClosed(t, cleaned, "resources")
}

func assertClosed(t *testing.T, done <-chan struct{}, stage string) {
	t.Helper()
	select {
	case <-done:
	default:
		t.Errorf("%s still running", stage)
	}
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for shutdown event")
		var zero T
		return zero
	}
}
