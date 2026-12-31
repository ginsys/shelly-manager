package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The reads that only a device's reservation needs.
const (
	generalPath = "/api/kea/dhcpv4/get"
	statusPath  = "/api/kea/service/status"
	leasesPath  = "/api/kea/leases4/search"
)

// Block is why the router takes no reservation as it stands.
type Block string

const (
	KeaOff     Block = "kea_off"
	KeaOwnFile Block = "kea_own_file"
	KeaStopped Block = "kea_stopped"
	// BadRange says that no new address can be chosen: the set range leaves the network or meets a pool.
	BadRange Block = "range_unusable"
)

// Device is what is known of the device that an address is reserved for.
type Device struct {
	MAC net.HardwareAddr
	// Address is where the device list has it, and the zero Addr where that is no IPv4 address.
	Address netip.Addr
	// Name, Description, Hostname, FirstHostname and Model make the texts of a reservation.
	Name, Description, Hostname, FirstHostname, Model string
	// Others are the addresses of the other devices of the list.
	Others []netip.Addr
}

// Elsewhere is a reservation of the device in another network of the router.
type Elsewhere struct {
	Network string
	IP      netip.Addr
}

// State is what the router holds for one device, and what a person can save.
type State struct {
	Block Block
	// Reservation is the device's reservation in the set network, nil where it has none.
	Reservation *Reservation
	Elsewhere   []Elsewhere
	// Proposal is nil where Block says why nothing can be saved. Its IP is the zero Addr where the range
	// has no free address.
	Proposal *Reservation
	// HostnameUnusable says that the device reports a host name that the router does not take.
	HostnameUnusable bool
	// Address is what the device has now: the lease of its MAC, else the address of the list.
	Address netip.Addr
	// InEffect is true where the running service marks the lease of the device as reserved and it holds
	// the reserved address. False says nothing: the router has no call that does. Known limit: the mark
	// names no address, so true is wrong where a running reservation with another address was changed to
	// the address of the device's old lease and not applied.
	InEffect bool
	// Uses says whether the device has the reserved address; nil where nothing tells.
	Uses        *bool
	First, Last netip.Addr

	// What a save needs of the same reading.
	subnetID, reservationID string
	taken                   map[netip.Addr]bool
	rangeUsable             bool
}

type leaseRow struct {
	Address string `json:"address"`
	MAC     string `json:"hwaddr"`
	// State is 0 for a lease that is held, 1 for an address that a client found taken, 2 for one that ran
	// out and was taken back.
	State    *int            `json:"state"`
	Expire   *int64          `json:"expire"`
	Reserved json.RawMessage `json:"is_reserved"`
}

type lease struct {
	ip netip.Addr
	// mine says that the address does not count as in use for this device, held that the device has it.
	mine, held bool
	expire     int64
	reserved   bool
}

// heldRow is a reservation as a proposal reads it: every field that could hide an address must be there.
type heldRow struct {
	UUID     string  `json:"uuid"`
	Subnet   string  `json:"subnet"`
	MAC      *string `json:"hw_address"`
	IP       *string `json:"ip_address"`
	Hostname string  `json:"hostname"`
	// Description stays raw, so that one of another shape hides no reservation.
	Description json.RawMessage `json:"description"`
}

// whole reads a list of the router and refuses a cut one: what it leaves out could hold an address.
func whole[T any](ctx context.Context, c *Client, path string) ([]T, Result, error) {
	var answer struct {
		Total *int `json:"total"`
		Rows  []T  `json:"rows"`
	}
	if result, err := c.object(ctx, path, &answer); err != nil {
		return nil, result, err
	}
	if answer.Rows == nil || answer.Total == nil || *answer.Total != len(answer.Rows) {
		return nil, Unreadable, fmt.Errorf("%s: the answer is not the whole list", path)
	}
	return answer.Rows, OK, nil
}

