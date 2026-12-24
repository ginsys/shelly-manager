package provider

import (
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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	certTestUser     = "recognisable-user"
	certTestPassword = "recognisable-password"
	certTestWarning  = "database certificate files"
)

// testCert is a certificate and its key, both PEM.
type testCert struct {
	cert, key []byte
	parsed    *x509.Certificate
	signer    *ecdsa.PrivateKey
}

// newTestCert makes a CA when ca is nil, and else a certificate that ca signs, for localhost.
func newTestCert(t *testing.T, name string, ca *testCert) testCert {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	parent, signer := template, key
	if ca == nil {
		template.IsCA, template.BasicConstraintsValid = true, true
		template.KeyUsage = x509.KeyUsageCertSign
	} else {
		parent, signer = ca.parsed, ca.signer
		template.KeyUsage = x509.KeyUsageDigitalSignature
		template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
		template.DNSNames = []string{"localhost"}
		template.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 1)}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	require.NoError(t, err)
	parsed, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return testCert{
		cert:   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		key:    pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		parsed: parsed,
		signer: key,
	}
}

// replaceFile swaps a file by rename, as a mounted Secret changes, so no reader sees half of it.
func replaceFile(t *testing.T, path string, content []byte) {
	t.Helper()
	next := path + ".new"
	require.NoError(t, os.WriteFile(next, content, 0o600))
	require.NoError(t, os.Rename(next, path))
}

// tlsPostgres answers the start of a PostgreSQL connection over TLS and nothing else.
type tlsPostgres struct {
	port string

	mu      sync.Mutex
	pair    tls.Certificate
	clients []string // common name of each client certificate, "" for a connection without one
}

func newTLSPostgres(t *testing.T, serving testCert) *tlsPostgres {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	s := &tlsPostgres{port: port}
	s.serve(t, serving)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go s.answer(conn)
		}
	}()
	return s
}

// serve makes the next connections show this certificate.
func (s *tlsPostgres) serve(t *testing.T, c testCert) {
	t.Helper()
	pair, err := tls.X509KeyPair(c.cert, c.key)
	require.NoError(t, err)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pair = pair
}

func (s *tlsPostgres) lastClient() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.clients) == 0 {
		return ""
	}
	return s.clients[len(s.clients)-1]
}

func (s *tlsPostgres) answer(raw net.Conn) {
	defer func() { _ = raw.Close() }()
	_ = raw.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.ReadFull(raw, make([]byte, 8)); err != nil { // the request for TLS
		return
	}
	if _, err := raw.Write([]byte("S")); err != nil {
		return
	}
	s.mu.Lock()
	pair := s.pair
	s.mu.Unlock()
	conn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{pair}, ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS12})
	backend := pgproto3.NewBackend(conn, conn)
	if _, err := backend.ReceiveStartupMessage(); err != nil {
		return
	}
	name := ""
	if peers := conn.ConnectionState().PeerCertificates; len(peers) > 0 {
		name = peers[0].Subject.CommonName
	}
	s.mu.Lock()
	s.clients = append(s.clients, name)
	s.mu.Unlock()
	backend.Send(&pgproto3.AuthenticationOk{})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if err := backend.Flush(); err != nil {
		return
	}
	for {
		msg, err := backend.Receive()
		if err != nil {
			return
		}
		if _, end := msg.(*pgproto3.Terminate); end {
			return
		}
	}
}

func (s *tlsPostgres) dsn(mode, caFile string) string {
	return fmt.Sprintf("postgres://%s:%s@localhost:%s/shelly?sslmode=%s&sslrootcert=%s&connect_timeout=10",
		certTestUser, certTestPassword, s.port, mode, caFile)
}

// newConnect returns a function that opens one new connection the way the pool does, and the log.
func newConnect(t *testing.T, dsn string) (connect func() error, log func() string) {
	t.Helper()
	logger, log := fileLogger(t)
	connConfig, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	connector := NewPostgreSQLProvider(logger).connector(dsn, connConfig, 0)
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		conn, err := connector.Connect(ctx)
		if err != nil {
			return err
		}
		return conn.Close()
	}, log
}

func assertNothingOfTheDSN(t *testing.T, text string) {
	t.Helper()
	for _, part := range []string{certTestUser, certTestPassword, "localhost", "postgres://"} {
		assert.NotContains(t, text, part)
	}
}

