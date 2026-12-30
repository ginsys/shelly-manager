// Package router reads and writes the address reservations of an OPNsense router (Kea, DHCPv4).
//
// It writes with three calls only: add one reservation, change one, and put the saved settings into effect.
// It deletes nothing. It speaks HTTPS to a server whose certificate checks out against the authority of the
// settings, and follows no redirect. There is no switch for less. What the router answers is outside data:
// bounded in size and time, and never quoted in an error, so that no error holds an echo of the key. Only
// what a certificate that does not check out says of itself stands in one. The one text of the router that
// is passed on is why it turned a value down, cut short and with key, secret and address taken out.
package router

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/netguard"
)

const (
	// testTimeout bounds a whole test, and a read of the reservations. It stays below the 10 s after
	// which the web UI gives up.
	testTimeout = 8 * time.Second
	// maxAnswer is the longest answer of the router that is read.
	maxAnswer = 2 << 20

	// The two reads, of the Kea API of OPNsense. Without a paging parameter both answer every row.
	subnetsPath      = "/api/kea/dhcpv4/search_subnet"
	reservationsPath = "/api/kea/dhcpv4/search_reservation"
)

// Result is what a test of the router found.
type Result string

const (
	NotConfigured Result = "not_configured"
	NoAnswer      Result = "no_answer"
	Certificate   Result = "certificate"
	KeyRefused    Result = "key_refused"
	NoRight       Result = "no_right"
	NoNetwork     Result = "no_network"
	RangeOutside  Result = "range_outside"
	PoolOverlap   Result = "pool_overlap"
	Unreadable    Result = "unreadable"
	OK            Result = "ok"
)

// Client reads one router.
type Client struct {
	base        *url.URL
	key, secret string
	network     netip.Prefix
	first, last netip.Addr
	http        *http.Client
	// timeout is testTimeout, but in a test of it, and applyTimeout likewise.
	timeout, applyTimeout time.Duration
	// applying is held while the saved settings are put into effect.
	applying sync.Mutex
}

