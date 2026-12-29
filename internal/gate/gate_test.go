package gate

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGate(t *testing.T) {
	var g Gate
	leave, ok := g.Enter()
	require.True(t, ok)

	// Something that holds the gate keeps it from closing, and it is open again afterwards.
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := g.Close(short)
	require.ErrorIs(t, err, ErrBusy)
	other, ok := g.Enter()
	require.True(t, ok, "a close that gave up leaves the gate open")
	other()

	closed := make(chan func())
	go func() {
		open, closeErr := g.Close(context.Background())
		assert.NoError(t, closeErr)
		closed <- open
	}()
	require.Eventually(t, func() bool {
		late, in := g.Enter()
		late()
		return !in
	}, time.Second, time.Millisecond, "nobody new gets in while a close waits")
	select {
	case <-closed:
		t.Fatal("the gate closed while something held it")
	case <-time.After(20 * time.Millisecond):
	}
	leave()
	leave() // a second call changes nothing
	open := <-closed

	_, err = g.Close(context.Background())
	assert.ErrorIs(t, err, ErrClosed)
	_, ok = g.Enter()
	assert.False(t, ok)
	open()
	_, ok = g.Enter()
	assert.True(t, ok)
}

func TestGate_NilIsOpen(t *testing.T) {
	var g *Gate
	leave, ok := g.Enter()
	assert.True(t, ok)
	leave()
}
