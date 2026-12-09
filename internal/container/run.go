package container

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
)

func (c *Container) Run(ctx context.Context) error {
	return c.run(ctx, c.server.ListenAndServe)
}

func (c *Container) run(ctx context.Context, serve func() error) error {
	appCtx := context.WithoutCancel(ctx)
	httpCtx, stopHTTP := context.WithCancel(appCtx)
	defer stopHTTP()
	backgroundCtx, stopBackground := context.WithCancel(appCtx)
	defer stopBackground()
	workerCtx, stopWorkers := context.WithCancel(appCtx)
	defer stopWorkers()
	c.server.BaseContext = func(_ net.Listener) context.Context { return httpCtx }

	var background sync.WaitGroup
	background.Go(func() { c.runPositions(backgroundCtx, workerCtx) })
	background.Go(func() { c.runCleanup(backgroundCtx) })

	serverStopped := make(chan struct{})
	var serverErr error
	go func() {
		defer close(serverStopped)
		c.logger.InfoContext(appCtx, "service started", "address", c.server.Addr)
		if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr = fmt.Errorf("run HTTP server: %w", err)
		}
	}()

	select {
	case <-ctx.Done():
	case <-serverStopped:
	}

	shutdownCtx, finishShutdown := context.WithTimeout(appCtx, c.shutdownTimeout)
	defer finishShutdown()
	stopped := make(chan error, 1)
	go func() {
		shutdownErr := c.server.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			stopHTTP()
			shutdownErr = errors.Join(shutdownErr, c.server.Close())
		}
		stopBackground()
		background.Wait()
		<-serverStopped
		c.closeResources(shutdownCtx)
		stopped <- errors.Join(serverErr, shutdownErr)
	}()

	select {
	case err := <-stopped:
		if shutdownCtx.Err() == nil {
			c.logger.InfoContext(appCtx, "service stopped")
			return err
		}
	case <-shutdownCtx.Done():
	}
	c.logger.WarnContext(appCtx, "service shutdown deadline exceeded", "timeout", c.shutdownTimeout)
	return fmt.Errorf("shutdown service: %w", shutdownCtx.Err())
}
