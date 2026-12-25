package gen1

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

// The stand-ins answer as the public Gen1 API reference says: /meter/<n> has power, is_valid,
// timestamp, counters and total, and total is in Watt-minutes. A device with no meter at that
// address answers 404.

// meterDevice answers every path in answers with its body, and 404 to anything else.
func meterDevice(t *testing.T, answers map[string]string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := answers[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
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

const plugMeter = `{"power":15.32,"is_valid":true,"timestamp":1640995440,"counters":[0,0,0],"total":74040}`

func TestGetEnergyData_TotalIsWattMinutes(t *testing.T) {
	client := meterDevice(t, map[string]string{"/meter/0": plugMeter})

	energy, err := client.GetEnergyData(context.Background(), 0)

	require.NoError(t, err)
	assert.InDelta(t, 1.234, sentOn(t, energy)["total"], 1e-9, "74040 Watt-minutes are 1.234 kWh")
}

func TestGetEnergyData_LeavesOutWhatTheDeviceDoesNotReport(t *testing.T) {
	client := meterDevice(t, map[string]string{"/meter/0": plugMeter})

	energy, err := client.GetEnergyData(context.Background(), 0)

	require.NoError(t, err)
	sent := sentOn(t, energy)
	for _, name := range []string{"voltage", "current", "pf", "total_returned"} {
		assert.NotContains(t, sent, name)
	}
	assert.Equal(t, 15.32, sent["power"])
}

func TestGetEnergyData_NoMeterAtTheAddress(t *testing.T) {
	client := meterDevice(t, map[string]string{"/meter/0": plugMeter})

	_, err := client.GetEnergyData(context.Background(), 1)

	assert.True(t, errors.Is(err, shelly.ErrOperationNotSupported), "got %v", err)
}

func TestGetEnergyData_AnswerWithoutAReading(t *testing.T) {
	client := meterDevice(t, map[string]string{"/meter/0": `{"is_valid":false}`})

	_, err := client.GetEnergyData(context.Background(), 0)

	assert.True(t, errors.Is(err, shelly.ErrOperationNotSupported), "got %v", err)
}

func TestGetEnergyData_AnotherStatusStaysAFault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL[len("http://"):], WithRetry(0, 0))

	_, err := client.GetEnergyData(context.Background(), 0)

	require.Error(t, err)
	assert.False(t, errors.Is(err, shelly.ErrOperationNotSupported), "got %v", err)
}

func TestGetStatus_MeterTotalIsWattHours(t *testing.T) {
	client := meterDevice(t, map[string]string{"/status": `{"meters":[` + plugMeter + `]}`})

	status, err := client.GetStatus(context.Background())

	require.NoError(t, err)
	require.Len(t, status.Meters, 1)
	assert.InDelta(t, 1234, status.Meters[0].Total, 1e-9, "74040 Watt-minutes are 1234 Wh")
}
