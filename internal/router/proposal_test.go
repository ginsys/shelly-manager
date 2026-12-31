package router

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ginsys/shelly-manager/internal/config"
)

const (
	runs      = `{"status":"running"}`
	keaOn     = `{"dhcpv4":{"general":{"enabled":"1","manual_config":"0"}}}`
	noLeases  = `{"total":0,"rows":[]}`
	ourMAC    = "02:00:00:00:00:01"
	otherMAC  = "02:00:00:00:00:02"
	farFuture = "4102444800"
)

// kea is what the stand-in answers to the five reads of a device's reservation.
type kea struct {
	subnets, general, status, reservations, leases string
}

func quietKea() kea {
	return kea{subnets: oneSubnet, general: keaOn, status: runs, reservations: noRows, leases: noLeases}
}

// deviceState asks a stand-in that fails the test on any call but the five reads.
func deviceState(t *testing.T, k kea, device Device) (State, Result, error) {
	t.Helper()
	_, state, result, err := deviceStateWith(t, k, device, func(*config.RouterConfig) {})
	return state, result, err
}

// deviceStateWith is deviceState with other settings, and gives the client it asked with.
func deviceStateWith(
	t *testing.T, k kea, device Device, change func(*config.RouterConfig),
) (*Client, State, Result, error) {
	t.Helper()
	answers := map[string]string{
		subnetPath: k.subnets, reservationPath: k.reservations,
		"/api/kea/dhcpv4/get": k.general, "/api/kea/service/status": k.status, "/api/kea/leases4/search": k.leases,
	}
	ca := newAuthority(t)
	server := ca.serve(t, func(w http.ResponseWriter, r *http.Request) {
		body, named := answers[r.URL.Path]
		if r.Method != http.MethodGet || !named || body == "" {
			t.Errorf("the router got %s %s, which it must not get", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, body)
	})
	configured := settings(t, server.URL, ca.pem())
	change(&configured)
	client, err := New(configured)
	if err != nil {
		t.Fatal(err)
	}
	if device.MAC == nil {
		device.MAC, _ = net.ParseMAC(ourMAC)
	}
	state, result, err := client.DeviceState(context.Background(), device)
	noSecrets(t, err)
	return client, state, result, err
}

// The stand-in's own address, 127.0.0.1, is the router's here. It is neither offered nor saved.
func TestTheRoutersOwnAddressIsNotFree(t *testing.T) {
	k := quietKea()
	k.subnets = `{"total":1,"rows":[{"uuid":"s1","subnet":"127.0.0.0/24","pools":""}]}`
	client, state, _, err := deviceStateWith(t, k, Device{Address: address("127.0.0.1"), Model: "SHSW-1"},
		func(c *config.RouterConfig) {
			c.Network, c.RangeStart, c.RangeEnd = "127.0.0.0/24", "127.0.0.1", "127.0.0.5"
		})
	if err != nil || state.Proposal == nil {
		t.Fatalf("DeviceState() = %+v, %v", state, err)
	}
	if got := state.Proposal.IP; got != address("127.0.0.2") {
		t.Errorf("proposed %v, want 127.0.0.2", got)
	}
	typed := Values{IP: address("127.0.0.1"), Description: state.Proposal.Description}
	if err := client.CheckSave(state, nil, typed); !errors.Is(err, ErrTaken) {
		t.Errorf("CheckSave() of the router's address = %v, want ErrTaken", err)
	}
}

func address(text string) netip.Addr {
	a, _ := netip.ParseAddr(text)
	return a
}

func reservationJSON(subnet, mac, ip, hostname, description string) string {
	return `{"subnet":"` + subnet + `","hw_address":"` + mac + `","ip_address":"` + ip +
		`","hostname":"` + hostname + `","description":"` + description + `"}`
}

func leaseJSON(mac, ip, state, expire, reserved string) string {
	return `{"address":"` + ip + `","hwaddr":"` + mac + `","state":` + state + `,"expire":` + expire +
		`,"is_reserved":` + reserved + `}`
}

func list(rows ...string) string {
	return `{"total":` + string(rune('0'+len(rows))) + `,"rows":[` + strings.Join(rows, ",") + `]}`
}

func plug() Device {
	return Device{
		Address: address("192.0.2.20"), Name: "Lamp", Description: "Hall", Hostname: "shellyplug-1",
		FirstHostname: "shellyplug-000001", Model: "SHPLG-S",
	}
}

func TestProposalForADeviceWithoutReservation(t *testing.T) {
	state, result, err := deviceState(t, quietKea(), plug())
	if err != nil || result != OK {
		t.Fatalf("DeviceState() = %q, %v", result, err)
	}
	if state.Reservation != nil || state.Block != "" || state.Proposal == nil {
		t.Fatalf("state = %+v", state)
	}
	want := Reservation{IP: address("192.0.2.20"), Hostname: "shellyplug-1",
		Description: "Lamp, Hall, shellyplug-000001, SHPLG-S"}
	if *state.Proposal != want {
		t.Errorf("proposal = %+v, want %+v", *state.Proposal, want)
	}
}

// The device's address is outside the range, so the lowest free one is proposed. 192.0.2.10 to .13 are
// each taken in another way; an expired lease and the device's own lease take nothing.
func TestProposalIsTheLowestFreeAddress(t *testing.T) {
	k := quietKea()
	k.reservations = list(reservationJSON("s1", otherMAC, "192.0.2.10", "", ""))
	k.leases = list(
		leaseJSON(otherMAC, "192.0.2.11", "0", farFuture, "[]"),
		leaseJSON("", "192.0.2.12", "1", farFuture, "[]"),
		leaseJSON(otherMAC, "192.0.2.14", "0", "1000", "[]"),
		leaseJSON(ourMAC, "192.0.2.200", "0", farFuture, "[]"),
	)
	device := plug()
	device.Others = []netip.Addr{address("192.0.2.13")}
	state, _, err := deviceState(t, k, device)
	if err != nil || state.Proposal == nil {
		t.Fatalf("DeviceState() = %+v, %v", state, err)
	}
	if got := state.Proposal.IP; got != address("192.0.2.14") {
		t.Errorf("proposed %v, want 192.0.2.14", got)
	}
	// The lease of its MAC says what the device has now, over the list.
	if state.Address != address("192.0.2.200") {
		t.Errorf("address now = %v, want the lease's", state.Address)
	}
}

// The lease of the device's own MAC does not make its address in use.
func TestOwnLeaseDoesNotCountAsInUse(t *testing.T) {
	k := quietKea()
	k.leases = list(leaseJSON(ourMAC, "192.0.2.25", "0", farFuture, "[]"))
	state, _, err := deviceState(t, k, plug())
	if err != nil || state.Proposal == nil || state.Proposal.IP != address("192.0.2.25") {
		t.Fatalf("DeviceState() = %+v, %v, want the address it holds", state.Proposal, err)
	}
}

func TestFreeAddresses(t *testing.T) {
	c := &Client{network: netip.MustParsePrefix("192.0.2.0/29"), first: address("192.0.2.0"), last: address("192.0.2.7")}
	taken := map[netip.Addr]bool{}
	if got := c.free(netip.Addr{}, taken); got != address("192.0.2.1") {
		t.Errorf("first = %v, want .1: the network address is none", got)
	}
	if got := c.free(address("192.0.2.7"), taken); got != address("192.0.2.1") {
		t.Errorf("with the device on the broadcast address = %v, want .1", got)
	}
	for _, last := range []string{"1", "2", "3", "4", "5", "6"} {
		taken[address("192.0.2."+last)] = true
	}
	if got := c.free(netip.Addr{}, taken); got.IsValid() {
		t.Errorf("a full range proposed %v", got)
	}
}

func TestExistingReservation(t *testing.T) {
	// Outside the range: its own address stays proposed. The device reports a name the router refuses.
	existing := reservationJSON("s1", "02-00-00-00-00-01", "192.0.2.90", "old-name", "old text")
	for name, tt := range map[string]struct {
		lease            string
		inEffect, usesIt bool
	}{
		"marked and held":       {leaseJSON(ourMAC, "192.0.2.90", "0", farFuture, `["hwaddr"]`), true, true},
		"held without the mark": {leaseJSON(ourMAC, "192.0.2.90", "0", farFuture, `[]`), false, true},
		"marked, another one":   {leaseJSON(ourMAC, "192.0.2.20", "0", farFuture, `["hwaddr"]`), false, false},
	} {
		k := quietKea()
		k.reservations, k.leases = list(existing), list(tt.lease)
		device := plug()
		device.Hostname = "living room"
		state, _, err := deviceState(t, k, device)
		if err != nil || state.Reservation == nil || state.Proposal == nil || state.Uses == nil {
			t.Fatalf("%s: DeviceState() = %+v, %v", name, state, err)
		}
		if state.InEffect != tt.inEffect || *state.Uses != tt.usesIt {
			t.Errorf("%s: in effect %v, uses %v", name, state.InEffect, *state.Uses)
		}
		if state.Proposal.IP != address("192.0.2.90") || state.Proposal.Hostname != "old-name" || !state.HostnameUnusable {
			t.Errorf("%s: proposal = %+v, unusable %v", name, *state.Proposal, state.HostnameUnusable)
		}
		if state.Reservation.Description != "old text" {
			t.Errorf("%s: description = %q", name, state.Reservation.Description)
		}
	}
}

// Without a lease of the device, the address of the list tells whether it has the reserved one.
func TestUsesByTheAddressOfTheList(t *testing.T) {
	k := quietKea()
	k.reservations = list(reservationJSON("s1", ourMAC, "192.0.2.20", "", ""))
	for text, want := range map[string]string{"192.0.2.20": "yes", "192.0.2.21": "no", "": "unknown"} {
		device := plug()
		device.Address = address(text)
		state, _, err := deviceState(t, k, device)
		if err != nil {
			t.Fatal(err)
		}
		got := "unknown"
		if state.Uses != nil {
			got = map[bool]string{true: "yes", false: "no"}[*state.Uses]
		}
		if got != want {
			t.Errorf("list address %q: uses = %s, want %s", text, got, want)
		}
	}
}

func TestReservationInAnotherNetworkIsShownAndLeft(t *testing.T) {
	k := quietKea()
	k.subnets = `{"total":2,"rows":[{"uuid":"s2","subnet":"198.51.100.0/24","pools":""},{"uuid":"s1","subnet":"192.0.2.0/24","pools":""}]}`
	k.reservations = list(reservationJSON("s2", ourMAC, "198.51.100.5", "", ""))
	state, _, err := deviceState(t, k, plug())
	if err != nil || state.Reservation != nil || state.Proposal == nil {
		t.Fatalf("DeviceState() = %+v, %v", state, err)
	}
	want := Elsewhere{Network: "198.51.100.0/24", IP: address("198.51.100.5")}
	if len(state.Elsewhere) != 1 || state.Elsewhere[0] != want {
		t.Errorf("elsewhere = %+v, want %+v", state.Elsewhere, want)
	}
}

func TestBlockedByTheRouter(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*kea)
		want   Block
	}{
		"Kea off": {func(k *kea) {
			k.general = strings.Replace(keaOn, `"enabled":"1"`, `"enabled":"0"`, 1)
			k.leases = ""
		}, KeaOff},
		"own file": {func(k *kea) {
			k.general = strings.Replace(keaOn, `"manual_config":"0"`, `"manual_config":"1"`, 1)
			k.leases = ""
		}, KeaOwnFile},
		"stopped": {func(k *kea) { k.status, k.leases = `{"status":"stopped"}`, "" }, KeaStopped},
		"a pool in the range": {func(k *kea) {
			k.subnets = `{"total":1,"rows":[{"uuid":"s1","subnet":"192.0.2.0/24","pools":"192.0.2.40-192.0.2.60"}]}`
		}, BadRange},
	} {
		k := quietKea()
		tt.change(&k)
		state, result, err := deviceState(t, k, plug())
		if err != nil || result != OK || state.Block != tt.want || state.Proposal != nil {
			t.Errorf("%s: %+v, %q, %v, want %q and no proposal", name, state, result, err, tt.want)
		}
	}
}

