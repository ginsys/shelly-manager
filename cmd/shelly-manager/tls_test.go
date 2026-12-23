package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/testutil"
)

// testPair is a self-signed certificate for 127.0.0.1 and its key, both PEM, named by its common name.
type testPair struct{ cert, key []byte }

func newPair(t *testing.T, name string) testPair {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	return testPair{
		cert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		key:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	}
}

func writeFile(t *testing.T, path string, content []byte) {
	t.Helper()
	// Replaced by rename, so that a reader never sees half a file.
	if err := os.WriteFile(path+".new", content, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatalf("rename %s: %v", path, err)
	}
}

func writePair(t *testing.T, dir string, pair testPair) (certFile, keyFile string) {
	t.Helper()
	certFile = filepath.Join(dir, "tls.crt")
	keyFile = filepath.Join(dir, "tls.key")
	writeFile(t, certFile, pair.cert)
	writeFile(t, keyFile, pair.key)
	return certFile, keyFile
}

// servedName is the common name of the certificate a new connection to addr gets.
func servedName(t *testing.T, addr string) string {
	t.Helper()
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr,
		&tls.Config{InsecureSkipVerify: true}) // #nosec G402 -- the test reads which certificate is served
	if err != nil {
		t.Errorf("handshake: %v", err)
		return ""
	}
	defer func() { _ = conn.Close() }()
	return conn.ConnectionState().PeerCertificates[0].Subject.CommonName
}

type warnings struct {
	mu   sync.Mutex
	errs []string
}

func (w *warnings) add(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.errs = append(w.errs, err.Error())
}

func (w *warnings) list() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.errs...)
}

// serveWithCert runs a server on the certificate files, reading them at every handshake unless
// interval says otherwise, and returns its address and the warnings it raised.
func serveWithCert(t *testing.T, certFile, keyFile string, interval time.Duration, handler http.Handler) (string, *warnings, context.CancelFunc, chan error) {
	t.Helper()
	warned := &warnings{}
	reloader, err := newCertReloader(certFile, keyFile, interval, warned.add)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	addr := freeAddr(t)
	server := newHTTPServerWith(addr, handler, testHeaderTimeout*10, testIdleTimeout)
	server.TLSConfig = reloader.tlsConfig()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, server, func() {}, 5*time.Second) }()
	t.Cleanup(cancel)
	waitForListener(t, addr, true, 5*time.Second)
	return addr, warned, cancel, done
}

func TestServerTLS_NeitherSettingMeansPlainHTTP(t *testing.T) {
	got, err := serverTLS("", "", func(error) {})
	if err != nil || got != nil {
		t.Fatalf("got %v, %v; want no TLS and no error", got, err)
	}
}