func TestPostgreSQLCARenewal(t *testing.T) {
	caA, caB := newTestCert(t, "ca-a", nil), newTestCert(t, "ca-b", nil)
	serverA, serverB := newTestCert(t, "server-a", &caA), newTestCert(t, "server-b", &caB)

	for _, mode := range []string{"verify-full", "verify-ca", "require"} {
		t.Run("a new connection uses the CA in the file now, "+mode, func(t *testing.T) {
			caFile := filepath.Join(t.TempDir(), "ca.crt")
			replaceFile(t, caFile, caA.cert)
			server := newTLSPostgres(t, serverA)
			connect, log := newConnect(t, server.dsn(mode, caFile))
			require.NoError(t, connect())

			server.serve(t, serverB)
			require.Error(t, connect(), "CA B is not in the file yet")
			replaceFile(t, caFile, caB.cert)
			require.NoError(t, connect())

			server.serve(t, serverA)
			err := connect()
			require.Error(t, err, "CA A is no longer in the file")
			assertNothingOfTheDSN(t, err.Error())
			assert.NotContains(t, log(), certTestWarning)
		})
	}

	broken := map[string]func(t *testing.T, caFile string){
		"missing": func(t *testing.T, caFile string) { require.NoError(t, os.Remove(caFile)) },
		"empty":   func(t *testing.T, caFile string) { replaceFile(t, caFile, nil) },
		"cut off": func(t *testing.T, caFile string) { replaceFile(t, caFile, caB.cert[:len(caB.cert)/2]) },
	}
	for name, breakFile := range broken {
		t.Run("a file that is "+name+" keeps the previous CA and is logged once", func(t *testing.T) {
			caFile := filepath.Join(t.TempDir(), "ca.crt")
			replaceFile(t, caFile, caA.cert)
			server := newTLSPostgres(t, serverA)
			connect, log := newConnect(t, server.dsn("verify-full", caFile))
			require.NoError(t, connect())

			breakFile(t, caFile)
			for range 3 {
				require.NoError(t, connect())
			}
			assert.Equal(t, 1, strings.Count(log(), certTestWarning))
			assert.Contains(t, log(), caFile)
			assertNothingOfTheDSN(t, log())

			replaceFile(t, caFile, caB.cert)
			server.serve(t, serverB)
			require.NoError(t, connect(), "a good file is taken")

			breakFile(t, caFile)
			require.NoError(t, connect(), "the CA of the last good file is kept")
			assert.Equal(t, 2, strings.Count(log(), certTestWarning), "a new fault after a good read is logged")
		})
	}

	t.Run("a second host gets the renewed CA too", func(t *testing.T) {
		caFile := filepath.Join(t.TempDir(), "ca.crt")
		replaceFile(t, caFile, caA.cert)
		server := newTLSPostgres(t, serverA)
		// Nothing listens on port 1, so every connection is made by the fallback entry.
		dsn := fmt.Sprintf("postgres:///shelly?user=%s&host=127.0.0.1,127.0.0.1&port=1,%s&sslmode=verify-full&sslrootcert=%s",
			certTestUser, server.port, caFile)
		connect, _ := newConnect(t, dsn)
		require.NoError(t, connect())

		replaceFile(t, caFile, caB.cert)
		server.serve(t, serverB)
		require.NoError(t, connect())
	})

	t.Run("the client certificate is still sent, and a renewed one is used", func(t *testing.T) {
		dir := t.TempDir()
		caFile, certFile, keyFile := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
		first, second := newTestCert(t, "client-1", &caA), newTestCert(t, "client-2", &caA)
		replaceFile(t, caFile, caA.cert)
		replaceFile(t, certFile, first.cert)
		replaceFile(t, keyFile, first.key)
		server := newTLSPostgres(t, serverA)
		connect, _ := newConnect(t, server.dsn("verify-full", caFile)+"&sslcert="+certFile+"&sslkey="+keyFile)
		require.NoError(t, connect())
		assert.Equal(t, "client-1", server.lastClient())

		replaceFile(t, certFile, second.cert)
		replaceFile(t, keyFile, second.key)
		replaceFile(t, caFile, caB.cert)
		server.serve(t, serverB)
		require.NoError(t, connect())
		assert.Equal(t, "client-2", server.lastClient())
	})

	// A service file can change any setting between two reads, so with a service
	// in use the files are read at the start only.
	for _, from := range []string{"the DSN", "a DSN key with a blank", "PGSERVICE"} {
		t.Run("a service named by "+from+" means no renewal", func(t *testing.T) {
			dir := t.TempDir()
			caFile, serviceFile := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "pg_service.conf")
			replaceFile(t, caFile, caA.cert)
			server := newTLSPostgres(t, serverA)
			replaceFile(t, serviceFile, fmt.Appendf(nil, "[shelly]\nhost=127.0.0.1\nport=%s\n", server.port))
			dsn := fmt.Sprintf("postgres:///shelly?user=%s&servicefile=%s&sslmode=verify-full&sslrootcert=%s",
				certTestUser, serviceFile, caFile)
			switch from {
			case "PGSERVICE":
				t.Setenv("PGSERVICE", "shelly")
			case "a DSN key with a blank":
				dsn += "&service =shelly" // the driver skips the blank
			default:
				dsn += "&service=shelly"
			}
			connect, log := newConnect(t, dsn)
			require.NoError(t, connect())

			replaceFile(t, caFile, caB.cert)
			require.NoError(t, connect(), "the CA of the start is still in use")
			server.serve(t, serverB)
			require.Error(t, connect())
			assert.NotContains(t, log(), certTestWarning)
		})
	}

	t.Run("the last of a repeated sslrootcert is the one read again", func(t *testing.T) {
		caFile := filepath.Join(t.TempDir(), "ca.crt")
		replaceFile(t, caFile, caA.cert)
		server := newTLSPostgres(t, serverA)
		dsn := fmt.Sprintf("postgres://%s@localhost:%s/shelly?sslmode=verify-full&sslrootcert=system&sslrootcert=%s",
			certTestUser, server.port, caFile)
		connect, _ := newConnect(t, dsn)
		require.NoError(t, connect())

		replaceFile(t, caFile, caB.cert)
		server.serve(t, serverB)
		require.NoError(t, connect())
	})

	t.Run("a CA path holding a semicolon or a plus is read again", func(t *testing.T) {
		caFile := filepath.Join(t.TempDir(), "ca;1+2.crt")
		replaceFile(t, caFile, caA.cert)
		server := newTLSPostgres(t, serverA)
		connect, _ := newConnect(t, server.dsn("verify-full", caFile))
		require.NoError(t, connect())

		replaceFile(t, caFile, caB.cert)
		server.serve(t, serverB)
		require.NoError(t, connect())
	})

	t.Run("a missing client file named by the environment is named", func(t *testing.T) {
		dir := t.TempDir()
		caFile, certFile, keyFile := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
		client := newTestCert(t, "client-1", &caA)
		replaceFile(t, caFile, caA.cert)
		replaceFile(t, certFile, client.cert)
		replaceFile(t, keyFile, client.key)
		t.Setenv("PGSSLCERT", certFile)
		t.Setenv("PGSSLKEY", keyFile)
		server := newTLSPostgres(t, serverA)
		connect, log := newConnect(t, server.dsn("verify-full", caFile))
		require.NoError(t, connect())

		require.NoError(t, os.Remove(certFile))
		require.Error(t, connect())
		assert.Contains(t, log(), "the client certificate file does not exist")
	})

	t.Run("each fault of the client files is logged, naming the file", func(t *testing.T) {
		dir := t.TempDir()
		caFile, certFile, keyFile := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
		client, other := newTestCert(t, "client-1", &caA), newTestCert(t, "client-2", &caA)
		replaceFile(t, caFile, caA.cert)
		replaceFile(t, certFile, client.cert)
		replaceFile(t, keyFile, client.key)
		server := newTLSPostgres(t, serverA)
		connect, log := newConnect(t, server.dsn("verify-full", caFile)+"&sslcert="+certFile+"&sslkey="+keyFile)
		require.NoError(t, connect())

		require.NoError(t, os.Remove(keyFile))
		require.Error(t, connect(), "the driver reads the client files at each connection")
		require.Error(t, connect())
		assert.Equal(t, 1, strings.Count(log(), certTestWarning))
		assert.Contains(t, log(), "the client key file does not exist")

		replaceFile(t, keyFile, other.key)
		require.Error(t, connect())
		assert.Equal(t, 2, strings.Count(log(), certTestWarning))
		assertNothingOfTheDSN(t, log())
	})

	t.Run("connections opened at once while the file changes", func(t *testing.T) {
		caFile := filepath.Join(t.TempDir(), "ca.crt")
		// Both CAs stay in every good file, so a connection succeeds whichever file it reads.
		both := append(append([]byte{}, caA.cert...), caB.cert...)
		replaceFile(t, caFile, both)
		server := newTLSPostgres(t, serverA)
		connect, _ := newConnect(t, server.dsn("verify-full", caFile))

		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 10 {
					assert.NoError(t, connect())
				}
			})
		}
		for range 20 {
			replaceFile(t, caFile, nil)
			replaceFile(t, caFile, both)
		}
		wg.Wait()
	})
}
