package router

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/config"
)

const (
	testKey    = "made-up-key-4f1a"
	testSecret = "made-up-secret-9c2e"

	subnetPath      = "/api/kea/dhcpv4/search_subnet"
	reservationPath = "/api/kea/dhcpv4/search_reservation"

	oneSubnet = `{"total":1,"rows":[{"uuid":"s1","subnet":"192.0.2.0/24","pools":"192.0.2.100-192.0.2.149\n192.0.2.200/30"}]}`
	noRows    = `{"total":0,"rows":[]}`
)

// authority is a certificate authority made for one test.
type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newAuthority(t *testing.T) authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test authority"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return authority{cert, key}
}

func (a authority) pem() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.cert.Raw})
}

// serve starts a stand-in with a certificate of the authority, for 127.0.0.1 or for the given names only.
func (a authority) serve(t *testing.T, handler http.HandlerFunc, names ...string) *httptest.Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "stand-in"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, DNSNames: names,
	}
	if len(names) == 0 {
		tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.cert, &key.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

// standIn answers the two reads and fails the test on anything else.
func standIn(t *testing.T, subnets, reservations string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if key, secret, ok := r.BasicAuth(); !ok || key != testKey || secret != testSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == subnetPath:
			_, _ = io.WriteString(w, subnets)
		case r.Method == http.MethodGet && r.URL.Path == reservationPath:
			_, _ = io.WriteString(w, reservations)
		default:
			t.Errorf("the router got %s %s, which is not one of the two reads", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func settings(t *testing.T, url string, ca []byte) config.RouterConfig {
	t.Helper()
	file := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(file, ca, 0o600); err != nil {
		t.Fatal(err)
	}
	return config.RouterConfig{
		URL: url, APIKey: testKey, APISecret: testSecret, CAFile: file,
		Network: "192.0.2.0/24", RangeStart: "192.0.2.10", RangeEnd: "192.0.2.50",
	}
}

func noSecrets(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	token := base64.StdEncoding.EncodeToString([]byte(testKey + ":" + testSecret))
	for _, secret := range []string{testKey, testSecret, token} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the error holds the key or the secret: %v", err)
		}
	}
}

func check(t *testing.T, s config.RouterConfig, want Result) {
	t.Helper()
	client, err := New(s)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got, err := client.Test(context.Background())
	noSecrets(t, err)
	if got != want {
		t.Errorf("Test() = %q (%v), want %q", got, err, want)
	}
}

func TestNewWithoutSettings(t *testing.T) {
	client, err := New(config.RouterConfig{})
	if client != nil || err != nil {
		t.Fatalf("New() = %v, %v, want no client and no error", client, err)
	}
	if got, err := client.Test(context.Background()); got != NotConfigured || err != nil {
		t.Errorf("Test() = %q, %v, want %q", got, err, NotConfigured)
	}
}

func TestNewRefusesAHalfFilledSection(t *testing.T) {
	full := settings(t, "https://router.example.test", newAuthority(t).pem())
	for name, empty := range map[string]func(*config.RouterConfig){
		"router.url":         func(s *config.RouterConfig) { s.URL = "" },
		"router.api_key":     func(s *config.RouterConfig) { s.APIKey = "" },
		"router.api_secret":  func(s *config.RouterConfig) { s.APISecret = "" },
		"router.ca_file":     func(s *config.RouterConfig) { s.CAFile = "" },
		"router.network":     func(s *config.RouterConfig) { s.Network = "" },
		"router.range_start": func(s *config.RouterConfig) { s.RangeStart = "" },
		"router.range_end":   func(s *config.RouterConfig) { s.RangeEnd = "" },
	} {
		s := full
		empty(&s)
		_, err := New(s)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("without %s: New() error = %v, want it named", name, err)
		}
		noSecrets(t, err)
	}
}

