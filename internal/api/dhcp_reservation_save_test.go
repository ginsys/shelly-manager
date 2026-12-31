package api

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	dhcprouter "github.com/ginsys/shelly-manager/internal/router"
)

// fakeKea is a router that holds reservations and records every write. It fails the test on a call that
// is none of its own.
type fakeKea struct {
	mu      sync.Mutex
	rows    []map[string]string
	leases  string
	status  string
	general string
	pools   string
	writes  []string // "path body"
	// cut leaves a reservation out of the list, as its total tells.
	cut bool
	// onWrite takes a save over where set; it returns false to go on as usual.
	onWrite func(w http.ResponseWriter, row map[string]string) bool
	onApply func(w http.ResponseWriter)
	// onRead is called for each read, where set.
	onRead func()
	stand  *httptest.Server
}

func (k *fakeKea) ServeHTTP(t *testing.T, w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	k.mu.Lock()
	defer k.mu.Unlock()
	var sent struct {
		Reservation map[string]string `json:"reservation"`
	}
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if r.Method == http.MethodGet && k.onRead != nil {
		k.onRead()
	}
	switch path := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/kea/"); {
	case path == "GET dhcpv4/search_subnet":
		answer(map[string]any{"total": 1, "rows": []map[string]string{
			{"uuid": "net-1", "subnet": "192.0.2.0/24", "pools": k.pools}}})
	case path == "GET dhcpv4/search_reservation":
		total := len(k.rows)
		if k.cut {
			total++
		}
		answer(map[string]any{"total": total, "rows": append([]map[string]string{}, k.rows...)})
	case path == "GET dhcpv4/get":
		_, _ = io.WriteString(w, `{"dhcpv4":{"general":`+k.general+`}}`)
	case path == "GET service/status":
		answer(map[string]string{"status": k.status})
	case path == "GET leases4/search":
		_, _ = io.WriteString(w, `{"total":`+map[bool]string{true: "0", false: "1"}[k.leases == ""]+
			`,"rows":[`+k.leases+`]}`)
	case path == "POST dhcpv4/add_reservation", strings.HasPrefix(path, "POST dhcpv4/set_reservation/"):
		k.writes = append(k.writes, strings.TrimPrefix(path, "POST dhcpv4/")+" "+string(body))
		require.NoError(t, json.Unmarshal(body, &sent))
		if k.onWrite != nil && k.onWrite(w, sent.Reservation) {
			return
		}
		k.store(path, sent.Reservation)
		answer(map[string]string{"result": "saved"})
	case path == "POST service/reconfigure":
		k.writes = append(k.writes, "reconfigure")
		if k.onApply != nil {
			k.onApply(w)
			return
		}
		k.status = "running"
		answer(map[string]string{"status": "ok"})
	default:
		t.Errorf("the router got %s", path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (k *fakeKea) store(path string, row map[string]string) {
	if _, id, change := strings.Cut(path, "set_reservation/"); change {
		for _, held := range k.rows {
			if held["uuid"] == id {
				for field, value := range row {
					held[field] = value
				}
			}
		}
		return
	}
	row["uuid"] = "row-new"
	k.rows = append(k.rows, row)
}

func newKea(t *testing.T, h *Handler) *fakeKea {
	t.Helper()
	kea := &fakeKea{status: "running", general: `{"enabled":"1","manual_config":"0"}`}
	stand := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kea.ServeHTTP(t, w, r)
	}))
	t.Cleanup(stand.Close)
	kea.stand = stand
	ca := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(ca,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: stand.Certificate().Raw}), 0o600))
	client, err := dhcprouter.New(config.RouterConfig{
		URL: stand.URL, APIKey: routerKey, APISecret: routerSecret, CAFile: ca,
		Network: "192.0.2.0/24", RangeStart: "192.0.2.10", RangeEnd: "192.0.2.50",
	})
	require.NoError(t, err)
	h.DHCPRouter = client
	return kea
}

