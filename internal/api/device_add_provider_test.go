package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// A device added without last_seen is dated by the add. MySQL rejects a zero datetime with error
// 1292, and SQLite and PostgreSQL stored year 1 (ginsys/shelly-manager#957).
func checkAddWithoutLastSeen(t *testing.T, handler *Handler) {
	t.Helper()
	withProbe(t, 2, nil)
	before := time.Now().Add(-time.Minute)

	w := serve(handler.AddDevice, "POST", "/api/v1/devices", "",
		`{"ip":"192.0.2.11","mac":"AA:BB:CC:DD:EE:01","type":"SHSW-1","name":"New"}`)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	devices, err := handler.DB.GetDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.True(t, devices[0].LastSeen.After(before), "last_seen is %v", devices[0].LastSeen)
}

func TestDeviceAdd_WithoutLastSeenSQLite(t *testing.T) {
	handler, cleanup := typedHandler(t)
	defer cleanup()
	checkAddWithoutLastSeen(t, handler)
}

func TestDeviceAddProviders_WithoutLastSeen(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			logger := logging.GetDefault()
			db, err := database.NewManagerWithLogger(serverExportConfig(t, name), logger)
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })

			checkAddWithoutLastSeen(t, &Handler{
				DB:            db,
				Service:       testShellyService(t, db),
				logger:        logger,
				ConfigService: configuration.NewService(db.GetDB(), logger),
			})
		})
	}
}
