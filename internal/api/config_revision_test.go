package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

func templateGet(t *testing.T, handler *Handler, id uint) (int, map[string]any, string) {
	t.Helper()
	w := serve(handler.GetNewConfigTemplate, http.MethodGet,
		fmt.Sprintf("/api/v1/config/templates/new/%d", id), strconv.FormatUint(uint64(id), 10), "")
	var resp struct {
		Data struct {
			Template map[string]any `json:"template"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	return w.Code, resp.Data.Template, w.Body.String()
}

func templatePut(handler *Handler, id uint, body string) *httptest.ResponseRecorder {
	return serve(handler.UpdateNewConfigTemplate, http.MethodPut,
		fmt.Sprintf("/api/v1/config/templates/new/%d", id), strconv.FormatUint(uint64(id), 10), body)
}

func overridesGet(t *testing.T, handler *Handler, id uint) (int, map[string]any, string) {
	t.Helper()
	req := overridesRequest(t, http.MethodGet, id, "")
	w := httptest.NewRecorder()
	handler.GetDeviceNewOverrides(w, req)
	var resp struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	return w.Code, resp.Data, w.Body.String()
}

func overridesDelete(t *testing.T, handler *Handler, id uint, query string) *httptest.ResponseRecorder {
	t.Helper()
	url := fmt.Sprintf("/api/v1/devices/%d/overrides/new%s", id, query)
	req := httptest.NewRequest(http.MethodDelete, url, nil)
	req = mux.SetURLVars(req, map[string]string{"id": strconv.FormatUint(uint64(id), 10)})
	w := httptest.NewRecorder()
	handler.DeleteDeviceNewOverrides(w, req)
	return w
}

// ginsys/shelly-manager#1163: a template update that carries an older revision is refused with 409
// CONFLICT, a plain message and the current redacted template, and stores nothing.
func TestUpdateTemplate_RefusesStaleRevisionAndStoresNothing(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()

	tmpl := &configuration.ServiceConfigTemplate{
		Name:   "shared",
		Scope:  "global",
		Config: json.RawMessage(`{"mqtt":{"user":"first","pass":"top-secret"}}`),
	}
	require.NoError(t, handler.ConfigService.ConfigurationSvc.CreateTemplate(tmpl))

	code, read, body := templateGet(t, handler, tmpl.ID)
	require.Equal(t, http.StatusOK, code, body)
	rev, ok := read["revision"].(float64)
	require.True(t, ok, "GET template must carry revision: %s", body)

	// Writer A saves with the revision both tabs read.
	w := templatePut(handler, tmpl.ID, fmt.Sprintf(
		`{"name":"from-A","config":{"mqtt":{"user":"writer-A","pass":"secret-A"}},"revision":%d}`, int(rev)))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var putResp struct {
		Data struct {
			Template struct {
				Name     string `json:"name"`
				Revision int    `json:"revision"`
			} `json:"template"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &putResp))
	assert.Equal(t, "from-A", putResp.Data.Template.Name)
	assert.Equal(t, int(rev)+1, putResp.Data.Template.Revision)

	// Writer B saves with the old revision: must be refused with 409, plain message, no secret leak.
	w = templatePut(handler, tmpl.ID, fmt.Sprintf(
		`{"name":"from-B","config":{"mqtt":{"user":"writer-B"}},"revision":%d}`, int(rev)))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "secret-A", "conflict response must not leak stored secrets")

	var conflict struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Details struct {
				Template struct {
					ID       uint   `json:"id"`
					Name     string `json:"name"`
					Revision int    `json:"revision"`
				} `json:"template"`
			} `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conflict))
	assert.Equal(t, "CONFLICT", conflict.Error.Code)
	assert.Contains(t, conflict.Error.Message, "changed after you read it")
	assert.Equal(t, tmpl.ID, conflict.Error.Details.Template.ID)
	assert.Equal(t, "from-A", conflict.Error.Details.Template.Name)
	assert.Equal(t, int(rev)+1, conflict.Error.Details.Template.Revision)

	// Stored template must still be Writer A's.
	stored, err := handler.ConfigService.ConfigurationSvc.GetTemplate(tmpl.ID)
	require.NoError(t, err)
	assert.Equal(t, "from-A", stored.Name)
	assert.Contains(t, string(stored.Config), `"writer-A"`)
}

// ginsys/shelly-manager#1163: PUT, PATCH and DELETE on device overrides refuse a stale revision
// with 409 CONFLICT, a plain message and the current masked overrides, and store nothing.
func TestDeviceOverrides_RefusesStaleRevisionOnPutPatchAndDelete(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()

	device := testutil.TestDevice()
	require.NoError(t, handler.DB.AddDevice(device))
	svc := handler.ConfigService.ConfigurationSvc

	code, read, body := overridesGet(t, handler, device.ID)
	require.Equal(t, http.StatusOK, code, body)
	rev0, ok := read["revision"].(float64)
	require.True(t, ok, "GET overrides must carry revision: %s", body)

	// Writer A saves via PUT with revision 0.
	w := sendOverrides(t, handler, http.MethodPut, device.ID,
		fmt.Sprintf(`{"mqtt":{"user":"writer-A","pass":"secret-A"},"revision":%d}`, int(rev0)))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var putResp struct {
		Data struct {
			Revision int `json:"revision"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &putResp))
	assert.Equal(t, int(rev0)+1, putResp.Data.Revision)

	// Stale PUT with old revision is refused and stores nothing.
	w = sendOverrides(t, handler, http.MethodPut, device.ID,
		fmt.Sprintf(`{"mqtt":{"user":"writer-B"},"revision":%d}`, int(rev0)))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "secret-A", "conflict response must not leak stored secrets")
	assert.Contains(t, w.Body.String(), secretMask)

	var conflict struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Details struct {
				Revision  int            `json:"revision"`
				Overrides map[string]any `json:"overrides"`
			} `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conflict))
	assert.Equal(t, "CONFLICT", conflict.Error.Code)
	assert.Contains(t, conflict.Error.Message, "changed after you read them")
	assert.Equal(t, int(rev0)+1, conflict.Error.Details.Revision)

	// Stale PATCH with old revision is refused and stores nothing.
	w = sendOverrides(t, handler, http.MethodPatch, device.ID,
		fmt.Sprintf(`{"mqtt":{"port":8883},"revision":%d}`, int(rev0)))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "secret-A")

	// Stale DELETE with old revision is refused and clears nothing.
	w = overridesDelete(t, handler, device.ID, fmt.Sprintf("?revision=%d", int(rev0)))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "secret-A")

	// Stored overrides must still hold Writer A's values untouched.
	stored, err := svc.GetDeviceOverrides(device.ID)
	require.NoError(t, err)
	require.NotNil(t, stored.MQTT)
	require.NotNil(t, stored.MQTT.User)
	assert.Equal(t, "writer-A", *stored.MQTT.User)
	require.NotNil(t, stored.MQTT.Password)
	assert.Equal(t, "secret-A", *stored.MQTT.Password)
	assert.Nil(t, stored.MQTT.Port)
	revNow := int(rev0) + 1

	// A PATCH with the current revision succeeds and bumps the revision again.
	w = sendOverrides(t, handler, http.MethodPatch, device.ID,
		fmt.Sprintf(`{"mqtt":{"port":8883},"revision":%d}`, revNow))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var patchResp struct {
		Data struct {
			Revision int `json:"revision"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patchResp))
	assert.Equal(t, revNow+1, patchResp.Data.Revision)

	// A DELETE with the current revision succeeds and clears overrides.
	w = overridesDelete(t, handler, device.ID, fmt.Sprintf("?revision=%d", patchResp.Data.Revision))
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

