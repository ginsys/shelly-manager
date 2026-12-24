package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/discovery"
)

// The add command probes one address: an IPv6 one is refused before the probe.
func TestDiscoverHostRefusesIPv6(t *testing.T) {
	service := NewService(createTestDB(t), createTestConfig())
	probed := 0
	service.probe = func(context.Context, string, time.Duration) (*discovery.ShellyDevice, error) {
		probed++
		return nil, nil
	}

	_, err := service.DiscoverHost("2001:db8::1", "")
	require.ErrorContains(t, err, "discovery scans IPv4 only")
	assert.Zero(t, probed)
}

// Discovery scans IPv4 only: an IPv6 entry is refused with a reason before anything is scanned.
func TestDiscoveryRefusesIPv6(t *testing.T) {
	db := createTestDB(t)
	service := NewService(db, createTestConfig())
	var scanned [][]string
	service.SetDiscoverFunc(func(_ context.Context, networks []string, _ time.Duration) ([]discovery.ShellyDevice, error) {
		scanned = append(scanned, networks)
		return nil, nil
	})

	for _, network := range []string{"2001:db8::/64", "2001:db8::1", "fe80::1%eth0/64", "::1/128"} {
		_, err := service.DiscoverDevicesReport(network)
		require.Error(t, err, network)
		assert.Contains(t, err.Error(), "discovery scans IPv4 only", network)
		assert.Contains(t, err.Error(), network)
	}

	// One IPv6 entry refuses the whole configured list, and the message names the setting.
	service.Config.Discovery.Networks = []string{"192.0.2.0/30", "2001:db8::/64"}
	for _, network := range []string{"auto", ""} {
		_, err := service.DiscoverDevicesReport(network)
		require.Error(t, err, network)
		assert.Contains(t, err.Error(), `"2001:db8::/64"`)
		assert.Contains(t, err.Error(), "discovery.networks")
	}
	assert.Empty(t, scanned)

	// A request for one IPv4 network still works.
	_, err := service.DiscoverDevicesReport("192.0.2.0/30")
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"192.0.2.0/30"}}, scanned)
}
