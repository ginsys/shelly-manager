package metrics

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/security/apikey"
)

// connectionKeyLife is how long after it is given a connection key can open the live connection.
const connectionKeyLife = 30 * time.Second

// connectionKeyHash is what the database keeps of a connection key. It is keyed with the admin key,
// so a changed admin key ends the keys given before.
func connectionKeyHash(adminKey, connectionKey string) string {
	mac := hmac.New(sha256.New, []byte(adminKey))
	mac.Write([]byte(connectionKey))
	return hex.EncodeToString(mac.Sum(nil))
}

// IssueWebSocketKey gives a key that opens the live connection once. A browser cannot set headers on
// a WebSocket, and the admin key must not be part of an address. Without an admin key the connection
// is open, so no key is given.
func (h *Handler) IssueWebSocketKey(w http.ResponseWriter, r *http.Request) {
	// Read once: the key is signed with the admin key that allowed the request.
	admin := h.adminKey.Get()
	if admin != "" && !apikey.Authorized(r, admin) {
		writeUnauthorized(w)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	data := map[string]any{}
	if admin != "" {
		now := h.now().UTC()
		if err := database.RemoveEndedWebSocketKeys(h.service.db, now.UnixNano()); err != nil {
			h.logKeyError("Failed to remove ended WebSocket keys", err)
		}
		random := make([]byte, 32)
		_, _ = rand.Read(random) // never fails
		key := base64.RawURLEncoding.EncodeToString(random)
		expires := now.Add(connectionKeyLife)
		if err := database.AddWebSocketKey(h.service.db, connectionKeyHash(admin, key), expires.UnixNano()); err != nil {
			h.logKeyError("Failed to store a WebSocket key", err)
			writeErrorResponse(w, "INTERNAL_ERROR", "Failed to make a key", http.StatusInternalServerError)
			return
		}
		data["key"], data["expires_at"] = key, expires
	}
	writeJSON(w, data, h.logger, "WebSocket key")
}

func (h *Handler) logKeyError(message string, err error) {
	h.logger.WithFields(map[string]any{
		"error":     err.Error(),
		"component": "metrics",
	}).Error(message)
}

// HandleWebSocket handles WebSocket connections for real-time metrics. With an admin key set, it
// opens for that key as a bearer header, or for a connection key in ?key=, which it uses up.
func (h *Handler) HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	if admin := h.adminKey.Get(); admin != "" {
		bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		ok = ok && apikey.Equal(bearer, admin)
		if key := r.URL.Query().Get("key"); !ok && key != "" {
			var err error
			ok, err = database.UseWebSocketKey(h.service.db, connectionKeyHash(admin, key), h.now().UnixNano())
			if err != nil {
				h.logKeyError("Failed to use a WebSocket key", err)
				writeErrorResponse(w, "SERVICE_UNAVAILABLE", "The key could not be checked", http.StatusServiceUnavailable)
				return
			}
		}
		if !ok {
			writeUnauthorized(w)
			return
		}
	}
	h.wsHub.HandleWebSocket(w, r)
}