func TestNewRefusesWhatIsNotAllowed(t *testing.T) {
	full := settings(t, "https://router.example.test", newAuthority(t).pem())
	notPEM := filepath.Join(t.TempDir(), "not.pem")
	if err := os.WriteFile(notPEM, []byte("no certificate here"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		set  func(*config.RouterConfig)
		want string
	}{
		"http":            {func(s *config.RouterConfig) { s.URL = "http://router.example.test" }, "router.url"},
		"no host":         {func(s *config.RouterConfig) { s.URL = "https://" }, "router.url"},
		"a login in it":   {func(s *config.RouterConfig) { s.URL = "https://u:pass-7d@router.example.test" }, "router.url"},
		"a path":          {func(s *config.RouterConfig) { s.URL = "https://router.example.test/x" }, "router.url"},
		"port 0":          {func(s *config.RouterConfig) { s.URL = "https://router.example.test:0" }, "router.url"},
		"port 65536":      {func(s *config.RouterConfig) { s.URL = "https://router.example.test:65536" }, "router.url"},
		"range backwards": {func(s *config.RouterConfig) { s.RangeStart = "192.0.2.60" }, "router.range_end: before router.range_start"},
		"IPv6 network":    {func(s *config.RouterConfig) { s.Network = "2001:db8::/64" }, "router.network"},
		"no network":      {func(s *config.RouterConfig) { s.Network = "192.0.2.0" }, "router.network"},
		"IPv6 start":      {func(s *config.RouterConfig) { s.RangeStart = "2001:db8::1" }, "router.range_start"},
		"mapped end":      {func(s *config.RouterConfig) { s.RangeEnd = "::ffff:192.0.2.50" }, "router.range_end"},
		"no address":      {func(s *config.RouterConfig) { s.RangeEnd = "fifty" }, "router.range_end"},
		"CA file missing": {func(s *config.RouterConfig) { s.CAFile = notPEM + ".gone" }, "router.ca_file"},
		"CA file not PEM": {func(s *config.RouterConfig) { s.CAFile = notPEM }, "router.ca_file"},
	} {
		s := full
		c.set(&s)
		_, err := New(s)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: New() error = %v, want it to name %s", name, err, c.want)
			continue
		}
		if strings.Contains(err.Error(), "pass-7d") {
			t.Errorf("%s: the error holds the login of the URL: %v", name, err)
		}
		noSecrets(t, err)
	}
}

func TestTest(t *testing.T) {
	ca := newAuthority(t)
	pools := func(p string) string {
		return `{"rows":[{"uuid":"s1","subnet":"192.0.2.0/24","pools":"` + p + `"}]}`
	}
	for name, c := range map[string]struct {
		subnets      string
		reservations string
		set          func(*config.RouterConfig)
		want         Result
	}{
		"all good":                      {oneSubnet, noRows, nil, OK},
		"no pools":                      {pools(""), noRows, nil, OK},
		"host bits in the network":      {oneSubnet, noRows, func(s *config.RouterConfig) { s.Network = "192.0.2.1/24" }, OK},
		"host bits on the router":       {`{"rows":[{"uuid":"s1","subnet":"192.0.2.9/24","pools":""}]}`, noRows, nil, OK},
		"a bad row beside a good one":   {`{"rows":[7,{"subnet":5},{"uuid":"s1","subnet":"192.0.2.0/24","pools":""}]}`, noRows, nil, OK},
		"network not there":             {noRows, noRows, nil, NoNetwork},
		"another mask":                  {`{"rows":[{"uuid":"s1","subnet":"192.0.2.0/25","pools":""}]}`, noRows, nil, NoNetwork},
		"range ends outside":            {oneSubnet, noRows, func(s *config.RouterConfig) { s.RangeEnd = "198.51.100.1" }, RangeOutside},
		"range starts outside":          {oneSubnet, noRows, func(s *config.RouterConfig) { s.RangeStart = "192.0.1.250" }, RangeOutside},
		"a pool on a second row":        {`{"rows":[{"subnet":"192.0.2.0/24","pools":""},{"subnet":"192.0.2.0/24","pools":"192.0.2.10-192.0.2.20"}]}`, noRows, nil, PoolOverlap},
		"no pools field":                {`{"rows":[{"uuid":"s1","subnet":"192.0.2.0/24"}]}`, noRows, nil, Unreadable},
		"pools that are no text":        {`{"rows":[{"uuid":"s1","subnet":"192.0.2.0/24","pools":[]}]}`, noRows, nil, Unreadable},
		"meets a pool at its first":     {pools("192.0.2.50-192.0.2.60"), noRows, nil, PoolOverlap},
		"meets a pool at its last":      {pools("192.0.2.1 - 192.0.2.10"), noRows, nil, PoolOverlap},
		"inside a pool":                 {pools("192.0.2.1-192.0.2.254"), noRows, nil, PoolOverlap},
		"meets the second pool":         {pools(`192.0.2.100-192.0.2.110\n192.0.2.48/30`), noRows, nil, PoolOverlap},
		"pool nobody can read":          {pools("the upper half"), noRows, nil, Unreadable},
		"IPv6 pool":                     {pools("2001:db8::/64"), noRows, nil, Unreadable},
		"IPv6 pool as a range":          {pools("2001:db8::1-2001:db8::9"), noRows, nil, Unreadable},
		"pool backwards":                {pools("192.0.2.60-192.0.2.1"), noRows, nil, Unreadable},
		"subnets not JSON":              {"<html>", noRows, nil, Unreadable},
		"subnets without rows":          {`{"status":"failed"}`, noRows, nil, Unreadable},
		"reservations without rows":     {oneSubnet, `[]`, nil, Unreadable},
		"an answer over the size limit": {`{"rows":[],"x":"` + strings.Repeat("a", maxAnswer) + `"}`, noRows, nil, Unreadable},
	} {
		t.Run(name, func(t *testing.T) {
			server := ca.serve(t, standIn(t, c.subnets, c.reservations))
			s := settings(t, server.URL, ca.pem())
			if c.set != nil {
				c.set(&s)
			}
			check(t, s, c.want)
		})
	}
}

