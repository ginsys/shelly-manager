package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/api"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// freeAddr is a loopback address nothing listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return addr
}

// waitForListener waits until addr accepts (want true) or refuses (want false) a connection.
func waitForListener(t *testing.T, addr string, want bool, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = conn.Close()
		}
		if (err == nil) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after %s the listener at %s still does not have accepting=%t (%v)", within, addr, want, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type serverProcess struct {
	cmd    *exec.Cmd
	addr   string
	output *lockedBuffer
	done   chan struct{}
	err    error // the exit, readable once done is closed
}

// serverCommand is the built binary's server command on a loopback port with a temporary database, and
// nothing that reaches a network: no discovery, no multicast, none of the caller's SHELLY_ variables.
// extra is appended to the config file.
func serverCommand(t *testing.T, binary, addr, extra string) (*exec.Cmd, *lockedBuffer) {
	t.Helper()
	dir := testutil.TempDir(t)
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("address: %v", err)
	}
	config := "server:\n  host: 127.0.0.1\n  port: " + port + "\n" +
		"logging:\n  level: info\n  format: text\n  output: stderr\n" +
		"database:\n  path: " + strconv.Quote(filepath.Join(dir, "server.db")) + "\n" +
		"discovery:\n  enable_mdns: false\n  networks: []\n" +
		extra
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cmd := exec.Command(binary, "--config", path, "server")
	cmd.Dir = dir
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "SHELLY_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, noSearchByItself)
	output := &lockedBuffer{}
	cmd.Stdout = output
	cmd.Stderr = output
	return cmd, output
}

// startServerProcess starts serverCommand and waits until it listens. section, when not empty, holds
// further top-level sections of the config file.
func startServerProcess(t *testing.T, binary, section string) *serverProcess {
	t.Helper()
	addr := freeAddr(t)
	cmd, output := serverCommand(t, binary, addr, section)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	p := &serverProcess{cmd: cmd, addr: addr, output: output, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-p.done
		if t.Failed() {
			t.Logf("server output:\n%s", output.String())
		}
	})
	waitForListener(t, addr, true, 30*time.Second)
	return p
}

func (p *serverProcess) signal(t *testing.T) {
	t.Helper()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal: %v", err)
	}
}

func (p *serverProcess) running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// heldRequest is a POST the server is handling: it has asked for the body and got the first half.
type heldRequest struct {
	conn   net.Conn
	reader *bufio.Reader
	rest   string
}

func holdRequest(t *testing.T, addr string) *heldRequest {
	t.Helper()
	body := `{"ip":"192.0.2.10","mac":"AA:BB:CC:00:00:01","type":"SHSW-1","name":"held","settings":"{\"gen\":1}"}`
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err = conn.SetDeadline(time.Now().Add(25 * time.Second)); err != nil {
		t.Fatalf("deadline: %v", err)
	}
	_, err = fmt.Fprintf(conn, "POST /api/v1/devices HTTP/1.1\r\nHost: %s\r\nUser-Agent: Mozilla/5.0\r\n"+
		"Content-Type: application/json\r\nContent-Length: %d\r\nExpect: 100-continue\r\n"+
		"Connection: close\r\n\r\n", addr, len(body))
	if err != nil {
		t.Fatalf("send headers: %v", err)
	}
	// The server sends 100 Continue when the handler first reads the body: the request is running.
	reader := bufio.NewReader(conn)
	for _, want := range []string{"HTTP/1.1 100 Continue\r\n", "\r\n"} {
		line, err := reader.ReadString('\n')
		if err != nil || line != want {
			t.Fatalf("waiting for 100 Continue: got %q, %v", line, err)
		}
	}
	half := len(body) / 2
	if _, err := io.WriteString(conn, body[:half]); err != nil {
		t.Fatalf("send first half: %v", err)
	}
	return &heldRequest{conn: conn, reader: reader, rest: body[half:]}
}

func (h *heldRequest) finish() (*http.Response, error) {
	if _, err := io.WriteString(h.conn, h.rest); err != nil {
		return nil, err
	}
	return http.ReadResponse(h.reader, nil)
}

var schedulerCases = map[string]string{
	"scheduler off": "",
	"scheduler on":  "drift:\n  scheduler_enabled: true\n",
}

