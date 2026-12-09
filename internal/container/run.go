package container

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"

	"google.golang.org/grpc"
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
	var grpcListener net.Listener
	if c.grpcServer != nil {
		var err error
		grpcListener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", c.grpcAddr)
		if err != nil {
			cleanupCtx, cancel := context.WithTimeout(appCtx, c.shutdownTimeout)
			defer cancel()
			c.closeResources(cleanupCtx)
			return fmt.Errorf("listen for gRPC: %w", err)
		}
	}

	var background sync.WaitGroup
	background.Go(func() { c.runPositions(backgroundCtx, workerCtx) })
	background.Go(func() { c.runCleanup(backgroundCtx) })
	if c.runCommands != nil {
		background.Go(func() { c.runCommands(backgroundCtx, workerCtx) })
	}

	serverStopped := make(chan struct{}, 2)
	var servers sync.WaitGroup
	var httpErr, grpcErr error
	servers.Go(func() {
		defer func() { serverStopped <- struct{}{} }()
		c.logger.InfoContext(appCtx, "HTTP server started", "address", c.server.Addr)
		if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			httpErr = fmt.Errorf("run HTTP server: %w", err)
		}
	})
	if grpcListener != nil {
		servers.Go(func() {
			defer func() { serverStopped <- struct{}{} }()
			c.logger.InfoContext(appCtx, "gRPC server started", "address", grpcListener.Addr().String())
			if err := c.grpcServer.Serve(grpcListener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
				grpcErr = fmt.Errorf("run gRPC server: %w", err)
			}
		})
	}

	select {
	case <-ctx.Done():
	case <-serverStopped:
	}

	shutdownCtx, finishShutdown := context.WithTimeout(appCtx, c.shutdownTimeout)
	defer finishShutdown()
	stopped := make(chan error, 1)
	go func() {
		var grpcShutdown sync.WaitGroup
		if c.stopStreams != nil {
			c.stopStreams()
		}
		if c.grpcServer != nil {
			grpcShutdown.Go(func() { stopGRPC(shutdownCtx, c.grpcServer) })
		}
		shutdownErr := c.server.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			stopHTTP()
			shutdownErr = errors.Join(shutdownErr, c.server.Close())
		}
		grpcShutdown.Wait()
		stopBackground()
		background.Wait()
		servers.Wait()
		c.closeResources(shutdownCtx)
		stopped <- errors.Join(httpErr, grpcErr, shutdownErr)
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

func stopGRPC(ctx context.Context, server *grpc.Server) {
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		server.GracefulStop()
	}()
	select {
	case <-drained:
	case <-ctx.Done():
		server.Stop()
		<-drained
	}
}