func TestTestAnswersOfARefusal(t *testing.T) {
	ca := newAuthority(t)
	status := func(path string, code int) http.HandlerFunc {
		good := standIn(t, oneSubnet, noRows)
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == path {
				w.WriteHeader(code)
				// A router that echoes what it got must not get it into an error text.
				_, _ = io.WriteString(w, r.Header.Get("Authorization")+testKey+testSecret)
				return
			}
			good(w, r)
		}
	}
	for name, c := range map[string]struct {
		handler http.HandlerFunc
		want    Result
	}{
		"key refused":                {status(subnetPath, 401), KeyRefused},
		"no right to the subnets":    {status(subnetPath, 403), NoRight},
		"no right to reservations":   {status(reservationPath, 403), NoRight},
		"the router fails":           {status(subnetPath, 500), Unreadable},
		"the echo with a good state": {status(subnetPath, 200), Unreadable},
	} {
		t.Run(name, func(t *testing.T) {
			check(t, settings(t, ca.serve(t, c.handler).URL, ca.pem()), c.want)
		})
	}
}

func TestTestNoAnswer(t *testing.T) {
	ca := newAuthority(t)
	gone := ca.serve(t, standIn(t, oneSubnet, noRows))
	s := settings(t, gone.URL, ca.pem())
	gone.Close()
	check(t, s, NoAnswer)

	release := make(chan struct{})
	slow := ca.serve(t, func(http.ResponseWriter, *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	client, err := New(settings(t, slow.URL, ca.pem()))
	if err != nil {
		t.Fatal(err)
	}
	if client.timeout != testTimeout || testTimeout >= 10*time.Second {
		t.Errorf("a test is bounded by %s: the web UI gives up after 10 s", client.timeout)
	}
	// The test's own limit is what ends the wait; the outer one only keeps a failure short.
	client.timeout = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if got, err := client.Test(ctx); got != NoAnswer || ctx.Err() != nil {
		t.Errorf("slow router: Test() = %q (%v), want %q before the outer limit", got, err, NoAnswer)
	}
	if _, got, err := client.Reservations(ctx); got != NoAnswer || ctx.Err() != nil {
		t.Errorf("slow router: Reservations() = %q (%v), want %q before the outer limit", got, err, NoAnswer)
	}
}

// A good list followed by ever more blanks: what was read of it would parse, and the rest is not waited for.
func TestTestAnswerReadUpToTheLimit(t *testing.T) {
	ca := newAuthority(t)
	server := ca.serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"rows":[]}`+strings.Repeat(" ", 4*maxAnswer))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	client, err := New(settings(t, server.URL, ca.pem()))
	if err != nil {
		t.Fatal(err)
	}
	// Well inside the test's own limit, which would end a read that goes on.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if got, err := client.Test(ctx); got != Unreadable || ctx.Err() != nil {
		t.Errorf("Test() = %q (%v), want %q before the outer limit", got, err, Unreadable)
	}
}

// A proxy would get the key. No server here can show this: Go never proxies a request to 127.0.0.1.
func TestNewUsesNoProxy(t *testing.T) {
	client, err := New(settings(t, "https://router.example.test", newAuthority(t).pem()))
	if err != nil {
		t.Fatal(err)
	}
	if transport, ok := client.http.Transport.(*http.Transport); !ok || transport.Proxy != nil {
		t.Errorf("the client's transport may use a proxy: %#v", client.http.Transport)
	}
}

// raw answers on the connection itself, so that the answer need not be HTTP.
func raw(t *testing.T, write func(conn net.Conn, r *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		write(conn, r)
	}
}

// Go quotes a broken answer in its error text, with escapes that no search for the key would find. So no
// text of the router stands in an error at all.
func TestTestAnAnswerThatIsNoHTTP(t *testing.T) {
	const marker = `made"up\text`
	for name, answer := range map[string]string{
		"a status that is no number": "HTTP/1.1 " + marker + " OK\r\n\r\n",
		"a line that is no header":   "HTTP/1.1 200 OK\r\n" + marker + "\r\n\r\n",
		"a body cut short":           "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{",
	} {
		t.Run(name, func(t *testing.T) {
			ca := newAuthority(t)
			server := ca.serve(t, raw(t, func(conn net.Conn, _ *http.Request) { _, _ = io.WriteString(conn, answer) }))
			client, err := New(settings(t, server.URL, ca.pem()))
			if err != nil {
				t.Fatal(err)
			}
			got, err := client.Test(context.Background())
			if got != Unreadable {
				t.Errorf("Test() = %q (%v), want %q", got, err, Unreadable)
			}
			if err == nil || strings.Contains(err.Error(), "made") {
				t.Errorf("the error holds text of the router, or there is none: %v", err)
			}
		})
	}
}

func TestTestAConnectionClosedWithoutAnAnswer(t *testing.T) {
	ca := newAuthority(t)
	server := ca.serve(t, raw(t, func(net.Conn, *http.Request) {}))
	check(t, settings(t, server.URL, ca.pem()), NoAnswer)
}

// logBuffer collects what the standard logger writes.
type logBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// Go's transport logs what arrives on a connection it keeps for a later request, so it keeps none.
func TestTestKeepsNoConnection(t *testing.T) {
	logged := &logBuffer{}
	before := log.Writer()
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(before) })

	ca := newAuthority(t)
	server := ca.serve(t, raw(t, func(conn net.Conn, r *http.Request) {
		body, extra := oneSubnet, ""
		if r.URL.Path == subnetPath {
			extra = "Connection: close\r\n"
		} else {
			body = noRows
		}
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\n%sContent-Length: %d\r\n\r\n%s", extra, len(body), body)
		if r.URL.Path == reservationPath {
			// Late enough for the client to have read the answer.
			time.Sleep(100 * time.Millisecond)
			_, _ = io.WriteString(conn, r.Header.Get("Authorization"))
			time.Sleep(200 * time.Millisecond)
		}
	}))
	check(t, settings(t, server.URL, ca.pem()), OK)
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(logged.String(), "Basic") {
		t.Errorf("the standard logger got the request's Authorization header: %s", logged.String())
	}
}