// A request that is running when the server is told to stop is answered, and no new one is taken.
func TestStop_AnswersTheRunningRequest(t *testing.T) {
	binary := buildTestBinary(t)
	for name, section := range schedulerCases {
		t.Run(name, func(t *testing.T) {
			p := startServerProcess(t, binary, section)
			held := holdRequest(t, p.addr)

			p.signal(t)
			waitForListener(t, p.addr, false, 5*time.Second)

			resp, err := held.finish()
			if err != nil {
				t.Fatalf("the running request was not answered: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("the answer was cut off: %v", err)
			}
			if resp.StatusCode < 200 || resp.StatusCode > 299 || !json.Valid(body) || !strings.Contains(string(body), `"success":true`) {
				t.Errorf("status %d, body %s", resp.StatusCode, body)
			}

			select {
			case <-p.done:
				if p.err != nil {
					t.Errorf("the server did not end cleanly: %v", p.err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the server did not end after its last request")
			}
		})
	}
}

// A second signal ends a stop that still waits for a request.
func TestStop_SecondSignalEndsAtOnce(t *testing.T) {
	binary := buildTestBinary(t)
	for name, section := range schedulerCases {
		t.Run(name, func(t *testing.T) {
			p := startServerProcess(t, binary, section)
			holdRequest(t, p.addr)

			p.signal(t)
			waitForListener(t, p.addr, false, 5*time.Second)
			if !p.running() {
				t.Fatal("the first signal ended the server with a request still running")
			}
			p.signal(t)

			select {
			case <-p.done:
				var exit *exec.ExitError
				if !errors.As(p.err, &exit) {
					t.Errorf("a cut-off stop must not report success: %v", p.err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the second signal did not end the server")
			}
		})
	}
}

// Two signals right after each other: the second is not lost while the first is being handled.
func TestStop_SecondSignalIsNotLost(t *testing.T) {
	binary := buildTestBinary(t)
	for range 10 {
		p := startServerProcess(t, binary, "")
		holdRequest(t, p.addr)

		p.signal(t)
		if err := p.cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatalf("signal: %v", err)
		}

		select {
		case <-p.done:
		case <-time.After(3 * time.Second):
			t.Fatal("the second signal did not end the server")
		}
		// The status of a cut-off stop, for whichever of the two arrived second; not a death by signal.
		var exit *exec.ExitError
		if !errors.As(p.err, &exit) || (exit.ExitCode() != 130 && exit.ExitCode() != 143) {
			t.Fatalf("the server ended with %v, want status 130 or 143", p.err)
		}
	}
}

// fillPipe writes into the pipe behind log until it takes no more. It writes through a description of
// its own that does not block, so a full pipe answers EAGAIN, and log, which the server shares, stays
// blocking.
func fillPipe(t *testing.T, log *os.File) {
	t.Helper()
	fd, err := syscall.Open(fmt.Sprintf("/proc/self/fd/%d", log.Fd()), syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Skipf("no second description of a pipe without /proc: %v", err)
	}
	defer func() { _ = syscall.Close(fd) }()
	// Single bytes last, so that no room for a short log line stays.
	for _, size := range []int{4096, 1} {
		chunk := bytes.Repeat([]byte{'.'}, size)
		for {
			if _, err := syscall.Write(fd, chunk); errors.Is(err, syscall.EAGAIN) {
				break
			} else if err != nil {
				t.Fatalf("fill the pipe: %v", err)
			}
		}
	}
}

// A log that nobody reads holds up neither the stop nor the second signal.
func TestStop_ABlockedLogDoesNotHoldTheStop(t *testing.T) {
	addr := freeAddr(t)
	cmd, _ := serverCommand(t, buildTestBinary(t), addr, "")
	unread, log, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = unread.Close()
		_ = log.Close()
	})
	waitForListener(t, addr, true, 30*time.Second)
	holdRequest(t, addr)

	// From here on the server's log writes block.
	fillPipe(t, log)

	signalServer := func() {
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("signal: %v", err)
		}
	}
	signalServer()
	waitForListener(t, addr, false, 5*time.Second)
	signalServer()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 143 {
			t.Errorf("the server ended with %v, want status 143", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the second signal did not end the server")
	}
}

// A stop waits longer than the longest request may run, and fits the 6 minutes the Kubernetes design
// gives a stopping pod.
func TestShutdownTimeout_OutlastsTheLongestRequest(t *testing.T) {
	if shutdownTimeout <= api.LongestRequestDeadline {
		t.Errorf("shutdown waits %s, the longest request may run %s", shutdownTimeout, api.LongestRequestDeadline)
	}
	if shutdownTimeout >= 6*time.Minute {
		t.Errorf("shutdown waits %s, want under 6 minutes", shutdownTimeout)
	}
}

// A security.trusted_proxies entry that is ignored is named once when the server starts.
func TestServerProcess_WarnsAboutAWrongTrustedProxy(t *testing.T) {
	p := startServerProcess(t, buildTestBinary(t), "security:\n  trusted_proxies:\n    - proxy.lan\n    - 10.0.0.0/8\n")
	p.signal(t)
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not end")
	}
	var warned []string
	for _, line := range strings.Split(p.output.String(), "\n") {
		if strings.Contains(line, "level=WARN") && strings.Contains(line, "security.trusted_proxies") {
			warned = append(warned, line)
		}
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "proxy.lan") {
		t.Errorf("want one warning naming proxy.lan, got %q", warned)
	}
}

// New connections are refused as soon as the stop begins, not only once the scheduler has stopped.
func TestServe_ListenerClosesWhileSchedulerStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := make(chan struct{})
	addr := freeAddr(t)
	server := newHTTPServerWith(addr, http.NewServeMux(), testHeaderTimeout, testIdleTimeout)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, server, func() { <-release }, time.Second) }()
	waitForListener(t, addr, true, 5*time.Second)

	cancel()
	waitForListener(t, addr, false, 3*time.Second)
	select {
	case err := <-done:
		t.Fatalf("serve returned before the scheduler stopped: %v", err)
	default:
	}
	close(release)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return")
	}
}
