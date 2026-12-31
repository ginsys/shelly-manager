package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/api"
	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/gate"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// shutdownTimeout bounds how long a stop waits for requests in flight: longer than the longest of them.
const shutdownTimeout = api.LongestRequestDeadline + 30*time.Second

// finishBackground waits until by for the work that still holds the database, such as a send or a
// search that no request waits for, or a put back whose request was answered. It closes the gate to
// new work; at by the gate opens again and what still runs is cut off. The database is closed after it
// (ginsys/shelly-manager#1244).
func finishBackground(work *gate.Gate, by time.Time, logger *logging.Logger) {
	ctx, cancel := context.WithDeadline(context.Background(), by)
	defer cancel()
	_, err := work.Close(ctx)
	// A put back has the gate closed already, and opens it when it ends.
	for errors.Is(err, gate.ErrClosed) && ctx.Err() == nil {
		time.Sleep(100 * time.Millisecond)
		_, err = work.Close(ctx)
	}
	if err == nil {
		return // never opened again
	}
	message := "Stopped waiting for the background work: what still runs is cut off"
	if errors.Is(err, gate.ErrClosed) {
		message = "A backup is still being put back: the database closes under it"
	}
	logger.WithFields(map[string]any{"component": "server"}).Warn(message)
}

// startScheduler starts the drift scheduler when drift.scheduler_enabled is set, and builds nothing
// when it is not: the scheduler reads devices on a timer, so an operator turns it on.
func startScheduler(ctx context.Context, cfg *config.Config, db *gorm.DB, svc *configuration.Service, logger *logging.Logger) (*configuration.Scheduler, error) {
	if cfg == nil || !cfg.Drift.SchedulerEnabled {
		return nil, nil
	}
	scheduler := configuration.NewScheduler(db, svc, logger)
	if err := scheduler.Start(ctx); err != nil {
		return nil, err
	}
	return scheduler, nil
}

// serve runs server, and more beside it, until one ends or ctx ends. The end of one closes the others: no
// server runs on with one of its ports. When ctx ends every listener closes at once and the requests in
// flight get the timeout to finish. stop (the scheduler: the run in flight stops between devices, waiting at
// most configuration.DriftStopWait for a device read already started) runs beside that, and serve waits for
// both. Only the scheduler's wait fits Kubernetes' default 30 second grace period; a request may take longer.
// A server closed by that shutdown is a clean end, not a failure.
func serve(ctx context.Context, server *http.Server, stop func(), timeout time.Duration, more ...*http.Server) error {
	servers := append([]*http.Server{server}, more...)
	failed := make(chan error, len(servers))
	for _, s := range servers {
		useTLS := s.TLSConfig != nil // read here: serving may set TLSConfig for HTTP/2
		go func() {
			if useTLS {
				failed <- s.ListenAndServeTLS("", "") // the files are TLSConfig's business
				return
			}
			failed <- s.ListenAndServe()
		}()
	}

	select {
	case err := <-failed:
		// No server runs on beside one that ended. A lone server is left as it is: its bind can be tried again.
		if len(more) > 0 {
			for _, s := range servers {
				_ = s.Close()
			}
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stop()
	}()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// Side by side, so that every listener closes at once and each request has the whole timeout.
	shut := make(chan error, len(servers))
	for _, s := range servers {
		go func() { shut <- s.Shutdown(shutdownCtx) }()
	}
	var err error
	for range servers {
		err = errors.Join(err, <-shut)
	}
	// ListenAndServe returns http.ErrServerClosed once Shutdown has begun; anything else is its own failure.
	for range servers {
		if serveErr := <-failed; err == nil && !errors.Is(serveErr, http.ErrServerClosed) {
			err = serveErr
		}
	}
	<-stopped
	return err
}
