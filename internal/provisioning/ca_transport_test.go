package provisioning

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// Go reads the system's certificate authorities once per process, with SSL_CERT_FILE as it is at that moment. So
// every test here makes its own authorities, and one that must come from the file is written after the client.

const caFileWarning = "Cannot use the CA file"

type testCA struct {
	pem  []byte
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func signCert(t *testing.T, template, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template.SerialNumber, err = rand.Int(rand.Reader, big.NewInt(1<<62))
	require.NoError(t, err)
	template.NotBefore, template.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	if parent == nil {
		parent, parentKey = template, key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, parentKey)
	require.NoError(t, err)
	return der, key
}

func newTestCA(t *testing.T) testCA {
	t.Helper()
	der, key := signCert(t, &x509.Certificate{
		Subject: pkix.Name{CommonName: "test CA"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign,
	}, nil, nil)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return testCA{pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), cert: cert, key: key}
}

// caServer is a manager on 127.0.0.1 whose certificate authority a test can change.
type caServer struct {
	*httptest.Server
	cert atomic.Pointer[tls.Certificate]
}

func newCAServer(t *testing.T, ca testCA) *caServer {
	t.Helper()
	s := &caServer{}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"success":true,"data":{"status":"healthy"}}`)
	}))
	s.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return &tls.Config{Certificates: []tls.Certificate{*s.cert.Load()}, MinVersion: tls.VersionTLS12}, nil
	}}
	s.use(t, ca)
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

// use gives the server a certificate of ca and drops its connections, as a restart of the server does.
func (s *caServer) use(t *testing.T, ca testCA) {
	t.Helper()
	der, key := signCert(t, &x509.Certificate{
		Subject: pkix.Name{CommonName: "manager"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, ca.cert, ca.key)
	s.cert.Store(&tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key})
	if s.URL != "" { // empty before the server started
		s.CloseClientConnections()
	}
}

// replaceFile swaps a file by rename, as a mounted ConfigMap changes, so no reader sees half of it.
func replaceFile(t *testing.T, path string, content []byte) {
	t.Helper()
	next := path + ".new"
	require.NoError(t, os.WriteFile(next, content, 0o600))
	require.NoError(t, os.Rename(next, path))
}

// newCAClient makes an agent's client with SSL_CERT_FILE set, and returns what it logged so far.
func newCAClient(t *testing.T, url, caFile string) (*APIClient, func() string) {
	t.Helper()
	t.Setenv("SSL_CERT_FILE", caFile)
	logFile := filepath.Join(t.TempDir(), "agent.log")
	logger, err := logging.New(logging.Config{Level: "info", Format: "text", Output: logFile})
	require.NoError(t, err)
	return NewAPIClient(url, "", "agent-1", logger), func() string {
		data, err := os.ReadFile(logFile)
		require.NoError(t, err)
		return string(data)
	}
}

func TestAgentTakesARenewedCA(t *testing.T) {
	before, after := newTestCA(t), newTestCA(t)
	caFile := filepath.Join(t.TempDir(), "ca.crt")
	replaceFile(t, caFile, before.pem)
	server := newCAServer(t, before)
	client, _ := newCAClient(t, server.URL, caFile)
	require.NoError(t, client.TestConnectivity())

	replaceFile(t, caFile, after.pem)
	server.use(t, after)
	require.NoError(t, client.TestConnectivity())
}

func TestAgentKeepsTheLastGoodCA(t *testing.T) {
	broken := map[string]struct {
		reason string
		apply  func(t *testing.T, caFile string)
	}{
		"missing": {"does not exist", func(t *testing.T, caFile string) { require.NoError(t, os.Remove(caFile)) }},
		"a directory": {"cannot be read", func(t *testing.T, caFile string) {
			require.NoError(t, os.Remove(caFile))
			require.NoError(t, os.Mkdir(caFile, 0o700))
		}},
		"empty": {"holds no certificate", func(t *testing.T, caFile string) { replaceFile(t, caFile, nil) }},
		"cut off": {"holds no certificate", func(t *testing.T, caFile string) {
			replaceFile(t, caFile, []byte("-----BEGIN CERTIFICATE-----\nMIIB"))
		}},
	}
	for name, fault := range broken {
		t.Run(name, func(t *testing.T) {
			first, second, third := newTestCA(t), newTestCA(t), newTestCA(t)
			caFile := filepath.Join(t.TempDir(), "ca.crt")
			replaceFile(t, caFile, first.pem)
			server := newCAServer(t, first)
			client, log := newCAClient(t, server.URL, caFile)
			require.NoError(t, client.TestConnectivity())
			replaceFile(t, caFile, second.pem)
			server.use(t, second)
			require.NoError(t, client.TestConnectivity())

			fault.apply(t, caFile)
			for range 2 {
				server.CloseClientConnections()
				require.NoError(t, client.TestConnectivity(), "the CA of the last good read is kept")
			}
			assert.Equal(t, 1, strings.Count(log(), caFileWarning))
			assert.Contains(t, log(), caFile)
			assert.Contains(t, log(), fault.reason)

			require.NoError(t, os.RemoveAll(caFile))
			replaceFile(t, caFile, third.pem)
			server.use(t, third)
			require.NoError(t, client.TestConnectivity(), "a good file is taken")

			fault.apply(t, caFile)
			server.CloseClientConnections()
			require.NoError(t, client.TestConnectivity())
			assert.Equal(t, 2, strings.Count(log(), caFileWarning), "a new fault after a good read is logged")
		})
	}
}

func TestAgentStartsWithoutItsCAFile(t *testing.T) {
	ca := newTestCA(t)
	caFile := filepath.Join(t.TempDir(), "ca.crt")
	server := newCAServer(t, ca)
	client, log := newCAClient(t, server.URL, caFile)
	require.ErrorContains(t, client.TestConnectivity(), "unknown authority")
	require.ErrorContains(t, client.TestConnectivity(), "unknown authority")
	assert.Equal(t, 1, strings.Count(log(), caFileWarning))

	replaceFile(t, caFile, ca.pem)
	require.NoError(t, client.TestConnectivity())
}

func TestAgentRefusesAnUnknownCA(t *testing.T) {
	caFile := filepath.Join(t.TempDir(), "ca.crt")
	replaceFile(t, caFile, newTestCA(t).pem)
	server := newCAServer(t, newTestCA(t))
	client, _ := newCAClient(t, server.URL, caFile)
	require.ErrorContains(t, client.TestConnectivity(), "unknown authority")
}

func TestAgentWithoutCAFileKeepsTheDefaultTransport(t *testing.T) {
	client, _ := newCAClient(t, "https://127.0.0.1:1", "")
	assert.Nil(t, client.client.Transport)
}
