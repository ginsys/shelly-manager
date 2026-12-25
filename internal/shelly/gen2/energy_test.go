package gen2

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/shelly"
)

// The stand-ins answer as the public Gen2 API reference says: the Switch status names apower,
// voltage, current, pf, aenergy and ret_aenergy "if applicable", the energy totals are in
// Watt-hours, and error -105 is an instance that does not exist.

// rpcDevice answers every RPC call with status 200 and the given member of the response frame.
func rpcDevice(t *testing.T, member, value string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":1,"` + member + `":` + value + `}`))
	}))
	t.Cleanup(server.Close)
	return NewClient(server.URL[len("http://"):], WithRetry(0, 0))
}

// sentOn is v as the API sends it.
func sentOn(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var sent map[string]any
	require.NoError(t, json.Unmarshal(raw, &sent))
	return sent
}

const meteredSwitch = `{"id":0,"source":"init","output":true,"apower":25.5,"voltage":230.0,` +
	`"current":0.11,"pf":0.9,"aenergy":{"total":12345},"ret_aenergy":{"total":500}}`

func TestGetEnergyData_TotalsOfAMeteredSwitch(t *testing.T) {
	client := rpcDevice(t, "result", meteredSwitch)

	energy, err := client.GetEnergyData(context.Background(), 0)

	require.NoError(t, err)
	sent := sentOn(t, energy)
	assert.InDelta(t, 12.345, sent["total"], 1e-9)
	assert.InDelta(t, 0.5, sent["total_returned"], 1e-9)
	assert.Equal(t, 0.9, sent["pf"])
	assert.NotEqual(t, "0001-01-01T00:00:00Z", sent["timestamp"])
}

func TestGetEnergyData_LeavesOutWhatTheDeviceDoesNotReport(t *testing.T) {
	client := rpcDevice(t, "result", `{"id":0,"output":true,"apower":0}`)

	energy, err := client.GetEnergyData(context.Background(), 0)

	require.NoError(t, err)
	sent := sentOn(t, energy)
	for _, name := range []string{"voltage", "current", "pf", "total", "total_returned"} {
		assert.NotContains(t, sent, name)
	}
	assert.Equal(t, 0.0, sent["power"], "a reported zero is a reading")
}

func TestGetEnergyData_NoReading(t *testing.T) {
	answers := map[string][2]string{
		"a switch with no power fields": {"result", `{"id":0,"source":"init","output":true,"temperature":{"tC":40}}`},
		"no such switch":                {"error", `{"code":-105,"message":"Argument 'id', value 0 not found!"}`},
		"no such method":                {"error", `{"code":-32601,"message":"Method not found"}`},
		"no handler":                    {"error", `{"code":404,"message":"No handler for Switch.GetStatus"}`},
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			client := rpcDevice(t, answer[0], answer[1])

			_, err := client.GetEnergyData(context.Background(), 0)

			assert.True(t, errors.Is(err, shelly.ErrOperationNotSupported), "got %v", err)
		})
	}
}

func TestGetEnergyData_OtherFailuresStayFaults(t *testing.T) {
	t.Run("another RPC error", func(t *testing.T) {
		client := rpcDevice(t, "error", `{"code":-103,"message":"Invalid argument"}`)

		_, err := client.GetEnergyData(context.Background(), 0)

		require.Error(t, err)
		assert.False(t, errors.Is(err, shelly.ErrOperationNotSupported), "got %v", err)
	})
	for name, answer := range map[string][2]string{
		"a null result": {"result", `null`},
		"no result":     {"src", `"shellyplus1"`},
	} {
		t.Run(name, func(t *testing.T) {
			client := rpcDevice(t, answer[0], answer[1])

			_, err := client.GetEnergyData(context.Background(), 0)

			require.Error(t, err)
			assert.False(t, errors.Is(err, shelly.ErrOperationNotSupported), "got %v", err)
		})
	}
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			t.Cleanup(server.Close)
			client := NewClient(server.URL[len("http://"):], WithRetry(0, 0))

			_, err := client.GetEnergyData(context.Background(), 0)

			require.Error(t, err)
			assert.False(t, errors.Is(err, shelly.ErrOperationNotSupported), "got %v", err)
		})
	}
}
