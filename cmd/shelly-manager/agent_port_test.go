package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/testutil"
)

// The agent's own port in the running server (ginsys/shelly-manager#1128).

const agentPortSection = "security:\n  agent_api_key: agent-secret\n"

// agentPortStatus is the status of one GET with the agent key; -1 when the request failed.
func agentPortStatus(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer agent-secret")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- the test's own certificate on 127.0.0.1
	}}
	resp, err := client.Do(req)
	if err != nil {
		return -1, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return -1, err.Error() // no t.Fatalf: tests call this from their own goroutines
	}
	return resp.StatusCode, string(body)
}

// freeAddrs gives two addresses that differ: both are held while the kernel picks them.
func freeAddrs(t *testing.T) (string, string) {
	t.Helper()
	var addrs [2]string
	for i := range addrs {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer func() { _ = l.Close() }()
		addrs[i] = l.Addr().String()
	}
	return addrs[0], addrs[1]
}

// A key that the header check turns away would fail every request of the agent: the start says so.
func TestServerProcess_AgentPortRefusesAKeyNoRequestCanCarry(t *testing.T) {
	binary := buildTestBinary(t)
	long := "agent-" + strings.Repeat("x", 8200)
	for name, c := range map[string]struct {
		key string
		env []string
	}{
		"a pattern the check takes for an attack": {key: "agent-data:lab"},
		"longer than a header may be":             {key: long},
		"too long in validation test mode too":    {key: long, env: []string{"SHELLY_SECURITY_VALIDATION_TEST_MODE=true"}},
	} {
		t.Run(name, func(t *testing.T) {
			key := c.key
			addr, agentAddr := freeAddrs(t)
			cmd, output := serverCommand(t, binary, addr, agentPortSection)
			cmd.Env = append(cmd.Env, "SHELLY_SERVER_AGENT_PORT="+portOf(t, agentAddr), "SHELLY_SECURITY_AGENT_API_KEY="+key)
			cmd.Env = append(cmd.Env, c.env...)
			if err := cmd.Start(); err != nil {
				t.Fatalf("start: %v", err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err == nil {
					t.Error("the server ended without an error")
				}
			case <-time.After(30 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("the server started with the key: %v", <-done)
			}
			out := output.String()
			if !strings.Contains(out, "security.agent_api_key") || strings.Contains(out, key) {
				t.Errorf("the start message must name the setting and not the key; it has %d bytes", len(out))
			}
		})
	}
}

// Validation test mode skips the check of a header's content, so the start takes such a key and the agent can
// use it.
func TestServerProcess_AgentPortTakesAKeyTestModeLetsThrough(t *testing.T) {
	const key = "agent-data:lab"
	addr, agentAddr := freeAddrs(t)
	cmd, output := serverCommand(t, buildTestBinary(t), addr, agentPortSection)
	cmd.Env = append(cmd.Env, "SHELLY_SERVER_AGENT_PORT="+portOf(t, agentAddr),
		"SHELLY_SECURITY_AGENT_API_KEY="+key, "SHELLY_SECURITY_VALIDATION_TEST_MODE=true")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("server output:\n%s", output.String())
		}
	})
	waitForListener(t, agentAddr, true, 30*time.Second)
	req, err := http.NewRequest(http.MethodGet, "http://"+agentAddr+"/api/v1/provisioner/health", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("health with the agent key: %d", resp.StatusCode)
	}
}

func portOf(t *testing.T, addr string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("address: %v", err)
	}
	return port
}

func TestServerProcess_AgentPort(t *testing.T) {
	certFile, keyFile := writePair(t, testutil.TempDir(t), newPair(t, "both"))
	addr, agentAddr := freeAddrs(t)
	cmd, output := serverCommand(t, buildTestBinary(t), addr, agentPortSection)
	cmd.Env = append(cmd.Env, "SHELLY_SERVER_AGENT_PORT="+portOf(t, agentAddr),
		"SHELLY_SERVER_TLS_CERT_FILE="+certFile, "SHELLY_SERVER_TLS_KEY_FILE="+keyFile)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		if t.Failed() {
			t.Logf("server output:\n%s", output.String())
		}
	})
	waitForListener(t, addr, true, 30*time.Second)
	waitForListener(t, agentAddr, true, 5*time.Second)

	if code, body := agentPortStatus(t, "https://"+agentAddr+"/api/v1/provisioner/health"); code != http.StatusOK {
		t.Errorf("agent port, health: %d %s", code, body)
	}
	if name := servedName(t, agentAddr); name != "both" {
		t.Errorf("agent port serves certificate %q", name)
	}
	if code, body := agentPortStatus(t, "https://"+agentAddr+"/api/v1/version"); code != http.StatusNotFound {
		t.Errorf("agent port, version: %d %s", code, body)
	}
	if code, body := agentPortStatus(t, "https://"+addr+"/api/v1/provisioner/health"); code != http.StatusForbidden || !strings.Contains(body, "server.agent_port") {
		t.Errorf("first port, health: %d %s", code, body)
	}
	// Go answers "OPTIONS *" itself unless told otherwise, and nothing but the agent's requests answers there.
	conn, err := tls.Dial("tcp", agentAddr, &tls.Config{InsecureSkipVerify: true}) // #nosec G402 -- as above
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, "OPTIONS * HTTP/1.1\r\nHost: agent\r\nUser-Agent: Mozilla/5.0\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if resp, err := http.ReadResponse(bufio.NewReader(conn), nil); err != nil {
		t.Errorf("agent port, OPTIONS *: %v", err)
	} else {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("agent port, OPTIONS *: %d", resp.StatusCode)
		}
	}
	if !strings.Contains(output.String(), "Wi-Fi agent port: https://127.0.0.1:"+portOf(t, agentAddr)) {
		t.Errorf("the start does not name the agent port")
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the server ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the server did not end")
	}
	waitForListener(t, addr, false, time.Second)
	waitForListener(t, agentAddr, false, time.Second)
}

