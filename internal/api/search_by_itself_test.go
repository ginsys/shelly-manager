package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
)

// The work of a search by itself is waited for as that of a button's search is, so a stop ends it
// the same way.
func TestSearchByItself_RunsAsBackgroundWork(t *testing.T) {
	h := settingsReadHandler(t, "")
	h.Service.Config.Discovery.Automatic = true
	release, scanning := make(chan struct{}), make(chan struct{})
	h.Service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		close(scanning)
		<-release
		return nil, nil
	})

	h.StartDueSearch()
	<-scanning
	waited := make(chan struct{})
	go func() {
		h.WaitBackground()
		close(waited)
	}()
	select {
	case <-waited:
		t.Error("nothing waits for the running search")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	<-waited

	last, err := h.Service.LastDeviceSearch()
	require.NoError(t, err)
	assert.Equal(t, database.SearchDone, last.Status(time.Now()))
}

// The line of the last check of all devices stays when a search by itself runs after it.
func TestSearchByItself_KeepsTheLineOfTheLastCheck(t *testing.T) {
	handler, db := checkHandler(t)
	address := readOnlyDevice(t, 1, "68C63A000001", "made-up a")
	deviceAt(t, db, address, "68C63A000001")
	checkAll(t, handler)

	handler.Service.Config.Discovery.Automatic = true
	handler.Service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		return []discovery.ShellyDevice{{ID: "made-up a", IP: address, MAC: "68C63A000001", Model: "SHPLG-S",
			Generation: 1, Discovered: time.Now()}}, nil
	})
	handler.StartDueSearch()
	handler.WaitBackground()

	after := runState(t, handler)
	require.NotNil(t, after.LastSearchAt, "control: a search ran by itself")
	require.NotNil(t, after.LastCheck)
	assert.False(t, after.LastCheck.EndedAt.IsZero())
	assert.Equal(t, 1, after.LastCheck.Found)
	assert.Zero(t, after.LastCheck.Problems)
}

// ginsys/shelly-manager#1126: the state of the search by itself, and its switch.
func TestSearchByItself_StateAndSwitch(t *testing.T) {
	h := settingsReadHandler(t, "")
	db := h.DB.GetDB()
	state := func() (answer deviceSearchState) {
		var envelope struct{ Data deviceSearchState }
		require.NoError(t, json.Unmarshal([]byte(searchState(t, h)), &envelope))
		return envelope.Data
	}
	set := func(body string) (int, string) {
		w := serve(h.SetSearchByItself, http.MethodPut, "/api/v1/discover/automatic", "", body)
		return w.Code, w.Body.String()
	}

	// A server with discovery.automatic false has no switch to show or to set.
	assert.Nil(t, state().Automatic)
	code, body := set(`{"enabled":false}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "discovery.automatic")

	h.Service.Config.Discovery.Automatic = true
	first := state()
	require.NotNil(t, first.Automatic)
	assert.True(t, *first.Automatic)
	assert.Nil(t, first.LastChange)
	assert.Nil(t, first.LastCheck)
	assert.Nil(t, first.LastSearchAt)

	code, body = set(`{}`)
	assert.Equal(t, http.StatusBadRequest, code, body)
	code, body = set(`{"enabled":false}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.False(t, *state().Automatic)

	at := time.UnixMilli(1_800_000_000_000)
	require.NoError(t, database.SaveSearchFinished(db, at))
	moved := []database.MovedDevice{{Name: "made-up b", From: "192.0.2.2", To: "192.0.2.3"}}
	require.NoError(t, database.SaveSearchChange(db, at, nil, moved))
	// A finished check, and a search after it.
	check := &database.DeviceSearch{RunID: "check", Phase: database.SearchChecking, Found: 4,
		Problems: []database.SearchProblem{{DeviceID: 1, Reason: database.ProblemNoAnswer}}}
	claimed, err := database.ClaimDeviceSearch(db, check, at)
	require.NoError(t, err)
	require.True(t, claimed)
	_, err = database.SaveLastCheck(db, check, at)
	require.NoError(t, err)
	claimed, err = database.ClaimDeviceSearch(db, &database.DeviceSearch{RunID: "search"}, at.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, claimed)

	after := state()
	require.NotNil(t, after.LastCheck)
	assert.Equal(t, &lastCheck{EndedAt: at.UTC(), Found: 4, Problems: 1}, after.LastCheck)
	assert.Equal(t, &lastChange{At: at.UTC(), New: []string{}, Moved: moved}, after.LastChange)
	require.NotNil(t, after.LastSearchAt)
	assert.Equal(t, at.UTC(), *after.LastSearchAt)
}
