//go:build linux

package provisioning

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/netguard"
	"github.com/ginsys/shelly-manager/internal/testutil/dialguard"
)

// The card under test is "lo": a request bound to it reaches a loopback stand-in device and nothing else.
// wlan0 stands first in the list, so code that takes the first Wi-Fi card takes the wrong one.
const (
	deviceSSID  = "shelly1-AABBCC"
	ownName     = "shelly-provisioner-lo"
	ownUUID     = "11111111-2222-3333-4444-555555555555"
	ownerUUID   = "aaaaaaaa-0000-0000-0000-000000000001"
	twoCards    = "wlan0:wifi:connected\nlo:wifi:connected\neth0:ethernet:connected"
	createdLine = "Connection '" + ownName + "' (" + ownUUID + ") successfully added."
)

// oneCardStandIn is a stand-in nmcli that knows several cards and profiles. It uses shell builtins only,
// because PATH holds nothing else. It returns the call log path.
func oneCardStandIn(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	callLog := filepath.Join(dir, "calls.log")
	script := `#!/bin/sh
echo "$*" >> "$NMCLI_CALL_LOG"
case "$*" in
  "connection add"*|"connection up"*|"connection delete"*)
    if [ -n "$NMCLI_GROUP_LOG" ]; then
      read -r _ _ _ _ group _ < /proc/$$/stat
      echo "$2 $group" >> "$NMCLI_GROUP_LOG"
    fi ;;
esac
case "$*" in
  *"device status")
    if [ -n "$NMCLI_STATUS_HOLD" ]; then exec /bin/sleep 5; fi
    printf '%s\n' "$NMCLI_DEVICE_STATUS" ;;
  *"device wifi rescan"*) ;;
  *"device wifi list"*)
    if [ -n "$NMCLI_LIST_HOLD" ]; then exec /bin/sleep 5; fi
    printf '` + deviceSSID + `::70:6:2437\n' ;;
  *"connection add"*)
    case "$*" in *connection.uuid*) echo "Error: the UUID cannot be changed" >&2; exit 2 ;; esac
    if [ -n "$NMCLI_ADD_HOLD" ]; then while [ ! -e "$NMCLI_ADD_HOLD" ]; do :; done; fi
    printf '%s\n' "$NMCLI_ADD_OUTPUT" ;;
  "connection up"*) if [ -n "$NMCLI_UP_HOLD" ]; then exec /bin/sleep 5; fi ;;
  *"-f NAME,UUID connection show") printf '%s\n' "$NMCLI_PROFILES" ;;
  *"-f NAME connection show") printf '` + deviceSSID + `\n' ;;
  *"connection show --active") printf '%s\n' "$NMCLI_ACTIVE" ;;
  "-g connection.interface-name connection show uuid "*)
    for binding in $NMCLI_BINDINGS; do
      case "$binding" in "$6="*) printf '%s\n' "${binding#*=}" ;; esac
    done ;;
  "-g connection.stable-id connection show uuid "*)
    case " $NMCLI_OWNERS_OWN " in *" $6 "*) echo ;; *) echo shelly-provisioner ;; esac ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "nmcli"), []byte(script), 0o755))
	t.Setenv("PATH", dir)
	t.Setenv("NMCLI_CALL_LOG", callLog)
	t.Setenv("NMCLI_DEVICE_STATUS", twoCards)
	t.Setenv("NMCLI_ADD_OUTPUT", createdLine)
	t.Setenv("NMCLI_PROFILES", deviceSSID+":"+ownerUUID)
	t.Setenv("NMCLI_BINDINGS", ownerUUID+"=wlan0")
	t.Setenv("NMCLI_ACTIVE", deviceSSID+":802-11-wireless:activated")
	return callLog
}

func callLines(t *testing.T, callLog string) []string {
	t.Helper()
	return strings.Split(strings.TrimSpace(standInCalls(t, callLog)), "\n")
}

func quietLogger(t *testing.T) *logging.Logger {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	return logger
}

// standInDevice answers like a Shelly Gen1 in access-point mode. hook runs on the Wi-Fi settings request.
func standInDevice(t *testing.T, hook func(w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shelly" {
			_, _ = w.Write([]byte(`{"type":"SHSW-1"}`))
		}
		if r.URL.Path == "/settings/sta" && hook != nil {
			hook(w)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// runOnCard discovers and provisions one device with the card "lo".
func runOnCard(t *testing.T, ctx context.Context, device *httptest.Server) (*ProvisioningResult, error) {
	t.Helper()
	logger := quietLogger(t)
	network := NewLinuxNetworkInterface(logger, "lo")
	sp := NewShellyProvisioner(logger, network, "lo")
	manager := NewProvisioningManager(&config.Config{}, logger)
	manager.SetNetworkInterface(network)
	manager.SetDeviceProvisioner(sp)

	found, err := manager.DiscoverUnprovisionedDevices(ctx)
	require.NoError(t, err)
	require.Len(t, found, 1, "control: the stand-in lists one device network")
	found[0].IP = device.Listener.Addr().String()

	return manager.ProvisionDevice(ctx, found[0], ProvisioningRequest{SSID: "HomeNet", Password: "owner-secret"})
}

func deletes(lines []string) []string {
	var out []string
	for _, line := range lines {
		if strings.HasPrefix(line, "connection delete ") || strings.HasPrefix(line, "connection down ") {
			out = append(out, line)
		}
	}
	return out
}

// Check 2: every call is a listed read, or names the card or the agent's own profile.
func TestOneCard_ARunChangesTheNamedCardOnly(t *testing.T) {
	callLog := oneCardStandIn(t)

	_, err := runOnCard(t, context.Background(), standInDevice(t, nil))
	require.NoError(t, err)

	reads := []string{
		"-t -f DEVICE,TYPE,STATE device status",
		"-t -f SSID,SECURITY,SIGNAL,CHAN,FREQ device wifi list ifname lo",
		"-t -f NAME,UUID connection show",
		"-g connection.interface-name connection show uuid " + ownerUUID,
		"-g connection.stable-id connection show uuid " + ownerUUID,
	}
	lines := callLines(t, callLog)
	for _, line := range lines {
		words := strings.Fields(line)
		namesCard := slices.Contains(words, "ifname") && words[slices.Index(words, "ifname")+1] == "lo"
		if !slices.Contains(reads, line) && !namesCard && !slices.Contains(words, ownName) && !slices.Contains(words, ownUUID) {
			t.Errorf("a call that names neither the card nor the own profile: nmcli %s", line)
		}
		assert.NotContains(t, line, "owner-secret", "the owner's password is never an nmcli argument")
		assert.NotContains(t, line, "wlan0")
	}
	assert.Contains(t, lines, "device wifi rescan ifname lo")
	assert.Contains(t, lines, "connection up uuid "+ownUUID+" ifname lo")
}

// Check 3: the owner's profile with the device network's name is left alone.
func TestOneCard_AnOwnersProfileOfTheSameNameIsNotTouched(t *testing.T) {
	callLog := oneCardStandIn(t)
	// The owner's profile is down: code that brings a profile up by the network's name would take it.
	t.Setenv("NMCLI_ACTIVE", "")

	_, err := runOnCard(t, context.Background(), standInDevice(t, nil))
	assert.NoError(t, err)

	for _, line := range callLines(t, callLog) {
		for _, verb := range []string{"connection up ", "connection modify ", "connection delete ", "connection down ", "device wifi connect "} {
			if strings.HasPrefix(line, verb) {
				assert.NotContains(t, line, deviceSSID)
				assert.NotContains(t, line, ownerUUID)
			}
		}
	}
}

// Check 4: the device network never becomes the default route or the DNS server.
func TestOneCard_TheDeviceNetworkGetsNoDefaultRouteAndNoDNS(t *testing.T) {
	callLog := oneCardStandIn(t)

	_, err := runOnCard(t, context.Background(), standInDevice(t, nil))
	require.NoError(t, err)

	assert.Contains(t, callLines(t, callLog),
		"connection add save no type wifi ifname lo con-name "+ownName+" ssid "+deviceSSID+
			" autoconnect no connection.stable-id shelly-provisioner"+
			" ipv4.never-default yes ipv4.ignore-auto-routes yes ipv4.ignore-auto-dns yes"+
			" ipv4.route-metric 20000 ipv6.method disabled")
}

// Check 5: after a run, a failed run and a stop, the own profile is deleted and nothing else is.
func TestOneCard_TheOwnProfileIsRemovedAfterEveryRun(t *testing.T) {
	cases := []struct {
		name    string
		hook    func(cancel context.CancelFunc) func(http.ResponseWriter)
		wantErr bool
	}{
		{"success", func(context.CancelFunc) func(http.ResponseWriter) { return nil }, false},
		{"failed run", func(context.CancelFunc) func(http.ResponseWriter) {
			return func(w http.ResponseWriter) { w.WriteHeader(http.StatusInternalServerError) }
		}, true},
		{"stop signal", func(cancel context.CancelFunc) func(http.ResponseWriter) {
			return func(http.ResponseWriter) { cancel() }
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			callLog := oneCardStandIn(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			_, err := runOnCard(t, ctx, standInDevice(t, tc.hook(cancel)))
			if tc.wantErr && tc.name != "stop signal" {
				require.Error(t, err)
			}

			assert.Equal(t, []string{"connection delete uuid " + ownUUID}, deletes(callLines(t, callLog)))
		})
	}
}

// A killed agent's profile is removed by name only where it is bound to the named card.
func TestOneCard_ALeftoverIsRemovedOnlyFromTheNamedCard(t *testing.T) {
	callLog := oneCardStandIn(t)
	const onCard, onOther, unbound = "bbbbbbbb-0000-0000-0000-000000000001", "bbbbbbbb-0000-0000-0000-000000000002", "bbbbbbbb-0000-0000-0000-000000000003"
	// An owner's profile with the own name, on the named card, without the own stable id.
	const owners = "bbbbbbbb-0000-0000-0000-000000000004"
	t.Setenv("NMCLI_PROFILES", ownName+":"+owners+"\n"+ownName+":"+onCard+"\n"+ownName+":"+onOther+"\n"+ownName+":"+unbound+"\nHomeNet:"+ownerUUID)
	t.Setenv("NMCLI_BINDINGS", owners+"=lo "+onCard+"=lo "+onOther+"=wlan0 "+ownerUUID+"=lo")
	t.Setenv("NMCLI_OWNERS_OWN", owners)

	require.NoError(t, NewLinuxNetworkInterface(quietLogger(t), "lo").DisconnectFromNetwork(context.Background()))

	assert.Equal(t, []string{"connection delete uuid " + onCard}, deletes(callLines(t, callLog)))
}

// A stop during the add waits for it, so the profile it makes is known and removed.
func TestOneCard_AStopDuringTheAddStillRemovesTheProfile(t *testing.T) {
	callLog := oneCardStandIn(t)
	release := filepath.Join(t.TempDir(), "release")
	t.Setenv("NMCLI_ADD_HOLD", release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if calls, _ := os.ReadFile(callLog); strings.Contains(string(calls), "connection add") {
				break
			}
		}
		cancel()
		// An add that the stop ends is killed well within this time, and then prints no UUID.
		time.Sleep(500 * time.Millisecond)
		_ = os.WriteFile(release, nil, 0o600)
	}()

	err := NewLinuxNetworkInterface(quietLogger(t), "lo").ConnectToNetwork(ctx, deviceSSID)

	require.Error(t, err)
	assert.Equal(t, []string{"connection delete uuid " + ownUUID}, deletes(callLines(t, callLog)))
}

// A stop while the card joins the device's network says so: nmcli was ended, the device refused nothing.
func TestOneCard_AStopDuringTheJoinSaysTheRunWasStopped(t *testing.T) {
	callLog := oneCardStandIn(t)
	t.Setenv("NMCLI_UP_HOLD", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if calls, _ := os.ReadFile(callLog); strings.Contains(string(calls), "connection up") {
				break
			}
		}
		cancel()
	}()

	err := NewLinuxNetworkInterface(quietLogger(t), "lo").ConnectToNetwork(ctx, deviceSSID)

	require.ErrorIs(t, err, context.Canceled)
	assert.Contains(t, err.Error(), "the run was stopped")
	assert.Equal(t, []string{"connection delete uuid " + ownUUID}, deletes(callLines(t, callLog)))
}

// A stop during the card check before the join is a stop too, not a NetworkManager that does not answer.
func TestOneCard_AStopDuringTheCardCheckSaysTheRunWasStopped(t *testing.T) {
	callLog := oneCardStandIn(t)
	t.Setenv("NMCLI_STATUS_HOLD", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if calls, _ := os.ReadFile(callLog); strings.Contains(string(calls), "device status") {
				break
			}
		}
		cancel()
	}()

	err := NewLinuxNetworkInterface(quietLogger(t), "lo").ConnectToNetwork(ctx, deviceSSID)

	require.ErrorIs(t, err, context.Canceled)
	assert.Contains(t, err.Error(), "the run was stopped")
}

// The same for a stop during the scan.
func TestOneCard_AStopDuringTheScanSaysTheRunWasStopped(t *testing.T) {
	callLog := oneCardStandIn(t)
	t.Setenv("NMCLI_LIST_HOLD", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if calls, _ := os.ReadFile(callLog); strings.Contains(string(calls), "device wifi list") {
				break
			}
		}
		cancel()
	}()

	_, err := NewLinuxNetworkInterface(quietLogger(t), "lo").GetAvailableNetworks(ctx)

	require.ErrorIs(t, err, context.Canceled)
	assert.Contains(t, err.Error(), "the run was stopped")
}

// A Ctrl-C signals the whole process group of the terminal, so the add and the delete run in their own.
func TestOneCard_AddAndDeleteRunOutsideTheProcessGroup(t *testing.T) {
	oneCardStandIn(t)
	groupLog := filepath.Join(t.TempDir(), "groups.log")
	t.Setenv("NMCLI_GROUP_LOG", groupLog)

	_, err := runOnCard(t, context.Background(), standInDevice(t, nil))
	require.NoError(t, err)

	logged, err := os.ReadFile(groupLog)
	require.NoError(t, err)
	groups := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(logged)), "\n") {
		verb, group, _ := strings.Cut(line, " ")
		groups[verb] = group
	}
	own := strconv.Itoa(syscall.Getpgrp())
	assert.Equal(t, own, groups["up"], "control: a call left in the group reads as the test's own group")
	for _, verb := range []string{"add", "delete"} {
		assert.NotEmpty(t, groups[verb], verb)
		assert.NotEqual(t, own, groups[verb], verb)
	}
}

// When add succeeds and prints no UUID, or is stopped half way, the run fails and the profile is removed.
func TestOneCard_AnAddWithoutAUUIDFailsAndCleansUp(t *testing.T) {
	callLog := oneCardStandIn(t)
	const left = "cccccccc-0000-0000-0000-000000000001"
	t.Setenv("NMCLI_ADD_OUTPUT", "Connection added.")
	t.Setenv("NMCLI_PROFILES", ownName+":"+left)
	t.Setenv("NMCLI_BINDINGS", left+"=lo")
	logger := quietLogger(t)
	sp := NewShellyProvisioner(logger, NewLinuxNetworkInterface(logger, "lo"), "lo")

	err := sp.ConnectToDeviceAP(context.Background(),
		&UnprovisionedDevice{SSID: deviceSSID, IP: standInDevice(t, nil).Listener.Addr().String()})

	require.Error(t, err)
	lines := callLines(t, callLog)
	// The stand-in keeps listing the profile: one delete before the add, and one after the failed add.
	assert.Equal(t, []string{"connection delete uuid " + left, "connection delete uuid " + left}, deletes(lines))
	for _, line := range lines {
		assert.False(t, strings.HasPrefix(line, "connection up "), "nothing is brought up: %s", line)
	}
}

// Check 7: a name that is missing, or is no Wi-Fi card, is an error that names it.
func TestOneCard_AWrongCardNameIsAnErrorThatNamesIt(t *testing.T) {
	for _, card := range []string{"wlan9", "eth0"} {
		t.Run(card, func(t *testing.T) {
			callLog := oneCardStandIn(t)
			network := NewLinuxNetworkInterface(quietLogger(t), card)

			assert.Contains(t, network.GetInterfaceInfo().Problem(), card)
			_, err := network.GetAvailableNetworks(context.Background())

			require.Error(t, err)
			assert.Contains(t, err.Error(), card)
			assert.NotContains(t, standInCalls(t, callLog), "wifi")
		})
	}
}

// Check 1, the library half: with no card named, nothing picks one.
func TestOneCard_NoCardNamedIsAProblem(t *testing.T) {
	callLog := oneCardStandIn(t)
	network := NewLinuxNetworkInterface(quietLogger(t), "")

	assert.Contains(t, network.GetInterfaceInfo().Problem(), "network.interface")
	_, err := network.GetAvailableNetworks(context.Background())
	require.Error(t, err)
	_, statErr := os.Stat(callLog)
	assert.True(t, os.IsNotExist(statErr), "nmcli is not called at all")
}

// Requests to the device leave through the named card, and only through it.
func TestOneCard_DeviceRequestsUseTheNamedCard(t *testing.T) {
	for _, tc := range []struct {
		card    string
		wantHit bool
	}{{"lo", true}, {"no-such-card0", false}} {
		t.Run(tc.card, func(t *testing.T) {
			var hit atomic.Bool
			device := standInDevice(t, func(http.ResponseWriter) { hit.Store(true) })
			sp := NewShellyProvisioner(quietLogger(t), nil, tc.card)

			err := sp.ConfigureWiFi(context.Background(),
				UnprovisionedDevice{Generation: 1, IP: device.Listener.Addr().String()}, ProvisioningRequest{SSID: "HomeNet"})

			assert.Equal(t, tc.wantHit, err == nil, "error: %v", err)
			assert.Equal(t, tc.wantHit, hit.Load())
		})
	}
}

// The bound transport still dials through the test guard. "lo" cannot leave the host either way.
func TestOneCard_TheTestGuardStillSeesABoundDial(t *testing.T) {
	sp := NewShellyProvisioner(quietLogger(t), nil, "lo")
	captured := dialguard.Capture()

	err := sp.ConfigureWiFi(context.Background(), UnprovisionedDevice{Generation: 1, IP: "192.0.2.1"}, ProvisioningRequest{SSID: "HomeNet"})
	refusals := captured()

	require.Error(t, err)
	require.Len(t, refusals, 1)
	assert.Contains(t, refusals[0], "192.0.2.1:80")
}

// stoppingCard connects, and the run is stopped at that moment.
type stoppingCard struct {
	NetworkInterface
	stop context.CancelFunc
}

func (c stoppingCard) ConnectToNetwork(context.Context, string) error {
	c.stop()
	return nil
}

// A stop during a connect says so. It is not the device that gave no answer.
func TestConnectToDeviceAP_AStoppedRunSaysItWasStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sp := NewShellyProvisioner(quietLogger(t), stoppingCard{stop: cancel}, "")

	err := sp.ConnectToDeviceAP(ctx, &UnprovisionedDevice{SSID: deviceSSID, IP: standInDevice(t, nil).Listener.Addr().String()})

	require.ErrorIs(t, err, context.Canceled)
	assert.Contains(t, err.Error(), "the run was stopped")
	assert.NotContains(t, err.Error(), "no usable answer")
	// A device that is too slow is still a device with no answer.
	assert.Contains(t, sendError(context.DeadlineExceeded).Error(), "no usable answer in time")
}

// Every other client dials as before: without a named device the dialer is the zero one.
func TestOneCard_OtherDialsAreNotBound(t *testing.T) {
	assert.Equal(t, &net.Dialer{}, netguard.Dialer(context.Background()))
}

// A device can echo what it was sent, in a body or a header, so nothing it sent reaches the error text.
func TestOneCard_AnErrorCarriesNothingTheDeviceSent(t *testing.T) {
	const echoed = "owner-secret"
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reboot" || r.URL.Path == "/shelly" {
			// An address the HTTP client cannot parse, so its own error quotes it.
			w.Header().Set("Location", "http://[::1]:"+echoed)
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(echoed))
	}))
	defer device.Close()
	sp := NewShellyProvisioner(quietLogger(t), nil, "lo")
	target := UnprovisionedDevice{Generation: 1, IP: device.Listener.Addr().String()}

	err := sp.ConfigureWiFi(context.Background(), target, ProvisioningRequest{SSID: "HomeNet", Password: echoed})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "400")
	assert.NotContains(t, err.Error(), echoed)

	err = sp.RebootDevice(context.Background(), target)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), echoed)

	// The first request of a connect goes another way through the code.
	_, err = sp.askGeneration(context.Background(), target.IP)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), echoed)

	// A network error of this host is still named.
	device.Close()
	err = sp.RebootDevice(context.Background(), target)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connect")
}