// A lease in any state but "expired and reclaimed" holds its address, and the device's own does not.
func TestLeaseStates(t *testing.T) {
	for name, tt := range map[string]struct {
		mac, state, want string
	}{
		"reclaimed":            {otherMAC, "2", "192.0.2.20"},
		"a state of its own":   {otherMAC, "3", "192.0.2.10"},
		"an unknown state":     {otherMAC, "9", "192.0.2.10"},
		"declined by someone":  {ourMAC, "1", "192.0.2.10"},
		"the device's, undone": {ourMAC, "3", "192.0.2.20"},
	} {
		k := quietKea()
		k.leases = list(leaseJSON(tt.mac, "192.0.2.20", tt.state, farFuture, "[]"))
		state, _, err := deviceState(t, k, plug())
		if err != nil || state.Proposal == nil || state.Proposal.IP != address(tt.want) {
			t.Errorf("%s: proposal %+v, %v, want %s", name, state.Proposal, err, tt.want)
		}
	}
}

// A reservation can hold no address, as one with only a host name does. It exists, and gets one.
func TestReservationWithoutAddress(t *testing.T) {
	k := quietKea()
	k.reservations = list(reservationJSON("s1", ourMAC, "", "lamp", ""))
	state, _, err := deviceState(t, k, plug())
	if err != nil || state.Reservation == nil || state.Proposal == nil || state.Uses != nil {
		t.Fatalf("DeviceState() = %+v, %v", state, err)
	}
	if state.Proposal.IP != address("192.0.2.20") {
		t.Errorf("proposed %v, want the address the device has", state.Proposal.IP)
	}
}