func TestServerTLS_AnUnusableSettingStopsTheStart(t *testing.T) {
	dir := testutil.TempDir(t)
	certFile, keyFile := writePair(t, dir, newPair(t, "one"))
	otherKey := filepath.Join(dir, "other.key")
	writeFile(t, otherKey, newPair(t, "two").key)
	garbage := filepath.Join(dir, "garbage")
	writeFile(t, garbage, []byte("not a certificate"))
	missing := filepath.Join(dir, "missing")
	leaf := newPair(t, "leaf")
	leafKey := filepath.Join(dir, "leaf.key")
	writeFile(t, leafKey, leaf.key)
	intermediate := newPair(t, "intermediate").cert
	unfinished := filepath.Join(dir, "unfinished")
	writeFile(t, unfinished, append(append([]byte(nil), leaf.cert...), intermediate[:len(intermediate)/2]...))
	cutAtBegin := filepath.Join(dir, "cut-at-begin")
	writeFile(t, cutAtBegin, append(append([]byte(nil), leaf.cert...), "-----BEG"...))
	cutInDashes := filepath.Join(dir, "cut-in-dashes")
	writeFile(t, cutInDashes, append(append([]byte(nil), leaf.cert...), "---"...))
	shortDashes := filepath.Join(dir, "short-dashes")
	writeFile(t, shortDashes, append(append([]byte(nil), leaf.cert...), "----BEGIN CERTIFICATE-----\nMIIB"...))
	// The decoder skips a BEGIN line that lacks a dash, so the intermediate after it still decodes.
	shortBeforeValid := filepath.Join(dir, "short-before-valid")
	writeFile(t, shortBeforeValid, bytes.Join([][]byte{leaf.cert, []byte("----BEGIN CERTIFICATE-----\nMIIB\n"), intermediate}, nil))
	// The whole block is skipped, and only its END line shows that it was there.
	misspelledBegin := filepath.Join(dir, "misspelled-begin")
	writeFile(t, misspelledBegin, bytes.Join([][]byte{leaf.cert,
		bytes.Replace(intermediate, []byte("BEGIN"), []byte("BEIGN"), 1), intermediate}, nil))
	// Both lines take the extra dash into the type, so the block decodes and is then no certificate.
	extraDash := filepath.Join(dir, "extra-dash")
	writeFile(t, extraDash, append(append([]byte(nil), leaf.cert...),
		bytes.ReplaceAll(intermediate, []byte("CERTIFICATE-----"), []byte("CERTIFICATE------"))...))
	// Both lines alike, so the decoder and the counts see nothing wrong or nothing at all.
	wrongType := filepath.Join(dir, "wrong-type")
	writeFile(t, wrongType, append(append([]byte(nil), leaf.cert...),
		bytes.ReplaceAll(intermediate, []byte("CERTIFICATE"), []byte("CERTIFICTE"))...))
	bothWords := filepath.Join(dir, "both-words")
	writeFile(t, bothWords, bytes.Join([][]byte{leaf.cert,
		bytes.Replace(bytes.Replace(intermediate, []byte("BEGIN"), []byte("BEIGN"), 1), []byte("END"), []byte("EDN"), 1),
		intermediate}, nil))
	cutAfterWords := filepath.Join(dir, "cut-after-words")
	writeFile(t, cutAfterWords, bytes.Join([][]byte{leaf.cert, []byte("-----BEGIN\nMIIB\n-----END\n"), intermediate}, nil))
	notACert := filepath.Join(dir, "not-a-cert")
	writeFile(t, notACert, append(append([]byte(nil), leaf.cert...),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("junk")})...))

	for name, c := range map[string]struct {
		cert, key string
		want      []string
	}{
		"certificate alone":          {certFile, "", []string{"server.tls.key_file is not set"}},
		"key alone":                  {"", keyFile, []string{"server.tls.cert_file is not set"}},
		"certificate missing":        {missing, keyFile, []string{"server.tls.cert_file:"}},
		"key missing":                {certFile, missing, []string{"server.tls.key_file:"}},
		"certificate is not one":     {garbage, keyFile, []string{"server.tls.cert_file", "server.tls.key_file"}},
		"key of another certificate": {certFile, otherKey, []string{"server.tls.cert_file", "server.tls.key_file"}},
		"unfinished intermediate":    {unfinished, leafKey, []string{"server.tls.cert_file", "unfinished"}},
		"cut in the next BEGIN line": {cutAtBegin, leafKey, []string{"server.tls.cert_file", "unfinished"}},
		"cut in the next dashes":     {cutInDashes, leafKey, []string{"server.tls.cert_file", "unfinished"}},
		"next BEGIN line malformed":  {shortDashes, leafKey, []string{"server.tls.cert_file", "unfinished"}},
		"short BEGIN, then a cert":   {shortBeforeValid, leafKey, []string{"server.tls.cert_file", "unfinished"}},
		"misspelled BEGIN, a cert":   {misspelledBegin, leafKey, []string{"server.tls.cert_file", "unfinished"}},
		"both lines cut at the word": {cutAfterWords, leafKey, []string{"server.tls.cert_file", "unfinished"}},
		"a dash too many on both":    {extraDash, leafKey, []string{"server.tls.cert_file", "unfinished"}},
		"type misspelled on both":    {wrongType, leafKey, []string{"server.tls.cert_file", "unfinished"}},
		"BEGIN and END misspelled":   {bothWords, leafKey, []string{"server.tls.cert_file", "unfinished"}},
		"intermediate that is none":  {notACert, leafKey, []string{"server.tls.cert_file"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := serverTLS(c.cert, c.key, func(error) {})
			if err == nil || got != nil {
				t.Fatalf("got %v, %v; want an error", got, err)
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %q", err, want)
				}
			}
		})
	}
}

// PEM files may hold other text between the blocks: `openssl s_client -showcerts` writes `---` lines.
func TestServerTLS_TextBetweenTheBlocksLoads(t *testing.T) {
	dir := testutil.TempDir(t)
	leaf := newPair(t, "leaf")
	keyFile := filepath.Join(dir, "leaf.key")
	writeFile(t, keyFile, leaf.key)
	certFile := filepath.Join(dir, "chain")
	// VENDOR holds the letters END.
	writeFile(t, certFile, bytes.Join([][]byte{leaf.cert, []byte("---\n--- VENDOR NOTES ---\nThe marker is -----END CERTIFICATE-----\n"), newPair(t, "intermediate").cert,
		leaf.key}, nil)) // a combined file holds the key too

	got, err := serverTLS(certFile, keyFile, func(error) {})
	if err != nil || got == nil {
		t.Fatalf("got %v, %v; want the chain to load", got, err)
	}
}

