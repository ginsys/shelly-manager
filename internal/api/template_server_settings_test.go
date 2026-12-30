package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

func TestApplyConfigTemplate_ServerSettingRefused(t *testing.T) {
	t.Setenv("SHELLY_TEST_KEY", "made-up-server-value")
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	logFile := filepath.Join(t.TempDir(), "apply.log")
	logger, err := logging.New(logging.Config{Level: logging.LevelDebug, Format: "json", Output: logFile})
	require.NoError(t, err)
	handler := NewHandlerWithLogger(db, testShellyService(t, db), testNotificationHandler(t, db), nil, logger)

	template := &configuration.ConfigTemplate{
		Name: "t", Scope: "device_type", DeviceType: "all",
		Config: []byte("{\"v\": \"{{env `SHELLY_TEST_KEY`}}\"}"),
	}
	require.NoError(t, db.GetDB().Create(template).Error)
	device := testutil.TestDevice()
	require.NoError(t, db.AddDevice(device))

	body, err := json.Marshal(map[string]interface{}{
		"template_id": template.ID,
		"variables":   map[string]interface{}{"custom": map[string]interface{}{}},
	})
	require.NoError(t, err)
	req := httptest.NewRequest("POST", fmt.Sprintf("/api/v1/devices/%d/config/apply-template", device.ID), bytes.NewBuffer(body))
	req = mux.SetURLVars(req, map[string]string{"id": strconv.Itoa(int(device.ID))})
	w := httptest.NewRecorder()
	handler.ApplyConfigTemplate(w, req)

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	var answer struct {
		Error struct{ Code, Message string }
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
	assert.Equal(t, "VALIDATION_FAILED", answer.Error.Code)
	assert.Equal(t, "The template reads SHELLY_TEST_KEY, a setting of this server. A template cannot read it.",
		answer.Error.Message)
	assert.NotContains(t, w.Body.String(), "made-up-server-value")

	var rows int64
	require.NoError(t, db.GetDB().Model(&configuration.DeviceConfig{}).Count(&rows).Error)
	assert.Zero(t, rows)

	logged, err := os.ReadFile(logFile)
	require.NoError(t, err)
	assert.Contains(t, string(logged), "SHELLY_TEST_KEY", "the control: the refusal was logged")
	assert.NotContains(t, string(logged), "made-up-server-value")
}