// A reservation that is matched by a client ID has no hardware address, and holds its address all the same.
func TestReservationByClientIDHoldsItsAddress(t *testing.T) {
	k := quietKea()
	k.reservations = list(reservationJSON("s1", "", "192.0.2.20", "", ""))
	state, _, err := deviceState(t, k, plug())
	if err != nil || state.Proposal == nil || state.Proposal.IP != address("192.0.2.10") {
		t.Fatalf("DeviceState() = %+v, %v", state.Proposal, err)
	}
}

// The list and the test of the router take no notice of a description; neither may one of another shape
// hide the reservation here.
func TestDescriptionOfAnotherShape(t *testing.T) {
	row := `{"subnet":"s1","hw_address":"` + ourMAC + `","ip_address":"192.0.2.30","hostname":"","description":7}`
	k := quietKea()
	k.reservations = list(row)
	state, _, err := deviceState(t, k, plug())
	if err != nil || state.Reservation == nil || state.Reservation.Description != "" {
		t.Fatalf("DeviceState() = %+v, %v", state.Reservation, err)
	}
	ca := newAuthority(t)
	server := ca.serve(t, standIn(t, oneSubnet, `{"rows":[`+row+`]}`))
	client, err := New(settings(t, server.URL, ca.pem()))
	if err != nil {
		t.Fatal(err)
	}
	reservations, result, err := client.Reservations(context.Background())
	if err != nil || result != OK || len(reservations) != 1 {
		t.Errorf("Reservations() = %+v, %q, %v", reservations, result, err)
	}
}