func send(ctx context.Context, h *Handler, method, path, body string) *httptest.ResponseRecorder {
	router := mux.NewRouter()
	api := router.PathPrefix("/api/v1").Subrouter()
	api.Use(h.holdGate)
	registerAPIRoutes(api, h)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx))
	return w
}

func save(h *Handler, shown, wanted string) *httptest.ResponseRecorder {
	return send(context.Background(), h, "PUT", "/api/v1/devices/1/reservation",
		`{"shown":`+shown+`,"wanted":`+wanted+`}`)
}

const (
	lampDescription = "Lamp, Hall, SHPLG-S"
	lampWanted      = `{"ip":"192.0.2.10","hostname":"lamp","description":"Lamp, Hall, SHPLG-S"}`
	handRow         = `{"ip":"192.0.2.30","hostname":"lamp","description":"by hand"}`
)

func heldByHand() map[string]string {
	return map[string]string{"uuid": "row-1", "subnet": "net-1", "hw_address": "02:00:00:00:00:01",
		"ip_address": "192.0.2.30", "hostname": "lamp", "description": "by hand"}
}

// addLamp adds the test devices, the first one of which reports a host name.
func addLamp(t *testing.T, h *Handler) {
	t.Helper()
	addReservationDevices(t, h)
	require.NoError(t, h.DB.GetDB().Table("devices").Where("id = ?", 1).Update("hostname", "lamp").Error)
}

func saved(t *testing.T, w *httptest.ResponseRecorder) reservationSaved {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var answer reservationSaved
	require.NoError(t, json.Unmarshal(decodeEnvelope(t, w).Data, &answer))
	return answer
}

func TestSaveANewReservation(t *testing.T) {
	h, _ := captureHandler(t)
	addLamp(t, h)
	kea := newKea(t, h)

	answer := saved(t, save(h, "null", lampWanted))
	assert.Equal(t, "yes", answer.Saved)
	require.NotNil(t, answer.State)
	assert.Equal(t, &reservationValues{IP: "192.0.2.10", Hostname: "lamp", Description: lampDescription},
		answer.State.Reservation)
	require.Len(t, kea.writes, 1, "one write and nothing put into effect")
	path, body, _ := strings.Cut(kea.writes[0], " ")
	assert.Equal(t, "add_reservation", path)
	assert.JSONEq(t, `{"reservation":{"subnet":"net-1","hw_address":"02:00:00:00:00:01",
		"ip_address":"192.0.2.10","hostname":"lamp","description":"Lamp, Hall, SHPLG-S"}}`, body)
}

// A change names three values of the row that was read, so that whatever else the row holds stays.
func TestSaveAChange(t *testing.T) {
	h, _ := captureHandler(t)
	addLamp(t, h)
	kea := newKea(t, h)
	kea.rows = []map[string]string{heldByHand()}

	answer := saved(t, save(h, handRow,
		`{"ip":"192.0.2.30","hostname":"lamp","description":"Lamp, Hall, SHPLG-S"}`))
	assert.Equal(t, "yes", answer.Saved)
	require.Len(t, kea.writes, 1)
	path, body, _ := strings.Cut(kea.writes[0], " ")
	assert.Equal(t, "set_reservation/row-1", path)
	assert.JSONEq(t, `{"reservation":{"ip_address":"192.0.2.30","hostname":"lamp",
		"description":"Lamp, Hall, SHPLG-S"}}`, body)
}

