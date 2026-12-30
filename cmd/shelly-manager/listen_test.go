package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/prometheus/procfs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A port that freeAddr gave is free only until another program takes it, and that program would answer the
// test's requests. So no test connects before the server process itself holds the listening socket.

var (
	errTaken = errors.New("is held by another program, not by the server under test")
	errEnded = errors.New("ended before it listened")
)

// process is a started command that is waited for once.
type process struct {
	cmd    *exec.Cmd
	output *lockedBuffer // nil when the test reads the output itself
	done   chan struct{}
	err    error // the exit, readable once done is closed
}

// startProcess starts cmd, and kills it when the test ends.
func startProcess(t *testing.T, cmd *exec.Cmd, output *lockedBuffer) *process {
	t.Helper()
	require.NoError(t, cmd.Start())
	p := &process{cmd: cmd, output: output, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-p.done
		if t.Failed() && p.output != nil {
			t.Logf("server output:\n%s", p.output.String())
		}
	})
	return p
}

// listens waits until the process holds the listening socket on addr.
func (p *process) listens(addr string, within time.Duration) error {
	err := listens(p.cmd.Process.Pid, addr, p.done, within)
	if errors.Is(err, errEnded) {
		err = fmt.Errorf("%v: %w", p.err, err)
	}
	if err != nil && p.output != nil {
		err = fmt.Errorf("%w\nserver output:\n%s", err, p.output.String())
	}
	return err
}

func (p *process) waitListens(t *testing.T, addr string, within time.Duration) {
	t.Helper()
	if err := p.listens(addr, within); err != nil {
		t.Fatal(err)
	}
}

// waitForOwnListener is waitListens for a server that runs inside the test.
func waitForOwnListener(t *testing.T, addr string, within time.Duration) {
	t.Helper()
	if err := listens(os.Getpid(), addr, nil, within); err != nil {
		t.Fatal(err)
	}
}

// listens waits until pid holds the listening socket on addr. ended is closed when that process has ended,
// and is nil for the test's own. Another program's listener does not end the wait by itself: one on every
// IPv6 address can leave 127.0.0.1 free, and only the server's own bind shows it. The failure names it.
func listens(pid int, addr string, ended <-chan struct{}, within time.Duration) error {
	deadline := time.Now().Add(within)
	for {
		own, err := ownsListener(pid, addr)
		if own {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.Join(fmt.Errorf("the server (pid %d) does not listen on %s after %s", pid, addr, within), err)
		}
		select {
		case <-ended:
			_, err = ownsListener(pid, addr) // read again: the process is gone, so a listener is another's
			return errors.Join(fmt.Errorf("the server (pid %d) %w on %s", pid, errEnded, addr), err)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// ownsListener reports whether pid holds the socket that a connection to addr, a port of 127.0.0.1, reaches:
// one that listens there or on every address. errTaken says another program holds it. Outside Linux nothing
// here says whose a socket is, and an accepted connection has to do.
func ownsListener(pid int, addr string) (bool, error) {
	if runtime.GOOS != "linux" {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			return false, err
		}
		return true, conn.Close()
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false, err
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return false, err
	}
	fs, err := procfs.NewDefaultFS()
	if err != nil {
		return false, err
	}
	v4, err := fs.NetTCP() //nolint:staticcheck // its replacement, netlink, is not in go.mod
	if err != nil {
		return false, err
	}
	// A Linux without IPv6 has no such table.
	v6, err := fs.NetTCP6() //nolint:staticcheck // as above
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	// A process that has ended holds nothing.
	var held []string
	if proc, err := fs.Proc(pid); err == nil {
		held, err = proc.FileDescriptorTargets()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("read the sockets of pid %d: %w", pid, err)
		}
	}
	const listening = 0x0a
	taken := false
	for _, s := range append(v4, v6...) {
		if s.St != listening || s.LocalPort != number ||
			!s.LocalAddr.IsUnspecified() && !s.LocalAddr.Equal(net.IPv4(127, 0, 0, 1)) {
			continue
		}
		if slices.Contains(held, fmt.Sprintf("socket:[%d]", s.Inode)) {
			return true, nil
		}
		taken = true
	}
	if taken {
		return false, fmt.Errorf("%s %w", addr, errTaken)
	}
	return false, nil
}

// A program that takes the port between freeAddr and the server's start never passes for the server, and
// gets no connection.
func TestServerListens_APortAnotherProgramHolds(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("whose socket it is, is read from Linux")
	}
	binary := buildTestBinary(t)
	const key = "made-up-admin-key-4d2a"

	for name, host := range map[string]string{"on the same address": "127.0.0.1", "on every address": ""} {
		t.Run(name, func(t *testing.T) {
			addr := freeAddr(t)
			standIn, err := net.Listen("tcp", net.JoinHostPort(host, portOf(t, addr)))
			require.NoError(t, err)
			defer func() { _ = standIn.Close() }()

			cmd, output := serverCommand(t, binary, addr, "security:\n  admin_api_key: "+key+"\n")
			err = startProcess(t, cmd, output).listens(addr, 30*time.Second)

			require.ErrorIs(t, err, errTaken)
			assert.ErrorIs(t, err, errEnded)
			assert.Contains(t, err.Error(), addr)
			assert.Contains(t, err.Error(), "server output:")
			assert.NotContains(t, err.Error(), key)
			require.NoError(t, standIn.(*net.TCPListener).SetDeadline(time.Now().Add(100*time.Millisecond)))
			_, err = standIn.Accept()
			assert.ErrorIs(t, err, os.ErrDeadlineExceeded, "the other program got a connection")
		})
	}
}

// A listener on every IPv6 address only leaves 127.0.0.1 to the server.
func TestServerListens_ANeighbourOnIPv6Only(t *testing.T) {
	addr := freeAddr(t)
	neighbour, err := net.Listen("tcp6", net.JoinHostPort("::", portOf(t, addr)))
	if err != nil {
		t.Skipf("no IPv6 here: %v", err)
	}
	defer func() { _ = neighbour.Close() }()

	cmd, output := serverCommand(t, buildTestBinary(t), addr, "")
	require.NoError(t, startProcess(t, cmd, output).listens(addr, 30*time.Second))
}

// A server that ends before it listens ends the wait, with its exit and its output.
func TestServerListens_AServerThatEnds(t *testing.T) {
	addr := freeAddr(t)
	cmd, output := serverCommand(t, buildTestBinary(t), addr, "")
	cmd.Env = append(cmd.Env, "SHELLY_SERVER_TLS_CERT_FILE=/nonexistent/tls.crt")

	err := startProcess(t, cmd, output).listens(addr, 30*time.Second)

	require.ErrorIs(t, err, errEnded)
	assert.Contains(t, err.Error(), "exit status 1")
	assert.Contains(t, err.Error(), "server.tls.key_file is not set")
}