// Only a mark that names how the lease was matched says that Kea holds it as reserved.
func TestInEffectNeedsAMarkThatSaysSomething(t *testing.T) {
	for marks, want := range map[string]bool{
		`["hwaddr"]`: true, `["client_id"]`: true,
		`[null]`: false, `[false]`: false, `[""]`: false, `["other"]`: false, `"hwaddr"`: false,
	} {
		k := quietKea()
		k.reservations = list(reservationJSON("s1", ourMAC, "192.0.2.30", "", ""))
		k.leases = list(leaseJSON(ourMAC, "192.0.2.30", "0", farFuture, marks))
		state, _, err := deviceState(t, k, plug())
		if err != nil || state.InEffect != want {
			t.Errorf("marks %s: in effect %v, %v", marks, state.InEffect, err)
		}
	}
}

// An address that is reserved already needs no range.
func TestBadRangeLeavesAnExistingReservationToChange(t *testing.T) {
	k := quietKea()
	k.subnets = `{"total":1,"rows":[{"uuid":"s1","subnet":"192.0.2.0/24","pools":"192.0.2.40-192.0.2.60"}]}`
	k.reservations = list(reservationJSON("s1", ourMAC, "192.0.2.90", "", ""))
	state, _, err := deviceState(t, k, plug())
	if err != nil || state.Block != "" || state.Proposal == nil {
		t.Fatalf("DeviceState() = %+v, %v", state, err)
	}
}