func TestSaveWritesNothing(t *testing.T) {
	otherLease := `{"address":"192.0.2.10","hwaddr":"02:00:00:00:00:09","state":0,"expire":4102444800,"is_reserved":[]}`
	for name, tt := range map[string]struct {
		rows          []map[string]string
		leases        string
		status        string
		cut           bool
		shown, wanted string
		code          int
		says          string
	}{
		"a reservation appeared": {rows: []map[string]string{heldByHand()}, shown: "null", wanted: lampWanted,
			code: 409, says: "changed"},
		"the reservation changed": {rows: []map[string]string{heldByHand()}, shown: lampWanted, wanted: lampWanted,
			code: 409, says: "changed"},
		"the reservation is gone": {shown: handRow, wanted: lampWanted, code: 409, says: "changed"},
		"a cut list":              {cut: true, shown: "null", wanted: lampWanted, code: 502, says: "ROUTER_READ_FAILED"},
		"the address was taken": {leases: otherLease, shown: "null", wanted: lampWanted, code: 409,
			says: `"proposal":{"ip":"192.0.2.13"`},
		"another device's address": {shown: "null", code: 409, says: "taken",
			wanted: `{"ip":"192.0.2.11","hostname":"lamp","description":"Lamp, Hall, SHPLG-S"}`},
		"outside the range": {shown: "null", code: 400, says: "range",
			wanted: `{"ip":"192.0.2.60","hostname":"lamp","description":"Lamp, Hall, SHPLG-S"}`},
		"another host name": {shown: "null", code: 409, says: "changed",
			wanted: `{"ip":"192.0.2.10","hostname":"mine","description":"Lamp, Hall, SHPLG-S"}`},
		"another description": {shown: "null", code: 409, says: "changed",
			wanted: `{"ip":"192.0.2.10","hostname":"lamp","description":"mine"}`},
		"no address":      {shown: "null", wanted: `{"ip":"x","hostname":"","description":""}`, code: 400, says: "IPv4"},
		"Kea not running": {status: "stopped", shown: "null", wanted: lampWanted, code: 409, says: "kea_stopped"},
		"a shown address that is none": {shown: `{"ip":"x","hostname":"","description":""}`, wanted: lampWanted,
			code: 400, says: "IPv4"},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := captureHandler(t)
			addLamp(t, h)
			kea := newKea(t, h)
			kea.rows, kea.leases, kea.cut = tt.rows, tt.leases, tt.cut
			if tt.status != "" {
				kea.status = tt.status
			}
			w := save(h, tt.shown, tt.wanted)
			require.Equal(t, tt.code, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tt.says)
			assert.Empty(t, kea.writes)
		})
	}
}

// The router's text of a refusal is passed on, short and without key, secret or address.
func TestSaveRefusedByTheRouter(t *testing.T) {
	h, _ := captureHandler(t)
	addLamp(t, h)
	kea := newKea(t, h)
	kea.onWrite = func(w http.ResponseWriter, _ map[string]string) bool {
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "failed", "validations": map[string]any{
			"reservation.ip_address": "Duplicate\nentry, see https://192.0.2.1/x?key=" + routerKey,
			"reservation.subnet":     []string{routerSecret, strings.Repeat("é", 300)},
		}})
		return true
	}
	answer := saved(t, save(h, "null", lampWanted))
	assert.Equal(t, "no", answer.Saved)
	assert.Equal(t, "refused", answer.Why)
	assert.Contains(t, answer.RouterText, "entry, see …")
	assert.LessOrEqual(t, len(answer.RouterText), 200)
	for _, hidden := range []string{routerKey, routerSecret, "https://", "\n"} {
		assert.NotContains(t, answer.RouterText, hidden)
	}
}

// A refusal without a reason is a refusal.
func TestSaveRefusedWithoutAReason(t *testing.T) {
	h, _ := captureHandler(t)
	addLamp(t, h)
	kea := newKea(t, h)
	kea.onWrite = func(w http.ResponseWriter, _ map[string]string) bool {
		_, _ = io.WriteString(w, `{"result":"failed"}`)
		return true
	}
	answer := saved(t, save(h, "null", lampWanted))
	assert.Equal(t, "no", answer.Saved)
	assert.Equal(t, "refused", answer.Why)
}