// DeviceState reads the router and says what it holds for the device and what could be saved. Nothing is
// written. The result is OK where there is no error.
func (c *Client) DeviceState(ctx context.Context, device Device) (State, Result, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	state := State{Address: device.Address, First: c.first, Last: c.last}

	subnets, result, err := whole[json.RawMessage](ctx, c, subnetsPath)
	if err != nil {
		return state, result, err
	}
	// A row nobody can read could be of the set network, with a pool of its own and reservations.
	ownSubnet := map[string]bool{}
	for _, raw := range subnets {
		var row struct {
			UUID   string `json:"uuid"`
			Subnet string `json:"subnet"`
		}
		rowErr := json.Unmarshal(raw, &row)
		network, prefixErr := subnetNetwork(row.Subnet)
		if rowErr != nil || prefixErr != nil || row.UUID == "" {
			return state, Unreadable, errors.New("a subnet of the router cannot be read")
		}
		if network == c.network {
			ownSubnet[row.UUID] = true
			// A new reservation goes into the first row of the set network.
			if state.subnetID == "" {
				state.subnetID = row.UUID
			}
		}
	}
	if len(ownSubnet) == 0 {
		return state, NoNetwork, errNoNetwork
	}
	ours := c.setSubnets(subnets)

	block, result, err := c.keaBlock(ctx)
	if err != nil {
		return state, result, err
	}
	state.Block = block

	rows, result, err := whole[heldRow](ctx, c, reservationsPath)
	if err != nil {
		return state, result, err
	}
	taken := map[netip.Addr]bool{}
	// No device can have the router's own address. A host name in its URL does not say which that is.
	if own, parseErr := netip.ParseAddr(c.base.Hostname()); parseErr == nil {
		taken[own.Unmap()] = true
	}
	for _, row := range rows {
		if row.Subnet == "" || row.MAC == nil || row.IP == nil {
			return state, Unreadable, errors.New("a reservation of the router cannot be read")
		}
		// Empty where the router matches by a client ID. Another text could be the device's own.
		if _, macErr := net.ParseMAC(*row.MAC); *row.MAC != "" && macErr != nil {
			return state, Unreadable, errors.New("a reservation of the router holds no hardware address")
		}
		var ip netip.Addr // none: a reservation can hold a host name only
		if *row.IP != "" {
			ip, err = netip.ParseAddr(*row.IP)
			if err != nil || !ip.Is4() || (ownSubnet[row.Subnet] && !c.network.Contains(ip)) {
				return state, Unreadable, errors.New("a reservation of the router holds no address of its network")
			}
			taken[ip] = true
		}
		if !sameMAC(*row.MAC, device.MAC) {
			continue
		}
		switch {
		case !ownSubnet[row.Subnet]:
			state.Elsewhere = append(state.Elsewhere, Elsewhere{Network: networkOf(subnets, row.Subnet), IP: ip})
		case state.Reservation == nil: // the first one, as in the list of the reservations
			var text string
			_ = json.Unmarshal(row.Description, &text) // another shape: no description
			state.Reservation = &Reservation{MAC: *row.MAC, IP: ip, Hostname: row.Hostname, Description: text}
			state.reservationID = row.UUID
		}
	}

	// A service that does not run answers an empty lease list, which says nothing.
	var leases []lease
	if state.Block == "" {
		if leases, result, err = c.leases(ctx, device.MAC); err != nil {
			return state, result, err
		}
	}
	var newest int64
	var holds bool
	for _, l := range leases {
		if !l.mine {
			taken[l.ip] = true
		}
		if !l.mine || !l.held {
			continue
		}
		if l.expire > newest {
			newest, state.Address = l.expire, l.ip
		}
		if state.Reservation != nil && l.ip == state.Reservation.IP {
			holds = true
			state.InEffect = state.InEffect || l.reserved
		}
	}
	if state.Reservation != nil && state.Reservation.IP.IsValid() {
		switch {
		case newest > 0:
			state.Uses = &holds
		case state.Address.IsValid():
			same := state.Address == state.Reservation.IP
			state.Uses = &same
		}
	}

	var hostname string
	if validHostname(device.Hostname) {
		hostname = device.Hostname
	}
	state.HostnameUnusable = device.Hostname != "" && hostname == ""
	if state.Block != "" {
		return state, OK, nil
	}

	proposal := Reservation{Hostname: hostname, Description: description(
		device.Name, device.Description, device.FirstHostname, device.Model)}
	if existing := state.Reservation; existing != nil {
		proposal.IP = existing.IP
		if proposal.Hostname == "" {
			proposal.Hostname = existing.Hostname
		}
	}
	for _, other := range device.Others {
		taken[other] = true
	}
	state.taken = taken
	// An address that is reserved already stays, also outside the range. A new one needs a range that
	// can be used.
	rangeResult, rangeErr := c.checkPools(ours)
	state.rangeUsable = rangeResult == OK
	if !proposal.IP.IsValid() {
		switch {
		case rangeResult == Unreadable:
			return state, Unreadable, rangeErr
		case rangeResult != OK:
			state.Block = BadRange
			return state, OK, nil
		}
		proposal.IP = c.free(state.Address, taken)
	}
	state.Proposal = &proposal
	return state, OK, nil
}

// checkPools says whether the set range lies in the network and outside the pools of each of its rows.
func (c *Client) checkPools(rows []subnetRow) (Result, error) {
	for _, row := range rows {
		var pools *string
		if json.Unmarshal(row.Pools, &pools) != nil || pools == nil {
			return Unreadable, errors.New("the router does not say which pools the set network has")
		}
		if result, err := c.checkRange(*pools); err != nil {
			return result, err
		}
	}
	return OK, nil
}

