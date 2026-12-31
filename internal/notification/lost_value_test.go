package notification

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// ginsys/shelly-manager#1220: a channel with a lost or still encrypted address, recipient or secret
// sends nothing. Both stand-ins are on this host.
func TestTestChannel_ALostValueIsNotSent(t *testing.T) {
	var calls atomic.Int32
	webhook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer webhook.Close()
	mail, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = mail.Close() }()
	go func() {
		for {
			conn, closed := mail.Accept()
			if closed != nil {
				return
			}
			calls.Add(1)
			_ = conn.Close()
		}
	}()

	service, db, cleanup := setupSimpleTestService(t)
	defer cleanup()
	host, port, err := net.SplitHostPort(mail.Addr().String())
	require.NoError(t, err)
	service.emailConfig.Host = host
	service.emailConfig.Port, err = strconv.Atoi(port)
	require.NoError(t, err)

	for name, c := range map[string]struct{ kind, config, want string }{
		"webhook address": {"webhook", `{"url":"enc:lost"}`, "url: This address was lost with the old key. Type it again."},
		"webhook secret": {"webhook", `{"url":"` + webhook.URL + `","secret":"enc:lost"}`,
			"secret: This password was lost with the old key. Type it again."},
		"one of two recipients": {"email", `{"recipients":["a@example.org","enc:lost"]}`,
			"recipients: This address was lost with the old key. Type it again."},
		"slack address": {"slack", `{"webhook_url":"enc:lost"}`,
			"webhook_url: This address was lost with the old key. Type it again."},
	} {
		channel := &NotificationChannel{Name: name, Type: c.kind, Config: json.RawMessage(c.config), Enabled: true}
		require.NoError(t, db.Create(channel).Error)

		err := service.TestChannel(t.Context(), channel.ID)

		require.ErrorIs(t, err, seal.ErrGone, name)
		assert.Equal(t, c.want, err.Error(), name)
	}
	assert.Zero(t, calls.Load())
}
