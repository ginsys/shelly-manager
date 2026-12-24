package notification

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeMailServer speaks enough SMTP to take one message, without TLS. It offers AUTH when auth is true.
type fakeMailServer struct {
	mu       sync.Mutex
	commands []string
}

func (f *fakeMailServer) seen() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.commands, "\n")
}

func startFakeMailServer(t *testing.T, auth bool) (*fakeMailServer, int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	f := &fakeMailServer{}
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		in := bufio.NewScanner(conn)
		reply := func(line string) { _, _ = fmt.Fprint(conn, line+"\r\n") }
		reply("220 fake")
		data := false
		for in.Scan() {
			line := in.Text()
			if data {
				if line == "." {
					data = false
					reply("250 ok")
				}
				continue
			}
			f.mu.Lock()
			f.commands = append(f.commands, line)
			f.mu.Unlock()
			verb, _, _ := strings.Cut(line, " ")
			switch strings.ToUpper(verb) {
			case "EHLO":
				if auth {
					reply("250-fake")
					reply("250 AUTH PLAIN")
				} else {
					reply("250 fake")
				}
			case "AUTH":
				reply("235 ok")
			case "DATA":
				data = true
				reply("354 send")
			case "QUIT":
				reply("221 bye")
				return
			default:
				reply("250 ok")
			}
		}
	}()
	return f, l.Addr().(*net.TCPAddr).Port
}

func TestSendEmail_ServerAddressAndLogin(t *testing.T) {
	service, _, cleanup := setupSimpleTestService(t)
	defer cleanup()
	raw, err := json.Marshal(EmailConfig{Recipients: []string{"to@example.com"}})
	require.NoError(t, err)
	send := func(smtp EmailSMTPConfig) error {
		smtp.From = "from@example.com"
		service.emailConfig = smtp
		return service.sendEmail(context.Background(), &NotificationChannel{Config: raw},
			&NotificationHistory{Subject: "s", Message: "m"})
	}

	t.Run("no user name, no login", func(t *testing.T) {
		server, port := startFakeMailServer(t, false)
		require.NoError(t, send(EmailSMTPConfig{Host: "127.0.0.1", Port: port}))
		assert.Contains(t, server.seen(), "RCPT TO:<to@example.com>")
		assert.NotContains(t, server.seen(), "AUTH")
	})

	t.Run("a user name logs in", func(t *testing.T) {
		server, port := startFakeMailServer(t, true)
		require.NoError(t, send(EmailSMTPConfig{Host: "127.0.0.1", Port: port, Username: "u", Password: "p"}))
		assert.Contains(t, server.seen(), "AUTH PLAIN")
	})

	t.Run("a user name needs a server that offers AUTH", func(t *testing.T) {
		_, port := startFakeMailServer(t, false)
		err := send(EmailSMTPConfig{Host: "127.0.0.1", Port: port, Username: "u", Password: "p"})
		require.ErrorContains(t, err, "AUTH")
	})

	// An IPv6 literal is often written in brackets. Bracketed IPv4 shows the login on a host with no
	// IPv6 loopback.
	t.Run("a host in brackets", func(t *testing.T) {
		server, port := startFakeMailServer(t, true)
		require.NoError(t, send(EmailSMTPConfig{Host: "[127.0.0.1]", Port: port, Username: "u", Password: "p"}))
		assert.Contains(t, server.seen(), "AUTH PLAIN")
		require.ErrorContains(t, send(EmailSMTPConfig{Host: "[::1]", Port: 1}), "dial tcp [::1]:1")
	})

	// Nothing listens on port 1, and a host may have no IPv6 loopback: the error still shows whether
	// the address was built as one.
	t.Run("a bare IPv6 host", func(t *testing.T) {
		err := send(EmailSMTPConfig{Host: "::1", Port: 1})
		require.ErrorContains(t, err, "[::1]:1")
	})
}