// A Kubernetes Secret is replaced by swapping one symlink that both files go through.
func TestCertReloader_ServesThePairBehindASwappedSymlink(t *testing.T) {
	dir := testutil.TempDir(t)
	for version, name := range map[string]string{"v1": "old", "v2": "new"} {
		if err := os.Mkdir(filepath.Join(dir, version), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		writePair(t, filepath.Join(dir, version), newPair(t, name))
	}
	link := func(target, path string) {
		if err := os.Symlink(target, path); err != nil {
			t.Fatalf("symlink: %v", err)
		}
	}
	link("v1", filepath.Join(dir, "data"))
	link("data/tls.crt", filepath.Join(dir, "tls.crt"))
	link("data/tls.key", filepath.Join(dir, "tls.key"))

	addr, warned, _, _ := serveWithCert(t, filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"), 0, okHandler())
	if got := servedName(t, addr); got != "old" {
		t.Fatalf("served %q before the swap", got)
	}
	link("v2", filepath.Join(dir, "data.new"))
	if err := os.Rename(filepath.Join(dir, "data.new"), filepath.Join(dir, "data")); err != nil {
		t.Fatalf("swap: %v", err)
	}
	if got := servedName(t, addr); got != "new" {
		t.Fatalf("served %q after the swap", got)
	}
	if got := warned.list(); len(got) != 0 {
		t.Errorf("warnings: %v", got)
	}
}

func TestCertReloader_KeepsThePreviousPairAndWarnsOncePerChange(t *testing.T) {
	dir := testutil.TempDir(t)
	old, renewed := newPair(t, "old"), newPair(t, "new")
	certFile, keyFile := writePair(t, dir, old)
	addr, warned, _, _ := serveWithCert(t, certFile, keyFile, 0, okHandler())

	check := func(step, name string, warningCount int) {
		t.Helper()
		for range 3 {
			if got := servedName(t, addr); got != name {
				t.Fatalf("%s: served %q, want %q", step, got, name)
			}
		}
		if got := warned.list(); len(got) != warningCount {
			t.Fatalf("%s: %d warnings, want %d: %v", step, len(got), warningCount, got)
		}
	}
	check("start", "old", 0)
	writeFile(t, certFile, []byte("not a certificate"))
	check("broken certificate", "old", 1)
	writeFile(t, certFile, renewed.cert)
	check("new certificate, old key", "old", 2)
	if err := os.Remove(keyFile); err != nil {
		t.Fatalf("remove: %v", err)
	}
	check("key gone", "old", 3)
	writeFile(t, keyFile, renewed.key)
	check("both renewed", "new", 3)
	writeFile(t, certFile, []byte("not a certificate"))
	check("broken again", "new", 4)
}

func TestCertReloader_LooksAtTheFilesOncePerInterval(t *testing.T) {
	dir := testutil.TempDir(t)
	certFile, keyFile := writePair(t, dir, newPair(t, "old"))
	reloader, err := newCertReloader(certFile, keyFile, time.Hour, func(err error) { t.Errorf("warning: %v", err) })
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	served := func() string {
		pair, err := reloader.certificate(nil)
		if err != nil {
			t.Fatalf("certificate: %v", err)
		}
		return pair.Leaf.Subject.CommonName
	}
	writePair(t, dir, newPair(t, "new"))
	if got := served(); got != "old" {
		t.Fatalf("served %q within the interval, want the pair already loaded", got)
	}
	reloader.mu.Lock()
	reloader.checked = reloader.checked.Add(-time.Hour)
	reloader.mu.Unlock()
	if got := served(); got != "new" {
		t.Fatalf("served %q after the interval", got)
	}
}

// A read that hangs holds up its own handshake; the others get the pair already loaded. The blocked
// warning stands for the hanging read.
func TestCertReloader_ASlowReadHoldsNoOtherHandshake(t *testing.T) {
	dir := testutil.TempDir(t)
	certFile, keyFile := writePair(t, dir, newPair(t, "old"))
	blocked, release := make(chan struct{}), make(chan struct{})
	reloader, err := newCertReloader(certFile, keyFile, 0, func(error) {
		close(blocked)
		<-release
	})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	writeFile(t, certFile, []byte("not a certificate"))
	releaseRead := sync.OnceFunc(func() { close(release) })
	defer releaseRead()
	first := make(chan struct{})
	go func() {
		defer close(first)
		_, _ = reloader.certificate(nil)
	}()
	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("the broken file raised no warning")
	}
	second := make(chan string, 1)
	go func() {
		pair, err := reloader.certificate(nil)
		if err != nil || pair == nil {
			second <- fmt.Sprintf("no certificate: %v", err)
			return
		}
		second <- pair.Leaf.Subject.CommonName
	}()
	select {
	case got := <-second:
		if got != "old" {
			t.Errorf("a second handshake got %q, want the pair already loaded", got)
		}
	case <-time.After(2 * time.Second):
		t.Error("a second handshake waits for the first one's read")
	}
	releaseRead()
	select {
	case <-first:
	case <-time.After(2 * time.Second):
		t.Error("the first handshake does not return after its read ends")
	}
}

// Many handshakes arrive at once while the files change: run with -race.
func TestCertReloader_ManyHandshakesAtOnce(t *testing.T) {
	dir := testutil.TempDir(t)
	certFile, keyFile := writePair(t, dir, newPair(t, "old"))
	renewed := newPair(t, "new")
	addr, _, _, _ := serveWithCert(t, certFile, keyFile, 0, okHandler())

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if got := servedName(t, addr); got != "old" && got != "new" {
					t.Errorf("served %q", got)
				}
			}
		}()
	}
	writeFile(t, certFile, renewed.cert)
	writeFile(t, keyFile, renewed.key)
	wg.Wait()
	if got := servedName(t, addr); got != "new" {
		t.Fatalf("served %q after the change", got)
	}
}