func TestServerProcess_AgentPortStopsTheStart(t *testing.T) {
	binary := buildTestBinary(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = taken.Close() }()

	for name, c := range map[string]struct{ section, port, want string }{
		"a taken port": {agentPortSection, portOf(t, taken.Addr().String()), "address already in use"},
		"no agent key": {"", "", "server.agent_port is set, which needs an agent key"},
	} {
		t.Run(name, func(t *testing.T) {
			addr, agentAddr := freeAddrs(t)
			if c.port == "" {
				c.port = portOf(t, agentAddr)
			}
			cmd, output := serverCommand(t, binary, addr, c.section)
			cmd.Env = append(cmd.Env, "SHELLY_SERVER_AGENT_PORT="+c.port)
			if err := cmd.Start(); err != nil {
				t.Fatalf("start: %v", err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err == nil {
					t.Errorf("the server ended without an error")
				}
			case <-time.After(30 * time.Second):
				_ = cmd.Process.Kill()
				t.Errorf("the server runs on: %v", <-done)
			}
			if !strings.Contains(output.String(), c.want) {
				t.Errorf("output does not say %q:\n%s", c.want, output.String())
			}
		})
	}
}

// heldServer is a server whose one request waits for release.
func heldServer(addr string, release <-chan struct{}) (*http.Server, chan struct{}) {
	entered := make(chan struct{})
	return newHTTPServerWith(addr, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte("finished"))
	}), testHeaderTimeout, testIdleTimeout), entered
}

func TestServe_AStopClosesBothAndWaitsForBoth(t *testing.T) {
	release := make(chan struct{})
	firstAddr, secondAddr := freeAddrs(t)
	first, firstIn := heldServer(firstAddr, release)
	second, secondIn := heldServer(secondAddr, release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, first, func() {}, 10*time.Second, second) }()
	waitForListener(t, firstAddr, true, 5*time.Second)
	waitForListener(t, secondAddr, true, 2*time.Second)

	answers := make(chan string, 2)
	for _, addr := range []string{firstAddr, secondAddr} {
		go func() {
			_, body := agentPortStatus(t, "http://"+addr+"/")
			answers <- body
		}()
	}
	for _, entered := range []chan struct{}{firstIn, secondIn} {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("a request did not arrive")
		}
	}

	cancel()
	waitForListener(t, firstAddr, false, 3*time.Second)
	waitForListener(t, secondAddr, false, 3*time.Second)
	select {
	case err := <-done:
		t.Fatalf("serve returned with requests in flight: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	for range 2 {
		if got := <-answers; got != "finished" {
			t.Errorf("a request in flight got %q", got)
		}
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return")
	}
}

func TestServe_OneClosedClosesTheOther(t *testing.T) {
	firstAddr, secondAddr := freeAddrs(t)
	first := newHTTPServerWith(firstAddr, http.NewServeMux(), testHeaderTimeout, testIdleTimeout)
	second := newHTTPServerWith(secondAddr, http.NewServeMux(), testHeaderTimeout, testIdleTimeout)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, first, func() {}, time.Second, second) }()
	waitForListener(t, firstAddr, true, 5*time.Second)
	waitForListener(t, secondAddr, true, 2*time.Second)
	_ = second.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve gave %v for a closed server", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve runs on with one port")
	}
	waitForListener(t, firstAddr, false, time.Second)
}

func TestServe_AFailedBindCanBeTriedAgain(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := taken.Addr().String()
	server := newHTTPServerWith(addr, http.NewServeMux(), testHeaderTimeout, testIdleTimeout)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := serve(ctx, server, func() {}, time.Second); err == nil {
		t.Fatal("serve gave no error for a taken port")
	}
	_ = taken.Close()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, server, func() {}, time.Second) }()
	waitForListener(t, addr, true, 5*time.Second)
	cancel()
	if err := <-done; err != nil {
		t.Errorf("the second try ended with %v", err)
	}
}

func TestServe_OneFailureClosesTheOther(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = taken.Close() }()
	addr := freeAddr(t)
	first := newHTTPServerWith(addr, http.NewServeMux(), testHeaderTimeout, testIdleTimeout)
	second := newHTTPServerWith(taken.Addr().String(), http.NewServeMux(), testHeaderTimeout, testIdleTimeout)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, first, func() { t.Error("stop called for a server that failed") }, time.Second, second)
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("serve gave no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve runs on with one port")
	}
	waitForListener(t, addr, false, time.Second)
}
