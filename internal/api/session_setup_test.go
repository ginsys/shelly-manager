package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
)

// ginsys/shelly-manager#1123: the answer of the session lists the devices that were set up, and a name that a
// person saves over that answer stays when the first host name arrives.
func TestSessionSetUpDevices_AreNamedFromTheAnswer(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	setUp := func() []database.SetUpDevice {
		t.Helper()
		var answer struct {
			Data struct {
				DevicesSetUp []database.SetUpDevice `json:"devicesSetUp"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(s.read()), &answer))
		return answer.Data.DevicesSetUp
	}
	assert.Contains(t, s.read(), `"devicesSetUp":[]`)

	d := newJoinDevice(t)
	s.answers(d)
	id := s.joins(database.SessionDone, 0)
	s.look() // searches
	s.look() // finds it in the list and sends
	row := s.row(id)
	require.Equal(t, database.SessionConfigured, row.State, row.Reason)

	list := setUp()
	require.Len(t, list, 1)
	assert.Equal(t, row.DeviceID, list[0].DeviceID)
	assert.Empty(t, list[0].Hostname)

	version, err := json.Marshal(list[0].UpdatedAt)
	require.NoError(t, err)
	code, out := s.admin(http.MethodPut, fmt.Sprintf("/api/v1/devices/%d", row.DeviceID),
		`{"name":"Kitchen plug","updated_at":`+string(version)+`}`)
	require.Equal(t, http.StatusOK, code, out)

	d.mu.Lock()
	d.hostname = "shellyplug-s-123456"
	d.mu.Unlock()
	_, err = s.h.Service.ImportDeviceConfig(row.DeviceID)
	require.NoError(t, err)

	list = setUp()
	require.Len(t, list, 1)
	assert.Equal(t, []string{"Kitchen plug", "shellyplug-s-123456"}, []string{list[0].Name, list[0].Hostname})
}
