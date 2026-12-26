package gen1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/shelly"
)

// The stand-ins answer as the public Gen1 API reference says: the meters are the meters list of
// /status and total is in Watt-minutes. A meter without a total, such as the one of a Shelly 1, is
// no power reading.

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

// recordingDevice answers /status with body and 404 to anything else. The client keeps its default
// retries, and asked returns the paths it asked for.
func recordingDevice(t *testing.T, body string) (client *Client, asked func() []string) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path != "/status" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return NewClient(server.URL[len("http://"):]), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), paths...)
	}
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

// readings is what the API sends for a channel, without the time of the read.
func readings(t *testing.T, client *Client, channel int) map[string]any {
	t.Helper()
	energy, err := client.GetEnergyData(context.Background(), channel)
	require.NoError(t, err)
	sent := sentOn(t, energy)
	delete(sent, "timestamp")
	return sent
}

const plugMeter = `{"power":15.32,"overpower":0,"is_valid":true,"timestamp":1640995440,"counters":[0,0,0],"total":74040}`

const plugStatus = `{"meters":[` + plugMeter + `]}`

func TestGetEnergyData_ReadsTheMeterInStatus(t *testing.T) {
	// A Shelly 1PM has no /meter/0 page.
	client, asked := recordingDevice(t, plugStatus)

	sent := readings(t, client, 0)

	assert.Equal(t, 15.32, sent["power"])
	assert.InDelta(t, 1.234, sent["total"], 1e-9, "74040 Watt-minutes are 1.234 kWh")
	assert.Equal(t, []string{"/status"}, asked())
}

func TestGetEnergyData_SendsOnlyWhatTheMeterReports(t *testing.T) {
	client := meterDevice(t, map[string]string{"/status": plugStatus})

	assert.Equal(t, map[string]any{"power": 15.32, "total": 1.234}, readings(t, client, 0))
}

// The reference documents none of the three; a meter that reports them keeps them.
func TestGetEnergyData_KeepsVoltageCurrentAndPowerFactor(t *testing.T) {
	client := meterDevice(t, map[string]string{
		"/status": `{"meters":[{"power":1,"total":60000,"voltage":230.5,"current":0.5,"pf":0.9}]}`,
	})

	assert.Equal(t, map[string]any{"power": 1.0, "total": 1.0, "voltage": 230.5, "current": 0.5, "pf": 0.9},
		readings(t, client, 0))
}

func TestGetEnergyData_ZeroIsAReading(t *testing.T) {
	client := meterDevice(t, map[string]string{"/status": `{"meters":[{"power":0,"is_valid":true,"total":0}]}`})

	assert.Equal(t, map[string]any{"power": 0.0, "total": 0.0}, readings(t, client, 0))
}

func TestGetEnergyData_AMeterThatFailsItsSelfCheckStillAnswers(t *testing.T) {
	client := meterDevice(t, map[string]string{"/status": `{"meters":[{"power":2,"is_valid":false,"total":60000}]}`})

	assert.Equal(t, map[string]any{"power": 2.0, "total": 1.0}, readings(t, client, 0))
}

func TestGetEnergyData_ReadsTheChannelOfAnRGBW2(t *testing.T) {
	// An RGBW2 reports overpower as true or false, a plug as a number.
	client := meterDevice(t, map[string]string{"/status": `{"meters":[
		{"power":1,"overpower":false,"is_valid":true,"total":60000},
		{"power":2,"overpower":false,"is_valid":true,"total":120000},
		{"power":3,"overpower":false,"is_valid":true,"total":180000},
		{"power":4,"overpower":true,"is_valid":true,"total":240000}]}`})

	assert.Equal(t, map[string]any{"power": 4.0, "total": 4.0}, readings(t, client, 3))
}

func TestGetEnergyData_NoReading(t *testing.T) {
	for name, tc := range map[string]struct {
		status  string
		channel int
	}{
		"Shelly 1: a power the user set, no total": {`{"meters":[{"power":60,"is_valid":true}]}`, 0},
		"i3: no meters":            {`{"inputs":[{"input":0}]}`, 0},
		"a meter without values":   {`{"meters":[{"is_valid":false}]}`, 0},
		"a channel past the list":  {plugStatus, 1},
		"a channel below the list": {plugStatus, -1},
	} {
		t.Run(name, func(t *testing.T) {
			client, asked := recordingDevice(t, tc.status)

			_, err := client.GetEnergyData(context.Background(), tc.channel)

			assert.ErrorIs(t, err, shelly.ErrOperationNotSupported)
			assert.Equal(t, []string{"/status"}, asked())
		})
	}
}

func TestGetEnergyData_OtherFailuresStayFaults(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			t.Cleanup(server.Close)
			client := NewClient(server.URL[len("http://"):], WithRetry(0, 0))

			_, err := client.GetEnergyData(context.Background(), 0)

			require.Error(t, err)
			assert.False(t, errors.Is(err, shelly.ErrOperationNotSupported), "got %v", err)
			assert.Equal(t, status == http.StatusUnauthorized, errors.Is(err, shelly.ErrAuthRequired), "got %v", err)
		})
	}

	t.Run("a silent device", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		t.Cleanup(server.Close)
		client := NewClient(server.URL[len("http://"):], WithRetry(0, 0), WithTimeout(50*time.Millisecond))

		_, err := client.GetEnergyData(context.Background(), 0)

		require.Error(t, err)
		assert.False(t, errors.Is(err, shelly.ErrOperationNotSupported), "got %v", err)
		assert.True(t, shelly.IsUnanswered(err), "got %v", err)
	})
}

func TestGetStatus_MeterTotalIsWattHours(t *testing.T) {
	client := meterDevice(t, map[string]string{"/status": plugStatus})

	status, err := client.GetStatus(context.Background())

	require.NoError(t, err)
	require.Len(t, status.Meters, 1)
	assert.InDelta(t, 1234, status.Meters[0].Total, 1e-9, "74040 Watt-minutes are 1234 Wh")
}
