package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/database"
)

// slowReader is a client that takes pause for every part of an answer.
type slowReader struct {
	*httptest.ResponseRecorder
	pause time.Duration
}

func (s slowReader) Write(b []byte) (int, error) {
	time.Sleep(s.pause)
	return s.ResponseRecorder.Write(b)
}

// A large backup file takes a slow client longer than the deadline of an ordinary request.
func TestBackupDownload_OutlastsTheDefaultDeadline(t *testing.T) {
	t.Setenv(testModeEnv, "")
	handler, logger := guardWalkHandler(t, "", "")
	const id = "00000000-0000-4000-8000-000000000001"
	content := bytes.Repeat([]byte("x"), 200<<10)
	db := handler.DB.GetDB()
	require.NoError(t, db.Create(&database.ExportHistory{ExportID: id, PluginName: "backup", Format: "sqlite", Success: true}).Error)
	require.NoError(t, db.Create(&database.ExportContent{ExportID: id, Filename: "made-up.db", Content: content}).Error)
	secCfg := middleware.DefaultSecurityConfig()
	secCfg.RequestTimeout = 150 * time.Millisecond
	router := SetupRoutesWithSecurity(handler, logger, secCfg, middleware.DefaultValidationConfig())

	download := func(path string) (rr *httptest.ResponseRecorder, cut any) {
		rr = httptest.NewRecorder()
		defer func() { cut = recover() }()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("User-Agent", "TestAgent/1.0")
		router.ServeHTTP(slowReader{rr, 100 * time.Millisecond}, req)
		return rr, nil
	}

	rr, cut := download("/api/v1/export/backup/" + id + "/download")
	require.Nil(t, cut, "the transfer was cut")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, len(content), rr.Body.Len())

	_, cut = download("/api/v1/export/" + id + "/download")
	assert.Equal(t, http.ErrAbortHandler, cut, "every other download keeps the default deadline")
}
