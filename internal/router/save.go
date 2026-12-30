package router

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The calls that write to the router, and no others.
const (
	addPath   = "/api/kea/dhcpv4/add_reservation"
	setPath   = "/api/kea/dhcpv4/set_reservation"
	applyPath = "/api/kea/service/reconfigure"
)

// applyTimeout bounds putting the saved settings into effect, which stops and starts the DHCP service.
const applyTimeout = 60 * time.Second

// Why a save is not sent to the router.
var (
	// ErrChanged: the router or the device is no longer what the person was shown.
	ErrChanged = errors.New("something changed since it was shown")
	// ErrTaken: the address is in use now.
	ErrTaken = errors.New("the address is taken")
	// ErrAddress: a new address outside the set range, or where that range cannot be used.
	ErrAddress = errors.New("a new address has to lie in the set range")
	// ErrApplying: this server is putting the settings into effect already.
	ErrApplying = errors.New("the settings are being put into effect already")
	// ErrNoID: the router names no id of the reservation to change, so nothing was sent.
	ErrNoID = errors.New("the router names no id of the reservation")
)

// Values are what a person saves.
type Values struct {
	IP          netip.Addr
	Hostname    string
	Description string
}

// Holds says whether the reservation is one of exactly these values.
func (r *Reservation) Holds(v Values) bool {
	return r != nil && r.IP == v.IP && r.Hostname == v.Hostname && r.Description == v.Description
}

// CheckSave says whether wanted may be written to a router in this state, for a person who was shown the
// reservation shown, nil for none. The state is one that was read just now. A person chooses the address
// only: host name and description have to be those of the proposal.
func (c *Client) CheckSave(state State, shown *Values, wanted Values) error {
	existing := state.Reservation
	switch {
	case state.Proposal == nil, // a blocked state has none
		shown == nil && existing != nil,
		shown != nil && !existing.Holds(*shown),
		wanted.Hostname != state.Proposal.Hostname,
		wanted.Description != state.Proposal.Description:
		return ErrChanged
	case existing != nil && wanted.IP == existing.IP:
		return nil
	case !state.rangeUsable || wanted.IP.Less(c.first) || c.last.Less(wanted.IP):
		return ErrAddress
	case !c.usable(wanted.IP, state.taken):
		return ErrTaken
	}
	return nil
}

// id is what the router names one of its rows with. It becomes part of a path.
var id = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// Save writes the reservation: a new row, or the three values of the one that the state holds. Refused is
// the router's own text where it turned the values down. An error says that it is not known whether the
// router saved anything. Nothing is put into effect.
func (c *Client) Save(ctx context.Context, state State, device Device, wanted Values) (refused string, result Result, err error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	row := map[string]string{
		"ip_address": wanted.IP.String(), "hostname": wanted.Hostname, "description": wanted.Description,
	}
	path := addPath
	if state.Reservation == nil {
		row["subnet"], row["hw_address"] = state.subnetID, device.MAC.String()
	} else {
		// A change names the three values only, so that whatever else the row holds stays. It names a row
		// that was read: the router makes a new one for an id it does not know.
		if !id.MatchString(state.reservationID) {
			return "", Unreadable, ErrNoID
		}
		path = setPath + "/" + state.reservationID
	}

	var answer struct {
		Result      string                     `json:"result"`
		Validations map[string]json.RawMessage `json:"validations"`
	}
	if result, err := c.call(ctx, http.MethodPost, path, map[string]any{"reservation": row}, &answer); err != nil {
		return "", result, err
	}
	switch answer.Result {
	case "saved":
		return "", OK, nil
	case "failed":
		// Never empty: an empty text says that nothing was refused.
		return cmp.Or(c.refusal(answer.Validations), "The router gave no reason"), OK, nil
	}
	return "", Unreadable, fmt.Errorf("%s: the answer does not say whether it was saved", path)
}

