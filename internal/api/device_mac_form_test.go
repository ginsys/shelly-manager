package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// One MAC address in two forms is one MAC address (ginsys/shelly-manager#1025).
func checkOneMACInTwoForms(t *testing.T, handler *Handler) {
	t.Helper()
	withProbe(t, 2, nil)
	db := handler.DB.(*database.Manager).GetDB()

	w := serve(handler.AddDevice, "POST", "/api/v1/devices", "",
		`{"ip":"192.0.2.61","mac":"aa:bb:cc:dd:ee:21","type":"SHSW-1","name":"First"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"mac":"AABBCCDDEE21"`)
	for _, mac := range []string{"AA-BB-CC-DD-EE-21", "AABBCCDDEE21", "aabb.ccdd.ee21"} {
		w = serve(handler.AddDevice, "POST", "/api/v1/devices", "",
			`{"ip":"192.0.2.62","mac":"`+mac+`","type":"SHSW-1","name":"Again"}`)
		assert.Equal(t, http.StatusConflict, w.Code, mac)
	}

	second := &database.Device{IP: "192.0.2.63", MAC: "68C63A001026", Type: "Smart Plug", Name: "Second", LastSeen: time.Now()}
	require.NoError(t, handler.DB.AddDevice(second))
	assert.Equal(t, http.StatusConflict, put(t, handler, second.ID, `{"mac":"AA-BB-CC-DD-EE-21"}`))

	// A row that an older server, or the upgrade, left as a second form of the same device: a save
	// that sends the MAC as it is stored changes nothing about it and goes through.
	require.NoError(t, db.Exec("UPDATE devices SET mac = 'aa:bb:cc:dd:ee:21' WHERE id = ?", second.ID).Error)
	read, err := handler.DB.GetDevice(second.ID)
	require.NoError(t, err)
	read.Name = "Renamed"
	body, err := json.Marshal(read)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, put(t, handler, second.ID, string(body)))
	stored, err := handler.DB.GetDevice(second.ID)
	require.NoError(t, err)
	assert.Equal(t, "Renamed", stored.Name)
	assert.Equal(t, "aa:bb:cc:dd:ee:21", stored.MAC)
}

// The provisioning agent compares a task's MAC as text with its own form, which has colons.
func checkAgentTaskMAC(t *testing.T, handler *Handler) {
	t.Helper()
	require.NoError(t, handler.DB.(*database.Manager).GetDB().Where("1 = 1").Delete(&database.Device{}).Error)
	for i, c := range []struct{ stored, sent string }{
		{"68C63A001027", "68:C6:3A:00:10:27"},
		{"not a mac", "not a mac"},
	} {
		device := &database.Device{IP: []string{"192.0.2.71", "192.0.2.72"}[i], MAC: c.stored, Type: "Smart Plug", Name: c.stored, LastSeen: time.Now()}
		require.NoError(t, handler.DB.AddDevice(device))
		mac, err := handler.resolveDeviceMAC(idString(device))
		require.NoError(t, err)
		assert.Equal(t, c.sent, mac)
		// The UI still names the device of the task.
		task := handler.toUITask(&database.ProvisioningTask{Type: "provision_device", DeviceMAC: c.sent})
		assert.Equal(t, c.stored, task.DeviceName)
	}
}

func checkDeviceMACForms(t *testing.T, handler *Handler) {
	t.Helper()
	t.Run("one MAC in two forms", func(t *testing.T) { checkOneMACInTwoForms(t, handler) })
	t.Run("the agent task", func(t *testing.T) { checkAgentTaskMAC(t, handler) })
}

func TestDeviceAdd_MACFormsSQLite(t *testing.T) {
	handler, cleanup := typedHandler(t)
	defer cleanup()
	checkDeviceMACForms(t, handler)
}

func TestDeviceAddProviders_MACForms(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			logger := logging.GetDefault()
			db, err := database.NewManagerWithLogger(serverExportConfig(t, name), logger)
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })

			checkDeviceMACForms(t, &Handler{
				DB:            db,
				Service:       testShellyService(t, db),
				logger:        logger,
				ConfigService: configuration.NewService(db.GetDB(), logger),
			})
		})
	}
}

// A client of the provisioner API that names a device by its stored MAC reaches the same agent. A
// text with a colon goes through as sent: the agent compares it exactly, small letters included.
func TestCreateProvisioningTask_SendsTheMACWithColons(t *testing.T) {
	for sent, want := range map[string]string{
		"68c63a001027":      "68:C6:3A:00:10:27",
		"68-c6-3a-00-10-27": "68:C6:3A:00:10:27",
		"aa:bb:cc:00:00:00": "aa:bb:cc:00:00:00",
	} {
		t.Run(sent, func(t *testing.T) {
			h, db := newTestHandler(t)

			w := serve(h.CreateProvisioningTask, "POST", "/api/v1/provisioner/tasks", "",
				`{"type":"provision_device","device_mac":"`+sent+`","config":{"ssid":"Home"}}`)

			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			tasks, err := database.NewProvisionerStore(db.GetDB()).ListTasks(registryDeadline(t))
			require.NoError(t, err)
			require.Len(t, tasks, 1)
			assert.Equal(t, want, tasks[0].DeviceMAC)
		})
	}
}
