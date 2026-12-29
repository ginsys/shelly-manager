package api

import (
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	dhcprouter "github.com/ginsys/shelly-manager/internal/router"
)

// The test route says only which of the results it is: no address, key or secret, in the answer or in the log.
func TestDHCPRouterTestRoute(t *testing.T) {
	const key, secret = "made-up-key-4f1a", "made-up-secret-9c2e"
	answer := func(h *Handler) string {
		w := httptest.NewRecorder()
		h.TestDHCPRouter(w, httptest.NewRequest("GET", "/api/v1/dhcp/router/test", nil))
		require.Equal(t, 200, w.Code)
		return w.Body.String()
	}

	h, logs := captureHandler(t)
	assert.Contains(t, answer(h), `"data":{"result":"not_configured"}`)

	// A stand-in whose certificate the server does not trust: the client is told so, and the cause is logged.
	stand := httptest.NewTLSServer(nil)
	t.Cleanup(stand.Close)
	other := httptest.NewTLSServer(nil)
	t.Cleanup(other.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(ca,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: other.Certificate().Raw}), 0o600))
	stand.Close()
	client, err := dhcprouter.New(config.RouterConfig{
		URL: stand.URL, APIKey: key, APISecret: secret, CAFile: ca,
		Network: "192.0.2.0/24", RangeStart: "192.0.2.10", RangeEnd: "192.0.2.50",
	})
	require.NoError(t, err)
	h.DHCPRouter = client

	body := answer(h)
	assert.Contains(t, body, `"data":{"result":"no_answer"}`)
	assert.Contains(t, logs.String(), "no_answer")
	for _, text := range []string{body, logs.String()} {
		for _, hidden := range []string{key, secret} {
			assert.False(t, strings.Contains(text, hidden), "%q in %q", hidden, text)
		}
	}
	assert.NotContains(t, body, strings.TrimPrefix(stand.URL, "https://"))
}