// maxRefusal is the longest text of a refusal that is passed on, in bytes.
const maxRefusal = 200

var routerURL = regexp.MustCompile(`(?i)https?://\S*`)

// refusal is the router's text of why it turned values down, as one line without anything that could be
// the key, the secret or an address of the router.
func (c *Client) refusal(validations map[string]json.RawMessage) string {
	fields := make([]string, 0, len(validations))
	for field := range validations {
		fields = append(fields, field)
	}
	slices.Sort(fields)
	var texts []string
	for _, field := range fields {
		var one string
		var more []string
		if json.Unmarshal(validations[field], &one) == nil {
			texts = append(texts, one)
		} else if json.Unmarshal(validations[field], &more) == nil {
			texts = append(texts, more...)
		}
	}
	text := strings.Join(texts, " ")
	// The request carries the key and the secret together, in base64.
	sent := base64.StdEncoding.EncodeToString([]byte(c.key + ":" + c.secret))
	for _, hidden := range []string{sent, c.key, c.secret, c.base.Hostname()} {
		text = regexp.MustCompile(`(?i)`+regexp.QuoteMeta(hidden)).ReplaceAllString(text, "…")
	}
	text = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, routerURL.ReplaceAllString(text, "…")))
	if len(text) > maxRefusal {
		cut := maxRefusal
		for !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut]
	}
	return text
}

// Outcome is how putting the saved settings into effect ended.
type Outcome struct {
	// Applied is "yes", "no" or "unknown".
	Applied string
	// Why is empty where it is applied, else "key_refused", "no_right" or "failed".
	Why string
	// Service is what the router says of Kea afterwards: "running", "stopped" or "unknown".
	Service string
	// Block is KeaOff or KeaOwnFile where nothing was sent.
	Block Block
}

// Apply puts what is saved on the router into effect. It restarts the DHCP service, so it also applies
// what somebody else saved and did not apply. It runs to its own end: a caller that gives up does not
// stop it halfway. An error with an Outcome of no "Applied" says that nothing was sent.
func (c *Client) Apply(ctx context.Context) (Outcome, Result, error) {
	if !c.applying.TryLock() {
		return Outcome{}, OK, ErrApplying
	}
	defer c.applying.Unlock()
	ctx = context.WithoutCancel(ctx)

	before, stop := context.WithTimeout(ctx, c.timeout)
	defer stop()
	// A Kea that does not run is what a failed apply leaves: applying again is the way back.
	block, result, err := c.keaBlock(before)
	if err != nil {
		return Outcome{}, result, err
	}
	if block == KeaOff || block == KeaOwnFile {
		return Outcome{Block: block}, OK, nil
	}

	apply, cancel := context.WithTimeout(ctx, c.applyTimeout)
	defer cancel()
	var answer struct {
		Status string `json:"status"`
	}
	outcome := Outcome{Applied: "unknown", Service: "unknown"}
	result, err = c.call(apply, http.MethodPost, applyPath, map[string]any{}, &answer)
	after, end := context.WithTimeout(ctx, c.timeout)
	defer end()
	var service struct {
		Status string `json:"status"`
	}
	if _, statusErr := c.object(after, statusPath, &service); statusErr == nil {
		switch service.Status {
		case "running", "stopped":
			outcome.Service = service.Status
		case "disabled":
			outcome.Service = "stopped"
		}
	}
	outcome.Why = "failed"
	switch {
	case result == KeyRefused || result == NoRight:
		// The router turned the call down, so it did nothing.
		outcome.Applied, outcome.Why = "no", string(result)
	case err != nil:
		// No answer says nothing: the restart can still be under way, also where Kea does not run now.
	case answer.Status == "ok" && outcome.Service == "running":
		outcome.Applied, outcome.Why = "yes", ""
	case answer.Status == "failed" || answer.Status == "ok" && outcome.Service == "stopped":
		outcome.Applied = "no"
	}
	return outcome, result, err
}
