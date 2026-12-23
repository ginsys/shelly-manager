package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
)

// The device address becomes the host of a URL that the server requests, so a create, and an update
// that changes it, take a host only (ginsys/shelly-manager#950).

var refusedAddresses = map[string]string{
	"a path":                      "192.0.2.10/settings",
	"a query":                     "192.0.2.10?a=1",
	"a fragment":                  "192.0.2.10#a",
	"a user part":                 "user@192.0.2.10",
	"a scheme":                    "http://192.0.2.10",
	"an inner space":              "192.0.2.10 x",
	"a leading space":             " 192.0.2.10",
	"a second line":               "192.0.2.10\nexample.com",
	"a leading dash":              "-host.example.com",
	"empty":                       "",
	"an octet above 255":          "192.168.1.300",
	"a bare IPv6 address":         "2001:db8::1",
	"port 0":                      "192.0.2.10:0",
	"text between bracket, colon": "[2001:db8::1]x:80",
}

func addressBody(t *testing.T, address string) string {
	t.Helper()
	body, err := json.Marshal(database.Device{
		IP: address, MAC: "AA:BB:CC:DD:EE:01", Type: "Test Device", Name: "Renamed",
	})
	require.NoError(t, err)
	return string(body)
}

// storedDevice adds a device with the address as the database takes it, unchecked.
func storedDevice(t *testing.T, h *Handler, address string) *database.Device {
	t.Helper()
	device := &database.Device{
		IP: address, MAC: "AA:BB:CC:DD:EE:01", Type: "Test Device", Name: "Before", Settings: `{}`,
	}
	require.NoError(t, h.DB.AddDevice(device))
	return device
}

func putAddress(t *testing.T, h *Handler, device *database.Device, body string) (int, string, string) {
	t.Helper()
	w := serve(h.UpdateDevice, "PUT", "/api/v1/devices/"+idString(device), idString(device), body)
	code := ""
	if w.Code == http.StatusBadRequest {
		code = errorCode(t, w)
	}
	return w.Code, code, w.Body.String()
}

func TestAddDevice_RefusesAnAddressThatIsNotAHost(t *testing.T) {
	for name, address := range refusedAddresses {
		t.Run(name, func(t *testing.T) {
			h, cleanup := typedHandler(t)
			defer cleanup()
			p := withProbe(t, 2, nil)

			w := serve(h.AddDevice, "POST", "/api/v1/devices", "", addressBody(t, address))

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Equal(t, "VALIDATION_FAILED", errorCode(t, w))
			assert.EqualValues(t, 0, p.calls.Load(), "the device is not asked")
			devices, err := h.DB.GetDevices()
			require.NoError(t, err)
			assert.Empty(t, devices, "no row is stored")
		})
	}
}

func TestUpdateDevice_RefusesAChangeToABadAddress(t *testing.T) {
	bodies := map[string]string{
		"no ip member": `{"mac":"AA:BB:CC:DD:EE:01","type":"Test Device","name":"Renamed"}`,
	}
	for name, address := range refusedAddresses {
		bodies[name] = addressBody(t, address)
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			h, cleanup := typedHandler(t)
			defer cleanup()
			device := storedDevice(t, h, "192.0.2.11")

			status, code, answer := putAddress(t, h, device, body)

			require.Equal(t, http.StatusBadRequest, status, answer)
			assert.Equal(t, "VALIDATION_FAILED", code)
			stored, err := h.DB.GetDevice(device.ID)
			require.NoError(t, err)
			assert.Equal(t, "192.0.2.11", stored.IP)
			assert.Equal(t, "Before", stored.Name, "the refused update saves nothing")
		})
	}
}

func TestDeviceRoutes_AcceptAHostAddress(t *testing.T) {
	for name, address := range map[string]string{
		"IPv4":                         "192.0.2.10",
		"a host name":                  "shelly-kitchen.lan",
		"a host name with a port":      "shelly-kitchen.lan:8080",
		"IPv4 with a port":             "127.0.0.1:1",
		"bracketed IPv6":               "[2001:db8::1]",
		"bracketed IPv6 with its port": "[2001:db8::1]:8080",
	} {
		t.Run("create: "+name, func(t *testing.T) {
			h, cleanup := typedHandler(t)
			defer cleanup()
			withProbe(t, 2, nil)

			w := serve(h.AddDevice, "POST", "/api/v1/devices", "", addressBody(t, address))

			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		})
		t.Run("update: "+name, func(t *testing.T) {
			h, cleanup := typedHandler(t)
			defer cleanup()
			device := storedDevice(t, h, "192.0.2.11")

			status, _, answer := putAddress(t, h, device, addressBody(t, address))

			require.Equal(t, http.StatusOK, status, answer)
			stored, err := h.DB.GetDevice(device.ID)
			require.NoError(t, err)
			assert.Equal(t, address, stored.IP)
		})
	}
}

// A row that already holds a bad or an empty address stays editable while the address stays as it is.
func TestUpdateDevice_AnUnchangedAddressIsNotChecked(t *testing.T) {
	for name, address := range map[string]string{
		"empty":               "",
		"not a host":          "not a host!",
		"a bare IPv6 address": "2001:db8::1",
	} {
		t.Run(name, func(t *testing.T) {
			h, cleanup := typedHandler(t)
			defer cleanup()
			device := storedDevice(t, h, address)

			status, _, answer := putAddress(t, h, device, addressBody(t, address))

			require.Equal(t, http.StatusOK, status, answer)
			stored, err := h.DB.GetDevice(device.ID)
			require.NoError(t, err)
			assert.Equal(t, address, stored.IP)
			assert.Equal(t, "Renamed", stored.Name)
		})
	}
}