// A change names the row it read; without its id nothing is written.
func TestSaveNeedsTheIDOfTheRow(t *testing.T) {
	h, _ := captureHandler(t)
	addLamp(t, h)
	kea := newKea(t, h)
	row := heldByHand()
	row["uuid"] = "../../service"
	kea.rows = []map[string]string{row}
	answer := saved(t, save(h, handRow,
		`{"ip":"192.0.2.30","hostname":"lamp","description":"Lamp, Hall, SHPLG-S"}`))
	assert.Equal(t, "no", answer.Saved, "nothing was sent")
	assert.Empty(t, kea.writes)
}

// A person who closes the page leaves no write half done, and the gate is free while the router works.
func TestSaveRunsToItsOwnEnd(t *testing.T) {
	h, _ := captureHandler(t)
	addLamp(t, h)
	kea := newKea(t, h)
	ctx, leave := context.WithCancel(context.Background())
	var held error
	kea.onWrite = func(http.ResponseWriter, map[string]string) bool {
		soon, end := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer end()
		if open, err := h.gate.Close(soon); err != nil {
			held = err
		} else {
			open()
		}
		leave()
		return false
	}
	answer := saved(t, send(ctx, h, "PUT", "/api/v1/devices/1/reservation",
		`{"shown":null,"wanted":`+lampWanted+`}`))
	assert.Equal(t, "yes", answer.Saved)
	assert.NotNil(t, answer.State)
	assert.NoError(t, held)
}