// usable says whether the address can be given to the device: of no other, and neither the network's own
// address nor its broadcast address.
func (c *Client) usable(ip netip.Addr, taken map[netip.Addr]bool) bool {
	_, broadcast, _ := poolBounds(c.network.String())
	return !taken[ip] && ip != c.network.Addr() && ip != broadcast
}

// free returns the address that the device has where it is a free one of the range, else the lowest free
// one, and the zero Addr where there is none.
func (c *Client) free(now netip.Addr, taken map[netip.Addr]bool) netip.Addr {
	if now.IsValid() && !now.Less(c.first) && !c.last.Less(now) && c.usable(now, taken) {
		return now
	}
	for ip := c.first; ip.IsValid() && !c.last.Less(ip); ip = ip.Next() {
		if c.usable(ip, taken) {
			return ip
		}
	}
	return netip.Addr{}
}

// keaBlock reads whether the DHCP service of the router takes what is saved in it.
func (c *Client) keaBlock(ctx context.Context) (Block, Result, error) {
	var settings struct {
		DHCP struct {
			General struct {
				Enabled string `json:"enabled"`
				Manual  string `json:"manual_config"`
			} `json:"general"`
		} `json:"dhcpv4"`
	}
	if result, err := c.object(ctx, generalPath, &settings); err != nil {
		return "", result, err
	}
	general := settings.DHCP.General
	if general.Enabled == "" || general.Manual == "" {
		return "", Unreadable, fmt.Errorf("%s: the answer does not say how Kea is set up", generalPath)
	}
	var service struct {
		Status string `json:"status"`
	}
	if result, err := c.object(ctx, statusPath, &service); err != nil {
		return "", result, err
	}
	switch {
	case general.Enabled != "1":
		return KeaOff, OK, nil
	case general.Manual != "0":
		return KeaOwnFile, OK, nil
	case service.Status != "running":
		return KeaStopped, OK, nil
	}
	return "", OK, nil
}

// leases reads the leases that hold an address now. A list that is cut, or holds a row nobody can read,
// could hide an address in use, so it is unreadable.
func (c *Client) leases(ctx context.Context, mac net.HardwareAddr) ([]lease, Result, error) {
	rows, result, err := whole[leaseRow](ctx, c, leasesPath)
	if err != nil {
		return nil, result, err
	}
	now := time.Now().Unix()
	var leases []lease
	for _, row := range rows {
		ip, err := netip.ParseAddr(row.Address)
		if err != nil || !ip.Is4() || row.State == nil || row.Expire == nil {
			return nil, Unreadable, fmt.Errorf("%s: a lease has no address, state or end", leasesPath)
		}
		// Every other state holds the address, also one that is not known here.
		if *row.State == 2 || *row.Expire <= now {
			continue
		}
		var marks []string
		reserved := json.Unmarshal(row.Reserved, &marks) == nil && slices.ContainsFunc(marks, func(mark string) bool {
			return mark == "hwaddr" || mark == "client_id"
		})
		// State 1 is an address that somebody else has, whoever's lease it was.
		leases = append(leases, lease{ip: ip, mine: *row.State != 1 && sameMAC(row.MAC, mac),
			held: *row.State == 0, expire: *row.Expire, reserved: reserved})
	}
	return leases, OK, nil
}

func sameMAC(written string, mac net.HardwareAddr) bool {
	parsed, err := net.ParseMAC(written)
	return err == nil && bytes.Equal(parsed, mac)
}

// networkOf names the network of a subnet row of the router, "" where no row says it.
func networkOf(rows []json.RawMessage, id string) string {
	for _, raw := range rows {
		var row subnetRow
		var uuid string
		if json.Unmarshal(raw, &row) == nil && json.Unmarshal(row.UUID, &uuid) == nil && uuid == id {
			if network, err := subnetNetwork(row.Subnet); err == nil {
				return network.String()
			}
		}
	}
	return ""
}

// label is one part of a host name. The router would take more; a DNS name does not.
var label = regexp.MustCompile(`^[A-Za-z0-9_-]{1,63}$`)

func validHostname(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, part := range strings.Split(name, ".") {
		if !label.MatchString(part) {
			return false
		}
	}
	return true
}

// maxDescription is the longest description that the router takes, in bytes.
const maxDescription = 255

// description joins the parts that are not empty into one line that the router takes.
func description(parts ...string) string {
	var kept []string
	for _, part := range parts {
		part = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, strings.ToValidUTF8(part, "")))
		if part != "" {
			kept = append(kept, part)
		}
	}
	text := strings.Join(kept, ", ")
	if len(text) > maxDescription {
		cut := maxDescription
		for !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = strings.TrimRight(text[:cut], " ,")
	}
	return text
}
