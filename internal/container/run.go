package container

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
)

func (c *Container) Run(ctx context.Context) error {
	background := context.WithoutCancel(ctx)
	intakeCtx, stopIntake := context.WithCancel(background)
	defer stopIntake()
	workCtx, stopWork := context.WithCancel(background)
	defer stopWork()

	var workers sync.WaitGroup
	workers.Go(func() { c.tripCache.Run(intakeCtx) })
	workers.Go(func() { c.positions.Run(intakeCtx, workCtx) })
	workers.Go(func() { c.consumer.Run(intakeCtx, workCtx) })

	httpDone := make(chan error, 1)
	grpcDone := make(chan error, 1)
	go func() { httpDone <- c.server.Run() }()
	go func() { grpcDone <- c.grpcServer.Run(ctx) }()
	c.logger.InfoContext(ctx, "service started")

	var runErr error
	select {
	case runErr = <-httpDone:
		httpDone = nil
	case runErr = <-grpcDone:
		grpcDone = nil
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(background, c.shutdownTimeout)
	defer cancel()
	c.logger.InfoContext(shutdownCtx, "service stopping")
	stopOnDeadline := context.AfterFunc(shutdownCtx, stopWork)
	defer stopOnDeadline()

	c.feed.Close()
	stopped := make(chan error, 1)
	go func() { stopped <- c.stopServers(shutdownCtx) }()
	stopIntake()
	workers.Wait()

	stopErr := <-stopped
	runErr = errors.Join(serveError(runErr), waitServer(shutdownCtx, httpDone), waitServer(shutdownCtx, grpcDone))
	closeErr := c.Close(shutdownCtx)
	if err := errors.Join(runErr, stopErr, shutdownCtx.Err(), closeErr); err != nil {
		return fmt.Errorf("stop service: %w", err)
	}
	c.logger.InfoContext(shutdownCtx, "service stopped")
	return nil
}

func (c *Container) stopServers(ctx context.Context) error {
	grpcStopped := make(chan error, 1)
	go func() { grpcStopped <- c.grpcServer.Stop(ctx) }()
	httpErr := c.server.Stop(ctx)
	if httpErr != nil {
		httpErr = errors.Join(httpErr, c.server.Close())
	}
	return errors.Join(httpErr, <-grpcStopped)
}

func waitServer(ctx context.Context, done <-chan error) error {
	if done == nil {
		return nil
	}
	select {
	case err := <-done:
		return serveError(err)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func serveError(err error) error {
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