// New checks the settings and returns the client, or nil where none of them is set. No error quotes a
// setting's value, which can be a key in the wrong place.
func New(s config.RouterConfig) (*Client, error) {
	var missing []string
	all := []struct{ name, value string }{
		{"router.url", s.URL}, {"router.api_key", s.APIKey}, {"router.api_secret", s.APISecret},
		{"router.ca_file", s.CAFile}, {"router.network", s.Network},
		{"router.range_start", s.RangeStart}, {"router.range_end", s.RangeEnd},
	}
	for _, setting := range all {
		if setting.value == "" {
			missing = append(missing, setting.name)
		}
	}
	if len(missing) == len(all) {
		return nil, nil
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%s: not set; set every router setting or none", strings.Join(missing, ", "))
	}

	c := &Client{key: s.APIKey, secret: s.APISecret, timeout: testTimeout, applyTimeout: applyTimeout}
	base, err := url.Parse(s.URL)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil ||
		(base.Path != "" && base.Path != "/") || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return nil, errors.New("router.url: must be https://host or https://host:port, with nothing else")
	}
	if port := base.Port(); port != "" {
		if number, portErr := strconv.ParseUint(port, 10, 16); portErr != nil || number == 0 {
			return nil, errors.New("router.url: the port is not one of 1 to 65535")
		}
	}
	c.base = base

	network, err := netip.ParsePrefix(s.Network)
	if err != nil || !network.Addr().Is4() {
		return nil, errors.New("router.network: not an IPv4 network such as 192.0.2.0/24")
	}
	c.network = network.Masked()
	for _, end := range []struct {
		name, value string
		into        *netip.Addr
	}{{"router.range_start", s.RangeStart, &c.first}, {"router.range_end", s.RangeEnd, &c.last}} {
		addr, parseErr := netip.ParseAddr(end.value)
		if parseErr != nil || !addr.Is4() {
			return nil, fmt.Errorf("%s: not an IPv4 address", end.name)
		}
		*end.into = addr
	}
	if c.last.Less(c.first) {
		return nil, errors.New("router.range_end: before router.range_start")
	}

	pem, err := os.ReadFile(s.CAFile) // #nosec G304 -- the operator names the file
	if err != nil {
		// Without the path, which can be a key in the wrong place.
		var path *fs.PathError
		if errors.As(err, &path) {
			err = path.Err
		}
		return nil, fmt.Errorf("router.ca_file: the file cannot be read: %w", err)
	}
	authorities := x509.NewCertPool()
	if !authorities.AppendCertsFromPEM(pem) {
		return nil, errors.New("router.ca_file: no certificate in PEM form in the file")
	}
	// No proxy: the key goes to the router and nowhere else.
	c.http = &http.Client{
		Transport: &http.Transport{
			DialContext:     netguard.DialContext,
			TLSClientConfig: &tls.Config{RootCAs: authorities, MinVersion: tls.VersionTLS12},
			// Go goes on with a handshake after its request gave up, and without a limit of its own.
			TLSHandshakeTimeout: testTimeout,
			// Go logs what arrives on a connection it keeps, which can be an echo of the request.
			DisableKeepAlives: true,
			// The size limit counts what comes out of a compressed answer, not what is read of it.
			DisableCompression: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c, nil
}

type subnetRow struct {
	// UUID is a text. It stays raw: no value of it may hide the row's pools.
	UUID   json.RawMessage `json:"uuid"`
	Subnet string          `json:"subnet"`
	// Pools is a text with one pool a line, each "first-last" or a network.
	Pools json.RawMessage `json:"pools"`
}

type reservationRow struct {
	// Subnet is the id of the subnet.
	Subnet   string `json:"subnet"`
	MAC      string `json:"hw_address"`
	IP       string `json:"ip_address"`
	Hostname string `json:"hostname"`
}

// reservationRows returns the rows of the reservation list that can be read. A list with rows of which
// none can be read is no empty list.
func reservationRows(raw []json.RawMessage) ([]reservationRow, error) {
	var rows []reservationRow
	for _, one := range raw {
		var row reservationRow
		// "null" and "{}" decode without an error and are no rows: every reservation names its subnet.
		if json.Unmarshal(one, &row) == nil && row.Subnet != "" {
			rows = append(rows, row)
		}
	}
	if len(raw) > 0 && len(rows) == 0 {
		return nil, errors.New("no reservation of the router can be read")
	}
	return rows, nil
}

// Test reads the router and says what is wrong, if anything. The error says more, for the log.
func (c *Client) Test(ctx context.Context) (Result, error) {
	if c == nil {
		return NotConfigured, nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	subnets, result, err := c.rows(ctx, subnetsPath)
	if err != nil {
		return result, err
	}
	// The key may read the subnets; a test also proves that it may read the reservations.
	reserved, result, err := c.rows(ctx, reservationsPath)
	if err != nil {
		return result, err
	}
	if _, err := reservationRows(reserved); err != nil {
		return Unreadable, err
	}

	// Every row of the set network counts: the range must be clear of the pools of each.
	ours := c.setSubnets(subnets)
	if len(ours) == 0 {
		return NoNetwork, errNoNetwork
	}
	return c.checkPools(ours)
}

var errNoNetwork = errors.New("no subnet of the router is the set network")

// setSubnets returns the rows of the router that are the set network. A row nobody can read is
// skipped, so that it does not hide the others.
func (c *Client) setSubnets(rows []json.RawMessage) []subnetRow {
	var ours []subnetRow
	for _, raw := range rows {
		var row subnetRow
		if json.Unmarshal(raw, &row) != nil {
			continue
		}
		if network, err := subnetNetwork(row.Subnet); err == nil && network == c.network {
			ours = append(ours, row)
		}
	}
	return ours
}

// subnetNetwork reads the network of a subnet of the router, a mask with a leading zero (/08) too.
func subnetNetwork(text string) (netip.Prefix, error) {
	_, network, err := net.ParseCIDR(text)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.ParsePrefix(network.String())
}

// Reservation is an IPv4 address that the router keeps for one hardware address.
type Reservation struct {
	// MAC is as the router writes it.
	MAC      string
	IP       netip.Addr
	Hostname string
	// Description is set where one device's reservation is read.
	Description string
}

// Reservations reads the reservations of the set network, in the router's order. A row without a
// hardware address or an address in that network is none. The result is OK where there is no error.
func (c *Client) Reservations(ctx context.Context) ([]Reservation, Result, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	subnets, result, err := c.rows(ctx, subnetsPath)
	if err != nil {
		return nil, result, err
	}
	ours := map[string]bool{}
	for _, row := range c.setSubnets(subnets) {
		// Without its id no reservation can be told to belong to it.
		var id string
		if json.Unmarshal(row.UUID, &id) != nil || id == "" {
			return nil, Unreadable, errors.New("the router names no id of the set network")
		}
		ours[id] = true
	}
	if len(ours) == 0 {
		return nil, NoNetwork, errNoNetwork
	}

	reserved, result, err := c.rows(ctx, reservationsPath)
	if err != nil {
		return nil, result, err
	}
	rows, err := reservationRows(reserved)
	if err != nil {
		return nil, Unreadable, err
	}
	var reservations []Reservation
	for _, row := range rows {
		// A text that is no hardware address must not match a device that carries the same text.
		if _, err := net.ParseMAC(row.MAC); err != nil || !ours[row.Subnet] {
			continue
		}
		if ip, err := netip.ParseAddr(row.IP); err == nil && c.network.Contains(ip) {
			reservations = append(reservations, Reservation{MAC: row.MAC, IP: ip, Hostname: row.Hostname})
		}
	}
	return reservations, OK, nil
}

// checkRange says whether the set range lies in the network and outside the router's pools.
func (c *Client) checkRange(pools string) (Result, error) {
	if !c.network.Contains(c.first) || !c.network.Contains(c.last) {
		return RangeOutside, errors.New("the set range does not lie within the set network")
	}
	for _, pool := range strings.Split(pools, "\n") {
		if pool = strings.TrimSpace(pool); pool == "" {
			continue
		}
		first, last, ok := poolBounds(pool)
		if !ok {
			// A pool nobody can read may hold the range.
			return Unreadable, errors.New("a pool of the router is neither a range nor a network")
		}
		if !last.Less(c.first) && !c.last.Less(first) {
			return PoolOverlap, errors.New("the set range meets a pool of the router")
		}
	}
	return OK, nil
}

// poolBounds reads a pool of Kea as OPNsense writes it.
func poolBounds(pool string) (first, last netip.Addr, ok bool) {
	if from, to, isRange := strings.Cut(pool, "-"); isRange {
		var fromErr, toErr error
		first, fromErr = netip.ParseAddr(strings.TrimSpace(from))
		last, toErr = netip.ParseAddr(strings.TrimSpace(to))
		return first, last, fromErr == nil && toErr == nil && first.Is4() && last.Is4() && !last.Less(first)
	}
	network, err := netip.ParsePrefix(pool)
	if err != nil || !network.Addr().Is4() {
		return first, last, false
	}
	end := network.Masked().Addr().As4()
	for bit := network.Bits(); bit < 32; bit++ {
		end[bit/8] |= 1 << (7 - bit%8)
	}
	return network.Masked().Addr(), netip.AddrFrom4(end), true
}

// rows reads one of the two lists.
func (c *Client) rows(ctx context.Context, path string) ([]json.RawMessage, Result, error) {
	var answer struct {
		Rows []json.RawMessage `json:"rows"`
	}
	if result, err := c.object(ctx, path, &answer); err != nil {
		return nil, result, err
	}
	if answer.Rows == nil {
		return nil, Unreadable, fmt.Errorf("%s: the answer is no list of rows", path)
	}
	return answer.Rows, OK, nil
}

// object reads one answer of the router into the given value.
func (c *Client) object(ctx context.Context, path string, into any) (Result, error) {
	return c.call(ctx, http.MethodGet, path, nil, into)
}

// call sends one request, with send as its JSON body where there is one, and reads the answer into the
// given value. The error of a failed call is said in words of its own: Go quotes a broken answer in its
// error texts.
func (c *Client) call(ctx context.Context, method, path string, send, into any) (Result, error) {
	var answered atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: func() { answered.Store(true) }})
	var body io.Reader
	if send != nil {
		text, err := json.Marshal(send)
		if err != nil {
			return Unreadable, fmt.Errorf("%s: %w", path, err)
		}
		body = bytes.NewReader(text)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.JoinPath(path).String(), body)
	if err != nil {
		return NoAnswer, fmt.Errorf("%s: %w", path, err)
	}
	req.SetBasicAuth(c.key, c.secret)
	if send != nil {
		req.Header.Set("Content-Type", "application/json")
		// Nothing is sent twice: a body that cannot be read again is not.
		req.GetBody = nil
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var certificate *tls.CertificateVerificationError
		var dial *net.OpError
		switch {
		case errors.As(err, &certificate):
			return Certificate, fmt.Errorf("%s: %w", path, certificate)
		case errors.As(err, &dial) && dial.Op == "dial":
			return NoAnswer, fmt.Errorf("%s: %w", path, dial)
		case answered.Load():
			return Unreadable, fmt.Errorf("%s: the answer of the router cannot be read", path)
		default:
			return NoAnswer, fmt.Errorf("%s: no answer from the router", path)
		}
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return KeyRefused, fmt.Errorf("%s: the router answered 401", path)
	case http.StatusForbidden:
		return NoRight, fmt.Errorf("%s: the router answered 403", path)
	default:
		return Unreadable, fmt.Errorf("%s: the router answered %d", path, resp.StatusCode)
	}
	received, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return Unreadable, fmt.Errorf("%s: the answer of the router broke off", path)
	}
	if len(received) > maxAnswer || json.Unmarshal(received, into) != nil {
		return Unreadable, fmt.Errorf("%s: the answer cannot be read as one of at most %d bytes", path, maxAnswer)
	}
	return OK, nil
}