// A compressed answer would be read past the size limit, which counts what comes out of it.
func TestTestAsksForNoCompression(t *testing.T) {
	ca := newAuthority(t)
	read := standIn(t, oneSubnet, noRows)
	server := ca.serve(t, func(w http.ResponseWriter, r *http.Request) {
		if asked := r.Header.Get("Accept-Encoding"); asked != "" {
			t.Errorf("Accept-Encoding = %q, want none", asked)
		}
		read(w, r)
	})
	check(t, settings(t, server.URL, ca.pem()), OK)
}

// Go gives a TLS handshake no time limit of its own, and goes on with it after the request gave up.
func TestNewLimitsTheHandshake(t *testing.T) {
	client, err := New(settings(t, "https://router.example.test", newAuthority(t).pem()))
	if err != nil {
		t.Fatal(err)
	}
	transport, ok := client.http.Transport.(*http.Transport)
	if !ok || transport.TLSHandshakeTimeout != testTimeout {
		t.Errorf("the handshake is not limited to %s: %#v", testTimeout, client.http.Transport)
	}
}

func TestNewDoesNotQuoteTheCAPath(t *testing.T) {
	s := settings(t, "https://router.example.test", newAuthority(t).pem())
	s.CAFile = filepath.Join(t.TempDir(), testSecret)
	_, err := New(s)
	if err == nil || !strings.Contains(err.Error(), "router.ca_file") {
		t.Fatalf("New() error = %v, want router.ca_file named", err)
	}
	noSecrets(t, err)
}

// The key must not leave to a server whose certificate does not check out.
func TestTestCertificate(t *testing.T) {
	ca := newAuthority(t)
	var requests atomic.Int32
	count := func(http.ResponseWriter, *http.Request) { requests.Add(1) }

	check(t, settings(t, newAuthority(t).serve(t, count).URL, ca.pem()), Certificate)
	check(t, settings(t, ca.serve(t, count, "router.example.test").URL, ca.pem()), Certificate)

	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests reached a server that did not check out", n)
	}
}

// A redirect is not followed, so the key goes to the set address only.
func TestTestRedirect(t *testing.T) {
	ca := newAuthority(t)
	var followed atomic.Int32
	other := ca.serve(t, func(http.ResponseWriter, *http.Request) { followed.Add(1) })
	for _, code := range []int{301, 302, 307, 308} {
		server := ca.serve(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+r.URL.Path, code)
		})
		check(t, settings(t, server.URL, ca.pem()), Unreadable)
	}
	if n := followed.Load(); n != 0 {
		t.Errorf("%d redirects were followed", n)
	}
}
