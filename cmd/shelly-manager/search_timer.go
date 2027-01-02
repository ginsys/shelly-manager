package main

import (
	"time"

	"github.com/ginsys/shelly-manager/internal/config"
)

// searchLook is how often the server looks whether a search of its own is due.
const searchLook = 30 * time.Second

// joinLook is how often the server looks for devices that wait to be configured, and for a log level
// set on the Admin page of another server. The Log card of the page names these 5 seconds.
var joinLook = 5 * time.Second

// searchStopWait is how long a stop waits for a look in progress: one that hangs on the database
// must not hold the stop of the server.
var searchStopWait = 5 * time.Second

// joiner looks for the devices that joined; the API handler is one.
type joiner interface {
	SettleSessions()
	LookForJoined()
	ApplyLogLevel()
}

// startJoins settles the sessions before the server listens, so that no poll or late report gives a task that
// was silent while the server was off a new time, and then starts the looks.
func startJoins(h joiner) (stop func()) {
	h.SettleSessions()
	return startTimer(joinLook, func() {
		h.ApplyLogLevel()
		h.LookForJoined()
	})
}

// waitLook is how often the server tries the devices that are waited for.
const waitLook = time.Second

// waiter waits for devices that sleep; the API handler is one.
type waiter interface {
	LookForWaits()
	StopWaits()
}

// startWaits starts the looks at the waiting devices. The stop also gives up the waits that no job
// runs for.
func startWaits(h waiter) (stop func()) {
	looks := startTimer(waitLook, h.LookForWaits)
	return func() {
		looks()
		h.StopWaits()
	}
}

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