// ginsys/shelly-manager#1163: two concurrent PATCHes of different settings of one device never
// silently drop either change. Without a revision both are kept; with the same revision one wins
// and the other is refused with 409.
func TestPatchDeviceOverrides_ConcurrentDifferentSettingsLoseNothing(t *testing.T) {
	t.Run("without revision both changes are kept", func(t *testing.T) {
		handler, cleanup := setupTestHandler(t)
		defer cleanup()

		device := testutil.TestDevice()
		require.NoError(t, handler.DB.AddDevice(device))

		for round := 0; round < 10; round++ {
			require.NoError(t, handler.ConfigService.ConfigurationSvc.ClearDeviceOverrides(device.ID))

			start := make(chan struct{})
			var wg sync.WaitGroup
			codes := make([]int, 2)
			bodies := []string{
				`{"mqtt":{"port":8883}}`,
				`{"system":{"sntp":{"server":"time.example"}}}`,
			}
			for i := range bodies {
				wg.Add(1)
				go func(idx int, payload string) {
					defer wg.Done()
					<-start
					req := httptest.NewRequest(http.MethodPatch,
						fmt.Sprintf("/api/v1/devices/%d/overrides/new", device.ID),
						bytes.NewBufferString(payload))
					req = mux.SetURLVars(req, map[string]string{"id": strconv.FormatUint(uint64(device.ID), 10)})
					w := httptest.NewRecorder()
					handler.PatchDeviceNewOverrides(w, req)
					codes[idx] = w.Code
				}(i, bodies[i])
			}
			close(start)
			wg.Wait()

			require.Equal(t, http.StatusOK, codes[0], "round %d patch 0", round)
			require.Equal(t, http.StatusOK, codes[1], "round %d patch 1", round)

			stored, err := handler.ConfigService.ConfigurationSvc.GetDeviceOverrides(device.ID)
			require.NoError(t, err)
			require.NotNil(t, stored.MQTT, "round %d: mqtt setting was lost", round)
			require.NotNil(t, stored.MQTT.Port, "round %d: mqtt.port was lost", round)
			assert.Equal(t, 8883, *stored.MQTT.Port, "round %d", round)
			require.NotNil(t, stored.System, "round %d: system setting was lost", round)
			require.NotNil(t, stored.System.SNTP, "round %d: system.sntp was lost", round)
			assert.Equal(t, "time.example", stored.System.SNTP.Server, "round %d", round)
		}
	})

	t.Run("with the same revision one succeeds and the other is refused", func(t *testing.T) {
		handler, cleanup := setupTestHandler(t)
		defer cleanup()

		device := testutil.TestDevice()
		require.NoError(t, handler.DB.AddDevice(device))

		for round := 0; round < 10; round++ {
			require.NoError(t, handler.ConfigService.ConfigurationSvc.ClearDeviceOverrides(device.ID))
			_, read, body := overridesGet(t, handler, device.ID)
			revFloat, ok := read["revision"].(float64)
			require.True(t, ok, "GET overrides must carry revision: %s", body)
			rev := int(revFloat)

			start := make(chan struct{})
			var wg sync.WaitGroup
			codes := make([]int, 2)
			bodies := []string{
				fmt.Sprintf(`{"mqtt":{"port":8883},"revision":%d}`, rev),
				fmt.Sprintf(`{"system":{"sntp":{"server":"time.example"}},"revision":%d}`, rev),
			}
			for i := range bodies {
				wg.Add(1)
				go func(idx int, payload string) {
					defer wg.Done()
					<-start
					req := httptest.NewRequest(http.MethodPatch,
						fmt.Sprintf("/api/v1/devices/%d/overrides/new", device.ID),
						bytes.NewBufferString(payload))
					req = mux.SetURLVars(req, map[string]string{"id": strconv.FormatUint(uint64(device.ID), 10)})
					w := httptest.NewRecorder()
					handler.PatchDeviceNewOverrides(w, req)
					codes[idx] = w.Code
				}(i, bodies[i])
			}
			close(start)
			wg.Wait()

			assert.ElementsMatch(t, []int{http.StatusOK, http.StatusConflict}, codes, "round %d", round)
			stored, err := handler.ConfigService.ConfigurationSvc.GetDeviceOverrides(device.ID)
			require.NoError(t, err)
			if codes[0] == http.StatusOK {
				require.NotNil(t, stored.MQTT)
				assert.Nil(t, stored.System)
			} else {
				require.NotNil(t, stored.System)
				assert.Nil(t, stored.MQTT)
			}
		}
	})
}