// A mask with a leading zero is a network like any other, the set one too.
func TestSubnetWithAPaddedMaskIsRead(t *testing.T) {
	k := quietKea()
	k.subnets = `{"total":2,"rows":[{"uuid":"s2","subnet":"10.0.0.0/08","pools":""},{"uuid":"s1","subnet":"192.0.2.0/024","pools":""}]}`
	k.reservations = list(reservationJSON("s2", ourMAC, "10.0.0.5", "", ""))
	state, _, err := deviceState(t, k, plug())
	if err != nil || state.Proposal == nil {
		t.Fatalf("DeviceState() = %+v, %v, want a proposal", state, err)
	}
	if len(state.Elsewhere) != 1 || state.Elsewhere[0].Network != "10.0.0.0/8" {
		t.Errorf("elsewhere = %+v, want one in 10.0.0.0/8", state.Elsewhere)
	}
}

func TestDeviceStateUnreadable(t *testing.T) {
	for name, change := range map[string]func(*kea){
		"a cut lease list": func(k *kea) {
			k.leases = `{"total":2,"rows":[` + leaseJSON(otherMAC, "192.0.2.11", "0", farFuture, "[]") + `]}`
		},
		"no lease rows":            func(k *kea) { k.leases = `{"status":"failed"}` },
		"a lease without address":  func(k *kea) { k.leases = list(leaseJSON(otherMAC, "", "0", farFuture, "[]")) },
		"a lease of another shape": func(k *kea) { k.leases = `{"total":1,"rows":[7]}` },
		"no settings":              func(k *kea) { k.general = `{}` },
		"a status that is no JSON": func(k *kea) { k.status = `<html>` },
		"a lease without expiry": func(k *kea) {
			k.leases = list(`{"address":"192.0.2.20","hwaddr":"` + otherMAC + `","state":0}`)
		},
		"a lease with expiry null": func(k *kea) { k.leases = list(leaseJSON(otherMAC, "192.0.2.20", "0", "null", "[]")) },
		"a lease without state": func(k *kea) {
			k.leases = list(`{"address":"192.0.2.20","hwaddr":"` + otherMAC + `","expire":` + farFuture + `}`)
		},
		"no lease total":      func(k *kea) { k.leases = `{"rows":[]}` },
		"a lease total null":  func(k *kea) { k.leases = `{"total":null,"rows":[]}` },
		"a total and no rows": func(k *kea) { k.leases = `{"total":0,"rows":null}` },
		"no address in another network": func(k *kea) {
			k.reservations = list(reservationJSON("s2", otherMAC, "192.0.2", "", ""))
		},
		"an IPv6 address in another network": func(k *kea) {
			k.reservations = list(reservationJSON("s2", ourMAC, "2001:db8::1", "", ""))
		},
		"a lease total below the rows": func(k *kea) {
			k.leases = `{"total":-1,"rows":[]}`
		},
		"cut reservations":     func(k *kea) { k.reservations = `{"total":1,"rows":[]}` },
		"no reservation total": func(k *kea) { k.reservations = `{"rows":[]}` },
		"cut subnets": func(k *kea) {
			k.subnets = `{"total":2,"rows":[{"uuid":"s1","subnet":"192.0.2.0/24","pools":""}]}`
		},
		"a reservation without subnet beside a good one": func(k *kea) {
			k.reservations = list(reservationJSON("s1", otherMAC, "192.0.2.10", "", ""),
				`{"hw_address":"`+otherMAC+`","ip_address":"192.0.2.20"}`)
		},
		"a subnet row without network beside ours": func(k *kea) {
			k.subnets = `{"total":2,"rows":[{"uuid":"s1","subnet":"192.0.2.0/24","pools":""},{"uuid":"s3","pools":""}]}`
		},
		"a subnet row without id beside ours": func(k *kea) {
			k.subnets = `{"total":2,"rows":[{"uuid":"s1","subnet":"192.0.2.0/24","pools":""},{"subnet":"192.0.2.0/24"}]}`
		},
		"a subnet row of another shape": func(k *kea) {
			k.subnets = `{"total":2,"rows":[{"uuid":"s1","subnet":"192.0.2.0/24","pools":""},7]}`
		},
		"a hardware address that is none": func(k *kea) {
			k.reservations = list(reservationJSON("s1", "02:00:00", "192.0.2.10", "", ""))
		},
		"a leased address in another writing": func(k *kea) {
			k.leases = list(leaseJSON(otherMAC, "::ffff:192.0.2.20", "0", farFuture, "[]"))
		},
		"a reservation without address field": func(k *kea) {
			k.reservations = list(`{"subnet":"s1","hw_address":"` + otherMAC + `"}`)
		},
		"a reservation without hardware address field": func(k *kea) {
			k.reservations = list(`{"subnet":"s1","ip_address":"192.0.2.20"}`)
		},
		"a reserved address that is none": func(k *kea) {
			k.reservations = list(reservationJSON("s1", otherMAC, "192.0.2", "", ""))
		},
		"a reserved IPv6 address": func(k *kea) {
			k.reservations = list(reservationJSON("s1", ourMAC, "2001:db8::1", "", ""))
		},
		"a reserved address outside the network": func(k *kea) {
			k.reservations = list(reservationJSON("s1", ourMAC, "198.51.100.5", "", ""))
		},
	} {
		k := quietKea()
		change(&k)
		state, result, err := deviceState(t, k, plug())
		if err == nil || result != Unreadable || state.Proposal != nil {
			t.Errorf("%s: %q, %v, proposal %+v, want unreadable", name, result, err, state.Proposal)
		}
	}
}

func TestTextsOfAReservation(t *testing.T) {
	if got := description("Lamp\n\ttop", "", "  ", "SHPLG-S"); got != "Lamp  top, SHPLG-S" {
		t.Errorf("description = %q", got)
	}
	long := description(strings.Repeat("é", 200), "tail")
	if len(long) > maxDescription || !utf8.ValidString(long) || long != strings.Repeat("é", 127) {
		t.Errorf("a long description = %d bytes, %q", len(long), long)
	}
	for name, want := range map[string]bool{
		"shellyplug-1": true, "a_b.example.test": true, "": false, "living room": false, "a..b": false,
		strings.Repeat("a", 64): false, strings.Repeat("a.", 127) + "a": false,
	} {
		if validHostname(name) != want {
			t.Errorf("validHostname(%q) = %v", name, !want)
		}
	}
}
