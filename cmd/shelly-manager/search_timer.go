package main

import (
	"time"

	"github.com/ginsys/shelly-manager/internal/config"
)

// searchLook is how often the server looks whether a search of its own is due.
const searchLook = 30 * time.Second

// joinLook is how often the server looks for devices that wait to be configured.
const joinLook = 5 * time.Second

// searchStopWait is how long a stop waits for a look in progress: one that hangs on the database
// must not hold the stop of the server.
var searchStopWait = 5 * time.Second

// startSearchTimer is startTimer for the searches of the server itself. It builds nothing and returns nil
// where discovery.automatic is false.
func startSearchTimer(cfg *config.Config, interval time.Duration, look func()) (stop func()) {
	if cfg == nil || !cfg.Discovery.Automatic {
		return nil
	}
	return startTimer(interval, look)
}

// startTimer calls look every interval until the returned stop is called, which waits for a call in
// progress, at most searchStopWait.
func startTimer(interval time.Duration, look func()) (stop func()) {
	done, ended := make(chan struct{}), make(chan struct{})
	ticker := time.NewTicker(interval)
	go func() {
		defer close(ended)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				look()
			}
		}
	}()
	return func() {
		close(done)
		select {
		case <-ended:
		case <-time.After(searchStopWait):
		}
	}
}