// A secret-only change leaves the masked overrides JSON identical, but still bumps the revision
// so a stale save is refused. Invalid revision values on PUT, PATCH and DELETE return 400.
func TestDeviceOverrides_SecretOnlyChangeBumpsRevisionAndBadRevisionIs400(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()

	device := testutil.TestDevice()
	require.NoError(t, handler.DB.AddDevice(device))

	// Initial secret save.
	w := sendOverrides(t, handler, http.MethodPut, device.ID, `{"mqtt":{"pass":"secret-1"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	_, read, _ := overridesGet(t, handler, device.ID)
	rev1 := int(read["revision"].(float64))

	// Writer A changes only the secret value (masked output stays "********").
	w = sendOverrides(t, handler, http.MethodPut, device.ID,
		fmt.Sprintf(`{"mqtt":{"pass":"secret-2"},"revision":%d}`, rev1))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Writer B tries to save using rev1: must be refused with 409 even though masked JSON matches.
	w = sendOverrides(t, handler, http.MethodPut, device.ID,
		fmt.Sprintf(`{"mqtt":{"pass":"********","port":8883},"revision":%d}`, rev1))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "secret-2")

	stored, err := handler.ConfigService.ConfigurationSvc.GetDeviceOverrides(device.ID)
	require.NoError(t, err)
	require.NotNil(t, stored.MQTT)
	require.NotNil(t, stored.MQTT.Password)
	assert.Equal(t, "secret-2", *stored.MQTT.Password)
	assert.Nil(t, stored.MQTT.Port)

	// Invalid revision types/values return 400 and store nothing.
	w = sendOverrides(t, handler, http.MethodPut, device.ID, `{"mqtt":{"port":8883},"revision":"oops"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	w = sendOverrides(t, handler, http.MethodPatch, device.ID, `{"mqtt":{"port":8883},"revision":"oops"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	w = overridesDelete(t, handler, device.ID, "?revision=oops")
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// Two concurrent template PUTs carrying the same revision let one succeed and refuse the other
// with 409; the winner's changes stay intact.
func TestUpdateTemplate_ConcurrentSameRevisionRefusesLoser(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()

	tmpl := &configuration.ServiceConfigTemplate{
		Name:   "concurrent",
		Scope:  "global",
		Config: json.RawMessage(`{"mqtt":{"port":1883}}`),
	}
	require.NoError(t, handler.ConfigService.ConfigurationSvc.CreateTemplate(tmpl))

	for round := 0; round < 5; round++ {
		_, read, _ := templateGet(t, handler, tmpl.ID)
		rev := int(read["revision"].(float64))

		start := make(chan struct{})
		var wg sync.WaitGroup
		codes := make([]int, 2)
		bodies := []string{
			fmt.Sprintf(`{"name":"winner-A-%d","config":{"mqtt":{"port":1884}},"revision":%d}`, round, rev),
			fmt.Sprintf(`{"name":"winner-B-%d","config":{"mqtt":{"port":1885}},"revision":%d}`, round, rev),
		}
		for i := range bodies {
			wg.Add(1)
			go func(idx int, payload string) {
				defer wg.Done()
				<-start
				w := templatePut(handler, tmpl.ID, payload)
				codes[idx] = w.Code
			}(i, bodies[i])
		}
		close(start)
		wg.Wait()

		assert.ElementsMatch(t, []int{http.StatusOK, http.StatusConflict}, codes, "round %d", round)
		stored, err := handler.ConfigService.ConfigurationSvc.GetTemplate(tmpl.ID)
		require.NoError(t, err)
		assert.Equal(t, rev+1, stored.Revision)
		if codes[0] == http.StatusOK {
			assert.Equal(t, fmt.Sprintf("winner-A-%d", round), stored.Name)
		} else {
			assert.Equal(t, fmt.Sprintf("winner-B-%d", round), stored.Name)
		}
	}
}