// Over TLS the server speaks HTTP/2; a stop must finish a running request there too.
func TestServeTLS_AStopAnswersTheRunningRequest(t *testing.T) {
	dir := testutil.TempDir(t)
	certFile, keyFile := writePair(t, dir, newPair(t, "old"))
	started, release := make(chan struct{}), make(chan struct{})
	releaseHandler := sync.OnceFunc(func() { close(release) })
	defer releaseHandler()
	addr, _, cancel, done := serveWithCert(t, certFile, keyFile, time.Hour, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "finished")
	}))
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- self-signed test certificate
		ForceAttemptHTTP2: true,
	}}
	answer := make(chan string, 1)
	go func() {
		resp, err := client.Get("https://" + addr + "/")
		if err != nil {
			answer <- err.Error()
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		answer <- "HTTP/" + strconv.Itoa(resp.ProtoMajor) + " " + string(body)
	}()

	select {
	case <-started:
	case got := <-answer:
		t.Fatalf("the request ended before the handler: %s", got)
	case <-time.After(10 * time.Second):
		t.Fatal("the request never reached the handler")
	}
	cancel()
	waitForListener(t, addr, false, 3*time.Second)
	releaseHandler()

	if got := <-answer; got != "HTTP/2 finished" {
		t.Fatalf("answer %q", got)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not return")
	}
}

// The built server serves HTTPS from the two settings and prints an https address; with one of them
// alone it does not start.
func TestServerProcess_HTTPS(t *testing.T) {
	binary := buildTestBinary(t)
	dir := testutil.TempDir(t)
	pair := newPair(t, "server")
	certFile, keyFile := writePair(t, dir, pair)

	t.Run("serves", func(t *testing.T) {
		addr := freeAddr(t)
		cmd, output := serverCommand(t, binary, addr, "")
		cmd.Env = append(cmd.Env, "SHELLY_SERVER_TLS_CERT_FILE="+certFile, "SHELLY_SERVER_TLS_KEY_FILE="+keyFile)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start: %v", err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})
		waitForListener(t, addr, true, 30*time.Second)

		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(pair.cert)
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
		resp, err := client.Get("https://" + addr + "/healthz")
		if err != nil {
			t.Fatalf("GET: %v\n%s", err, output.String())
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("status %d", resp.StatusCode)
		}
		if want := "Web interface: https://" + addr; !strings.Contains(output.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, output.String())
		}
	})

	t.Run("one setting alone", func(t *testing.T) {
		cmd, output := serverCommand(t, binary, freeAddr(t), "")
		cmd.Env = append(cmd.Env, "SHELLY_SERVER_TLS_CERT_FILE="+certFile)
		done := make(chan error, 1)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start: %v", err)
		}
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err == nil {
				t.Error("the server ended with success")
			}
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
			t.Log("after the kill:", <-done)
			t.Fatal("the server started with a certificate and no key")
		}
		if !strings.Contains(output.String(), "server.tls.key_file is not set") {
			t.Errorf("output does not name the setting:\n%s", output.String())
		}
	})
}