// An address outside the range stays with a reservation that has it; a new one needs a usable range.
func TestSaveWithAnUnusableRange(t *testing.T) {
	h, _ := captureHandler(t)
	addLamp(t, h)
	kea := newKea(t, h)
	kea.rows, kea.pools = []map[string]string{heldByHand()}, "192.0.2.20-192.0.2.30"
	w := save(h, handRow, `{"ip":"192.0.2.12","hostname":"lamp","description":"Lamp, Hall, SHPLG-S"}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Empty(t, kea.writes)
	answer := saved(t, save(h, handRow,
		`{"ip":"192.0.2.30","hostname":"lamp","description":"Lamp, Hall, SHPLG-S"}`))
	assert.Equal(t, "yes", answer.Saved)
}

// Leaving out what was shown is not the same as having been shown none.
func TestSaveNeedsWhatWasShown(t *testing.T) {
	h, _ := captureHandler(t)
	addLamp(t, h)
	kea := newKea(t, h)
	w := send(context.Background(), h, "PUT", "/api/v1/devices/1/reservation", `{"wanted":`+lampWanted+`}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Empty(t, kea.writes)
}

// A reservation can be one without an address. It is shown as "", and nothing else stands for that.
func TestSaveNeedsAllThatWasShown(t *testing.T) {
	h, _ := captureHandler(t)
	addLamp(t, h)
	kea := newKea(t, h)
	row := heldByHand()
	row["ip_address"] = ""
	kea.rows = []map[string]string{row}
	for _, shown := range []string{
		`{}`,
		`{"hostname":"lamp","description":"by hand"}`,
		`{"ip":null,"hostname":"lamp","description":"by hand"}`,
		`{"ip":"","description":"by hand"}`,
		`{"ip":"","hostname":null,"description":"by hand"}`,
		`{"ip":"","hostname":"lamp"}`,
		`{"ip":"","hostname":"lamp","description":null}`,
	} {
		w := save(h, shown, lampWanted)
		require.Equal(t, http.StatusBadRequest, w.Code, shown+" "+w.Body.String())
	}
	assert.Empty(t, kea.writes)
	answer := saved(t, save(h, `{"ip":"","hostname":"lamp","description":"by hand"}`, lampWanted))
	assert.Equal(t, "yes", answer.Saved)
	assert.Len(t, kea.writes, 1)
}

// A device without an Ethernet address has nothing to reserve for, and a save says so with the state.
func TestReservationNeedsAnEthernetAddress(t *testing.T) {
	for _, mac := range []string{"", "02:00:00:00:00:00:00:01"} {
		h, _ := captureHandler(t)
		addLamp(t, h)
		kea := newKea(t, h)
		require.NoError(t, h.DB.GetDB().Table("devices").Where("id = ?", 1).Update("mac", mac).Error)

		read := send(context.Background(), h, "GET", "/api/v1/devices/1/reservation", "")
		require.Equal(t, http.StatusOK, read.Code, read.Body.String())
		assert.Contains(t, read.Body.String(), `"blocked":"no_mac"`, mac)
		w := save(h, "null", lampWanted)
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"blocked":"no_mac"`, mac)
		assert.Empty(t, kea.writes)
	}
}

// A Kea that is off, or that reads its own file, is sent nothing.
func TestApplyWhereKeaTakesNoSettings(t *testing.T) {
	for blocked, general := range map[string]string{
		"kea_off":      `{"enabled":"0","manual_config":"0"}`,
		"kea_own_file": `{"enabled":"1","manual_config":"1"}`,
	} {
		t.Run(blocked, func(t *testing.T) {
			h, _ := captureHandler(t)
			kea := newKea(t, h)
			kea.general = general
			w := apply(context.Background(), h)
			require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), blocked)
			assert.Empty(t, kea.writes)
		})
	}
}

// A write without a usable answer is sent once; the router is read to say what became of it.
func TestSaveWithoutAnAnswer(t *testing.T) {
	broken := func(w http.ResponseWriter) { _, _ = io.WriteString(w, "<html>") }
	for name, tt := range map[string]struct {
		onWrite    func(k *fakeKea, w http.ResponseWriter, row map[string]string)
		saved, why string
	}{
		"it was saved": {func(k *fakeKea, w http.ResponseWriter, row map[string]string) {
			k.store("add", row)
			broken(w)
		}, "yes", ""},
		// The write can still be on its way, so an unchanged router does not say that it was not saved.
		"it is not there": {func(_ *fakeKea, w http.ResponseWriter, _ map[string]string) { broken(w) }, "unknown", "failed"},
		"something else is there": {func(k *fakeKea, w http.ResponseWriter, _ map[string]string) {
			k.rows = []map[string]string{heldByHand()}
			broken(w)
		}, "unknown", "failed"},
		"the key may not write": {func(_ *fakeKea, w http.ResponseWriter, _ map[string]string) {
			w.WriteHeader(http.StatusForbidden)
		}, "no", "no_right"},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := captureHandler(t)
			addLamp(t, h)
			kea := newKea(t, h)
			kea.onWrite = func(w http.ResponseWriter, row map[string]string) bool {
				tt.onWrite(kea, w, row)
				return true
			}
			answer := saved(t, save(h, "null", lampWanted))
			assert.Equal(t, tt.saved, answer.Saved)
			assert.Equal(t, tt.why, answer.Why)
			assert.Len(t, kea.writes, 1)
		})
	}
}

func apply(ctx context.Context, h *Handler) *httptest.ResponseRecorder {
	return send(ctx, h, "POST", "/api/v1/dhcp/router/apply", "")
}

func TestApply(t *testing.T) {
	failsAndStops := func(k *fakeKea, w http.ResponseWriter) {
		k.status = "stopped"
		_, _ = io.WriteString(w, `{"status":"failed","status_msg":"Service failed to start."}`)
	}
	answers := func(status int) func(*fakeKea, http.ResponseWriter) {
		return func(_ *fakeKea, w http.ResponseWriter) { w.WriteHeader(status) }
	}
	for name, tt := range map[string]struct {
		status           string
		onApply          func(k *fakeKea, w http.ResponseWriter)
		applied, service string
		why              string
	}{
		"it runs":        {"running", nil, "yes", "running", ""},
		"it was stopped": {"stopped", nil, "yes", "running", ""},
		"it fails":       {"running", failsAndStops, "no", "stopped", "failed"},
		"it fails, and runs": {"running", func(_ *fakeKea, w http.ResponseWriter) {
			_, _ = io.WriteString(w, `{"status":"failed"}`)
		}, "no", "running", "failed"},
		"ok, and stopped": {"running", func(k *fakeKea, w http.ResponseWriter) {
			k.status = "stopped"
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		}, "no", "stopped", "failed"},
		"a broken answer": {"running", func(_ *fakeKea, w http.ResponseWriter) { w.WriteHeader(500) }, "unknown", "running", "failed"},
		// The restart can still be under way, and DHCP does not run now.
		"a broken answer, and stopped": {"running", func(k *fakeKea, w http.ResponseWriter) {
			k.status = "stopped"
			w.WriteHeader(500)
		}, "unknown", "stopped", "failed"},
		"ok, and no status": {"running", func(k *fakeKea, w http.ResponseWriter) {
			k.status = ""
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		}, "unknown", "unknown", "failed"},
		"an answer of another kind": {"running", func(_ *fakeKea, w http.ResponseWriter) {
			_, _ = io.WriteString(w, `{"status":"later"}`)
		}, "unknown", "running", "failed"},
		// What can be read of an unreadable answer says nothing.
		"an answer that cannot be read": {"running", func(_ *fakeKea, w http.ResponseWriter) {
			_, _ = io.WriteString(w, `{"status":"failed","Status":1}`)
		}, "unknown", "running", "failed"},
		"an answer of another kind, and stopped": {"running", func(k *fakeKea, w http.ResponseWriter) {
			k.status = "stopped"
			_, _ = io.WriteString(w, `{}`)
		}, "unknown", "stopped", "failed"},
		"the key is refused":    {"running", answers(401), "no", "running", "key_refused"},
		"the key may not apply": {"running", answers(403), "no", "running", "no_right"},
		"no right, and stopped": {"running", func(k *fakeKea, w http.ResponseWriter) {
			k.status = "stopped"
			w.WriteHeader(403)
		}, "no", "stopped", "no_right"},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := captureHandler(t)
			kea := newKea(t, h)
			kea.status = tt.status
			if tt.onApply != nil {
				kea.onApply = func(w http.ResponseWriter) { tt.onApply(kea, w) }
			}
			w := apply(context.Background(), h)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.JSONEq(t, `{"applied":"`+tt.applied+`","service":"`+tt.service+`","why":"`+tt.why+`"}`,
				string(decodeEnvelope(t, w).Data))
			assert.Equal(t, []string{"reconfigure"}, kea.writes)
		})
	}
}

// A person who closes the page does not stop an apply, and nobody starts a second one beside it. The
// gate is free while the router works.
func TestApplyRunsToItsOwnEnd(t *testing.T) {
	h, _ := captureHandler(t)
	kea := newKea(t, h)
	started, finish := make(chan struct{}), make(chan struct{})
	var held error
	var calls atomic.Int32
	kea.onApply = func(w http.ResponseWriter) {
		if calls.Add(1) > 1 {
			_, _ = io.WriteString(w, `{"status":"ok"}`)
			return
		}
		soon, end := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer end()
		if open, err := h.gate.Close(soon); err != nil {
			held = err
		} else {
			open()
		}
		kea.mu.Unlock() // the other requests read the router meanwhile
		close(started)
		<-finish
		kea.mu.Lock()
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}
	ctx, leave := context.WithCancel(context.Background())
	first := make(chan *httptest.ResponseRecorder)
	go func() { first <- apply(ctx, h) }()
	<-started
	leave()

	w := apply(context.Background(), h)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	close(finish)
	done := <-first
	require.Equal(t, http.StatusOK, done.Code, done.Body.String())
	assert.Contains(t, done.Body.String(), `"applied":"yes"`)
	assert.NoError(t, held)
	assert.Equal(t, []string{"reconfigure"}, kea.writes)
}
