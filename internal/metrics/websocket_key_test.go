package metrics

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

const keyAdmin = "admin-secret-for-keys"

// keyFixture is a metrics handler with its key table, a clock the test sets and its log in a file.
type keyFixture struct {
	h    *Handler
	db   *gorm.DB
	now  time.Time
	logs string
}

func newKeyFixture(t *testing.T, adminKey string) *keyFixture {
	t.Helper()
	f := &keyFixture{now: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC), logs: filepath.Join(t.TempDir(), "log")}
	logger, err := logging.New(logging.Config{Level: "debug", Format: "json", Output: f.logs})
	require.NoError(t, err)
	f.db, err = gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "keys.db")), &gorm.Config{Logger: gormlogger.Discard})
	require.NoError(t, err)
	sqlDB, err := f.db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, f.db.AutoMigrate(&database.WebSocketKey{}))
	f.h = NewHandler(NewService(f.db, logger, prometheus.NewRegistry()), logger)
	f.h.SetAdminAPIKey(adminKey)
	f.h.now = func() time.Time { return f.now }
	return f
}

type issuedKey struct {
	Key       string    `json:"key"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (f *keyFixture) issue(t *testing.T, bearer string) (*httptest.ResponseRecorder, issuedKey) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/metrics/ws-key", nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	f.h.IssueWebSocketKey(w, req)
	var answer struct {
		Data issuedKey `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer), w.Body.String())
	return w, answer.Data
}

func (f *keyFixture) newKey(t *testing.T) string {
	t.Helper()
	w, issued := f.issue(t, keyAdmin)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotEmpty(t, issued.Key)
	return issued.Key
}

// open sends a plain GET: one that passes the key check then fails the upgrade with 400.
func (f *keyFixture) open(target, bearer string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	f.h.HandleWebSocket(w, req)
	return w
}

const (
	passed  = http.StatusBadRequest // the key check passed
	refused = http.StatusUnauthorized
)

func (f *keyFixture) rows(t *testing.T) []database.WebSocketKey {
	t.Helper()
	var rows []database.WebSocketKey
	require.NoError(t, f.db.Find(&rows).Error)
	return rows
}

func TestWebSocketKey_OpensOnce(t *testing.T) {
	f := newKeyFixture(t, keyAdmin)

	w, issued := f.issue(t, keyAdmin)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, f.now.Add(30*time.Second), issued.ExpiresAt)

	assert.Equal(t, passed, f.open("/metrics/ws?key="+issued.Key, "").Code)
	assert.Equal(t, refused, f.open("/metrics/ws?key="+issued.Key, "").Code, "a second use")
}

func TestWebSocketKey_EndsAfterItsTime(t *testing.T) {
	f := newKeyFixture(t, keyAdmin)
	early, late := f.newKey(t), f.newKey(t)
	issued := f.now

	f.now = issued.Add(30*time.Second - time.Nanosecond)
	assert.Equal(t, passed, f.open("/metrics/ws?key="+early, "").Code)
	f.now = issued.Add(30 * time.Second)
	assert.Equal(t, refused, f.open("/metrics/ws?key="+late, "").Code)
}

func TestWebSocketKey_IssueRemovesTheExpired(t *testing.T) {
	f := newKeyFixture(t, keyAdmin)
	f.newKey(t)
	f.newKey(t)
	require.Len(t, f.rows(t), 2)

	f.now = f.now.Add(31 * time.Second)
	f.newKey(t)
	assert.Len(t, f.rows(t), 1)
}

func TestWebSocketKey_OnlyAHashIsStored(t *testing.T) {
	f := newKeyFixture(t, keyAdmin)
	key := f.newKey(t)

	rows := f.rows(t)
	require.Len(t, rows, 1)
	mac := hmac.New(sha256.New, []byte(keyAdmin))
	mac.Write([]byte(key))
	assert.Equal(t, hex.EncodeToString(mac.Sum(nil)), rows[0].Hash)
}

func TestWebSocketKey_AnAdminKeyChangeEndsIt(t *testing.T) {
	f := newKeyFixture(t, keyAdmin)
	key := f.newKey(t)

	f.h.SetAdminAPIKey("the-next-admin-key")
	assert.Equal(t, refused, f.open("/metrics/ws?key="+key, "").Code)
}

func TestWebSocketKey_TheAdminKeyOpensOnlyAsABearerHeader(t *testing.T) {
	f := newKeyFixture(t, keyAdmin)

	assert.Equal(t, refused, f.open("/metrics/ws?token="+keyAdmin, "").Code)
	assert.Equal(t, refused, f.open("/metrics/ws?key="+keyAdmin, "").Code)
	assert.Equal(t, passed, f.open("/metrics/ws", keyAdmin).Code)
}

func TestWebSocketKey_NeedsTheAdminKey(t *testing.T) {
	f := newKeyFixture(t, keyAdmin)

	w, issued := f.issue(t, "")
	assert.Equal(t, refused, w.Code)
	assert.Empty(t, issued.Key)
	assert.Empty(t, f.rows(t))
}

// With no admin key the connection is open, as it was, and no row is written for anyone who asks.
func TestWebSocketKey_WithoutAnAdminKey(t *testing.T) {
	f := newKeyFixture(t, "")

	w, issued := f.issue(t, "")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, issued.Key)
	assert.Empty(t, f.rows(t))
	assert.Equal(t, passed, f.open("/metrics/ws", "").Code)
}

// A database that cannot answer opens nothing, and no log line or answer holds a key.
func TestWebSocketKey_NoLogLineOrAnswerHoldsAKey(t *testing.T) {
	f := newKeyFixture(t, keyAdmin)
	used, kept := f.newKey(t), f.newKey(t)
	answers := f.open("/metrics/ws?key="+used, "").Body.String()
	answers += f.open("/metrics/ws?key="+used, "").Body.String()

	require.NoError(t, f.db.Migrator().DropTable(&database.WebSocketKey{}))
	w := f.open("/metrics/ws?key="+kept, "")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	answers += w.Body.String()
	w, issued := f.issue(t, keyAdmin)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Empty(t, issued.Key)
	answers += w.Body.String()

	log, err := os.ReadFile(f.logs)
	require.NoError(t, err)
	require.Contains(t, string(log), `"level":"ERROR"`, "the failures were not logged, so the log proves nothing")
	for _, secret := range []string{used, kept, keyAdmin} {
		assert.NotContains(t, string(log), secret)
		assert.NotContains(t, answers, secret)
	}
}
