// Package gate keeps all other work away from the database while a backup is put back, and says at a
// stop when no work uses it any more.
package gate

import (
	"context"
	"errors"
	"sync"
)

var (
	// ErrClosed reports a gate that somebody else has closed.
	ErrClosed = errors.New("the gate is already closed")
	// ErrBusy reports that a holder did not leave in time.
	ErrBusy = errors.New("something is still running")
)

// Gate is held by every request and background job that reads or writes the database. It is closed by
// a put back, which replaces what the database holds, and by a stop of the server, before the database
// closes. It holds for this server only. A nil Gate is always open.
type Gate struct {
	mu     sync.Mutex
	held   int
	closed bool
	idle   chan struct{} // closed by the last holder that leaves while a close waits
}

// Enter holds the gate until leave is called. While the gate is closed it holds nothing and answers
// false.
func (g *Gate) Enter() (leave func(), ok bool) {
	if g == nil {
		return func() {}, true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return func() {}, false
	}
	g.held++
	return sync.OnceFunc(g.leave), true
}

func (g *Gate) leave() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.held--
	if g.held == 0 && g.idle != nil {
		close(g.idle)
		g.idle = nil
	}
}

// Close lets nobody new in and waits until every holder has left; open lets them in again. When ctx
// ends first, the gate is open again and the error is ErrBusy.
func (g *Gate) Close(ctx context.Context) (open func(), err error) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, ErrClosed
	}
	g.closed = true
	idle := make(chan struct{})
	if g.held == 0 {
		close(idle)
	} else {
		g.idle = idle
	}
	g.mu.Unlock()

	open = func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.closed, g.idle = false, nil
	}
	select {
	case <-idle:
		return open, nil
	case <-ctx.Done():
		select { // both can be ready: a gate that nobody holds is not busy
		case <-idle:
			return open, nil
		default:
		}
		open()
		return nil, ErrBusy
	}
}
