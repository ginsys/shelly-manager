// Package router reads the address reservations of an OPNsense router (Kea, DHCPv4).
//
// It sends GET requests only, over HTTPS, to a server whose certificate checks out against the authority of
// the settings, and follows no redirect. There is no switch for less. No error text holds the key or the
// secret. What the router answers is outside data: bounded in size and time.
package router

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/netguard"
)

const (
	// testTimeout bounds a whole test. It stays below the 10 s after which the web UI gives up.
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
	hide        *strings.Replacer
	// timeout is testTimeout, but in a test of it.
	timeout time.Duration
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

	c := &Client{key: s.APIKey, secret: s.APISecret, timeout: testTimeout}
	base, err := url.Parse(s.URL)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil ||
		(base.Path != "" && base.Path != "/") || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return nil, errors.New("router.url: must be https://host or https://host:port, with nothing else")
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

	pem, err := os.ReadFile(s.CAFile) // #nosec G304 -- the operator names the file
	if err != nil {
		return nil, fmt.Errorf("router.ca_file: %w", err)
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
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	token := base64.StdEncoding.EncodeToString([]byte(c.key + ":" + c.secret))
	c.hide = strings.NewReplacer(token, "***", c.key, "***", c.secret, "***")
	return c, nil
}

type subnetRow struct {
	Subnet string `json:"subnet"`
	// Pools holds one pool a line, each "first-last" or a network.
	Pools string `json:"pools"`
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
	if _, result, err := c.rows(ctx, reservationsPath); err != nil {
		return result, err
	}

	for _, raw := range subnets {
		var row subnetRow
		// A row nobody can read is skipped, so that it does not hide the others.
		if json.Unmarshal(raw, &row) != nil {
			continue
		}
		network, err := netip.ParsePrefix(row.Subnet)
		if err != nil || network.Masked() != c.network {
			continue
		}
		return c.checkRange(row.Pools)
	}
	return NoNetwork, errors.New("no subnet of the router is the set network")
}

// checkRange says whether the set range lies in the network and outside the router's pools.
func (c *Client) checkRange(pools string) (Result, error) {
	if !c.network.Contains(c.first) || !c.network.Contains(c.last) || c.last.Less(c.first) {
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

// rows reads one of the two lists. The error of a failed read never holds what the router sent, but where
// the transport quotes it, and there the key and the secret are struck out.
func (c *Client) rows(ctx context.Context, path string) ([]json.RawMessage, Result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.JoinPath(path).String(), nil)
	if err != nil {
		return nil, NoAnswer, errors.New(c.hide.Replace(err.Error()))
	}
	req.SetBasicAuth(c.key, c.secret)
	resp, err := c.http.Do(req)
	if err != nil {
		result := NoAnswer
		var certificate *tls.CertificateVerificationError
		if errors.As(err, &certificate) {
			result = Certificate
		}
		return nil, result, errors.New(c.hide.Replace(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, KeyRefused, fmt.Errorf("%s: the router answered 401", path)
	case http.StatusForbidden:
		return nil, NoRight, fmt.Errorf("%s: the router answered 403", path)
	default:
		return nil, Unreadable, fmt.Errorf("%s: the router answered %d", path, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return nil, NoAnswer, errors.New(c.hide.Replace(err.Error()))
	}
	var answer struct {
		Rows []json.RawMessage `json:"rows"`
	}
	if len(body) > maxAnswer || json.Unmarshal(body, &answer) != nil || answer.Rows == nil {
		return nil, Unreadable, fmt.Errorf("%s: the answer is no list of rows of at most %d bytes", path, maxAnswer)
	}
	return answer.Rows, OK, nil
}
