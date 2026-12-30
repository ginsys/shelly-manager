package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/gate"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// ginsys/shelly-manager#1122: a device that got its Wi-Fi is found and sent the settings of the template.
// Every device here is a stand-in on 127.0.0.1, and the search is a function that names it.

const (
	joinWiFiPassword  = "made-up-password"
	joinLoginPassword = "made-up-login"
	joinTemplate      = `{"wifi":{"ssid":"HomeNet","password":"` + joinWiFiPassword + `"},` +
		`"system":{"device":{"name":"made-up plug"}},` +
		`"auth":{"enable":true,"user":"admin","pass":"` + joinLoginPassword + `"}}`
)

// joinDevice is a new Gen1 device: it has the Wi-Fi, no name and no login, and keeps what it is sent.
type joinDevice struct {
	mu                    sync.Mutex
	address               string
	name, user, password  string
	hostname              string
	ssid                  string   // the Wi-Fi it joined, "HomeNet" where empty
	writes                []string // the paths written to
	ignoreName, failLogin bool
	hold                  chan struct{} // a read of the settings waits for it
}

func newJoinDevice(t *testing.T) *joinDevice {
	t.Helper()
	d := &joinDevice{}
	d.address = standIn(t, d.serve)
	return d
}

func (d *joinDevice) serve(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	hold, locked := d.hold, d.password != ""
	user, password, _ := r.BasicAuth()
	refused := locked && r.URL.Path != "/shelly" && (user != d.user || password != d.password)
	d.mu.Unlock()
	if refused {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if hold != nil && r.URL.Path == "/settings" {
		<-hold
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_ = r.ParseForm()
	if r.Method == http.MethodPost {
		d.writes = append(d.writes, r.URL.Path)
		switch {
		case r.URL.Path == "/settings" && !d.ignoreName && r.Form.Get("name") != "":
			d.name = r.Form.Get("name")
		case r.URL.Path == "/settings/login" && d.failLogin:
			w.WriteHeader(http.StatusInternalServerError)
			return
		case r.URL.Path == "/settings/login":
			d.user, d.password = r.Form.Get("username"), r.Form.Get("password")
		}
	}
	switch r.URL.Path {
	case "/shelly":
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "SHPLG-S", "mac": standInMAC, "auth": locked, "fw": "1.14.0"})
	case "/settings":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name": d.name, "device": map[string]any{"type": "SHPLG-S", "mac": standInMAC, "hostname": d.hostname},
			"login":    map[string]any{"enabled": d.password != "", "username": d.user},
			"wifi_sta": map[string]any{"enabled": true, "ssid": cmp.Or(d.ssid, "HomeNet"), "ipv4_method": "dhcp"},
		})
	default:
		_, _ = fmt.Fprint(w, `{}`)
	}
}

func (d *joinDevice) written() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.writes...)
}

// joinServer is a server with a running session on its database. Its search names what found holds.
type joinServer struct {
	*baseHarness
	db       *database.Manager
	template string
	session  uint
	found    []discovery.ShellyDevice
	searches atomic.Int32
}

func (s *joinServer) search(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
	s.searches.Add(1)
	found := append([]discovery.ShellyDevice{}, s.found...)
	for i := range found {
		found[i].Discovered = time.Now()
	}
	return found, nil
}

// another is a second server on the same database with the same search.
func (s *joinServer) another() *Handler {
	s.t.Helper()
	cfg := testutil.TestConfig()
	cfg.Discovery.Automatic, cfg.Discovery.Networks = true, []string{"192.0.2.0/24"}
	svc := service.NewService(s.db, cfg)
	svc.SetDiscoverFunc(s.search)
	h := NewHandlerWithLogger(s.db, svc, testNotificationHandler(s.t, s.db), nil, logging.GetDefault())
	h.ConfigService = s.h.ConfigService
	h.SetAdminAPIKey("admin-secret")
	h.SetAgentAPIKey("agent-secret")
	s.t.Cleanup(h.WaitBackground)
	return h
}

func newJoinServer(t *testing.T, config string) *joinServer {
	t.Helper()
	b := newSessionHarness(t, nil)
	db, ok := b.h.DB.(*database.Manager)
	require.True(t, ok)
	s := &joinServer{baseHarness: b, db: db}
	b.h.gate = &gate.Gate{}
	b.h.Service.Config.Discovery.Automatic = true
	b.h.Service.Config.Discovery.Networks = []string{"192.0.2.0/24"}
	b.h.Service.SetDiscoverFunc(s.search)
	t.Cleanup(b.h.WaitBackground)
	s.template = b.adminTemplate("all", "global", config)
	code, out := b.admin(http.MethodPost, sessionRoute, `{"templateId":`+s.template+`}`)
	require.Equal(t, http.StatusCreated, code, out)
	var session database.ProvisioningSession
	require.NoError(t, s.db.GetDB().Last(&session).Error)
	s.session = session.ID
	return s
}

// joins makes the row of a device that got its Wi-Fi so long ago.
func (s *joinServer) joins(state string, ago time.Duration) uint {
	s.t.Helper()
	row := &database.ProvisioningSessionDevice{SessionID: s.session, Network: "shelly1-123456", MAC: standInMAC,
		State: state, JoinSince: time.Now().Add(-ago).UnixMilli()}
	require.NoError(s.t, s.db.GetDB().Create(row).Error)
	return row.ID
}

// answers lets the search find the device.
func (s *joinServer) answers(d *joinDevice) {
	s.found = []discovery.ShellyDevice{{ID: "made-up", IP: d.address, MAC: standInMAC, Model: "SHPLG-S", Generation: 1}}
}

// look is one tick of the server, with its work waited for.
func (s *joinServer) look() {
	s.h.LookForJoined()
	s.h.WaitBackground()
}

func (s *joinServer) row(id uint) database.ProvisioningSessionDevice {
	s.t.Helper()
	var row database.ProvisioningSessionDevice
	require.NoError(s.t, s.db.GetDB().First(&row, id).Error)
	return row
}

// read is the answer of the session, which names no password.
func (s *joinServer) read() string {
	s.t.Helper()
	code, out := s.admin(http.MethodGet, sessionRoute, "")
	require.Equal(s.t, http.StatusOK, code, out)
	assert.NotContains(s.t, out, joinWiFiPassword)
	assert.NotContains(s.t, out, joinLoginPassword)
	return out
}

// applied says whether the device reads as having what it is configured with.
func (s *joinServer) applied(device uint) bool {
	s.t.Helper()
	listed, err := s.db.GetDevice(device)
	require.NoError(s.t, err)
	return listed.ConfigApplied
}

func (s *joinServer) assigned(device uint) []uint {
	s.t.Helper()
	templates, err := s.h.applyConfig().GetDeviceTemplates(device)
	require.NoError(s.t, err)
	ids := []uint{}
	for _, template := range templates {
		ids = append(ids, template.ID)
	}
	return ids
}

func TestSessionJoin_ADeviceThatJoinedIsConfigured(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	s.answers(d)
	id := s.joins(database.SessionDone, 0)
	// Stop leaves a device that already has the Wi-Fi to be finished.
	code, out := s.admin(http.MethodPost, sessionRoute+"/stop", "")
	require.Equal(t, http.StatusOK, code, out)

	s.look() // searches
	s.look() // finds it in the list and sends
	s.look()

	row := s.row(id)
	require.Equal(t, database.SessionConfigured, row.State, row.Reason)
	assert.Equal(t, int32(1), s.searches.Load())
	assert.Equal(t, "made-up plug", d.name)
	assert.Equal(t, joinLoginPassword, d.password)
	assert.NotContains(t, d.written(), "/settings/sta", "the Wi-Fi it joined is not written")
	sent := slices.DeleteFunc(d.written(), func(path string) bool { return path == "/reboot" })
	require.NotEmpty(t, sent)
	assert.Equal(t, "/settings/login", sent[len(sent)-1], "the login is sent last")
	template, err := strconv.Atoi(s.template)
	require.NoError(t, err)
	assert.Equal(t, []uint{uint(template)}, s.assigned(row.DeviceID))
	listed, err := s.db.GetDevice(row.DeviceID)
	require.NoError(t, err)
	assert.Contains(t, listed.Settings, joinLoginPassword, "the login is stored")
	assert.True(t, s.applied(row.DeviceID))
	answer := s.read()
	assert.Contains(t, answer, `"state":"configured"`)
	assert.Contains(t, answer, fmt.Sprintf(`"deviceId":%d`, row.DeviceID))
}

// ginsys/shelly-manager#1127: the search adds the device that joined, so the list names it by its host
// name. The name that the template sends is the one on the device.
func TestSessionJoin_ADeviceThatJoinedIsListedUnderItsHostName(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	d.hostname = "shellyplug-s-123456"
	s.answers(d)
	id := s.joins(database.SessionDone, 0)

	s.look()
	s.look()

	row := s.row(id)
	require.Equal(t, database.SessionConfigured, row.State, row.Reason)
	listed, err := s.db.GetDevice(row.DeviceID)
	require.NoError(t, err)
	assert.Equal(t, "shellyplug-s-123456", listed.Name)
	assert.Equal(t, "shellyplug-s-123456", listed.Hostname)
	assert.Equal(t, "made-up plug", d.name)
}

func TestSessionJoin_ASendThatDoesNotArriveIsNotConfigured(t *testing.T) {
	for name, c := range map[string]struct {
		device func(*joinDevice)
		change bool
		reason string
	}{
		"the login write fails":       {device: func(d *joinDevice) { d.failLogin = true }},
		"a setting reads back unlike": {device: func(d *joinDevice) { d.ignoreName = true }},
		"a login nobody knows": {device: func(d *joinDevice) { d.user, d.password = "other", "unknown" },
			reason: "login"},
		"the template changed since": {device: func(*joinDevice) {}, change: true, reason: "the template changed"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newJoinServer(t, joinTemplate)
			d := newJoinDevice(t)
			c.device(d)
			s.answers(d)
			id := s.joins(database.SessionDone, time.Second)
			if c.change {
				require.NoError(t, s.db.GetDB().Exec("UPDATE config_templates SET updated_at = ? WHERE id = ?",
					time.Now().Add(time.Minute), s.template).Error)
			}

			s.look()
			s.look()

			row := s.row(id)
			assert.Equal(t, database.SessionPartly, row.State)
			assert.NotEmpty(t, row.Reason)
			assert.Contains(t, row.Reason, c.reason)
			assert.NotContains(t, row.Reason, joinWiFiPassword)
			assert.NotContains(t, row.Reason, joinLoginPassword)
			if row.DeviceID != 0 {
				assert.False(t, s.applied(row.DeviceID), "it does not read as applied")
			}
			s.read()
		})
	}
}

// A Gen1 firmware can lack a setting: the send leaves it out, and the row names it, also where the send
// does not arrive for another reason.
func TestSessionJoin_ASettingTheDeviceDoesNotHaveIsNotConfigured(t *testing.T) {
	for name, c := range map[string]struct{ unlike, changed bool }{
		"the rest arrives": {}, "the rest does not": {unlike: true}, "the template changed since": {changed: true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newJoinServer(t, strings.Replace(joinTemplate, `"made-up plug"`, `"made-up plug","eco_mode":true`, 1))
			d := newJoinDevice(t)
			d.ignoreName = c.unlike
			s.answers(d)
			id := s.joins(database.SessionDone, time.Second)
			if c.changed {
				require.NoError(t, s.db.GetDB().Exec("UPDATE config_templates SET updated_at = ? WHERE id = ?",
					time.Now().Add(time.Minute), s.template).Error)
			}

			s.look()
			s.look()

			row := s.row(id)
			assert.Equal(t, database.SessionPartly, row.State)
			assert.Contains(t, row.Reason, "Eco mode")
		})
	}
}

// ginsys/shelly-manager#1190: what the model of the device does not have is left out and said, and
// the device reads as configured.
func TestSessionJoin_WhatTheModelDoesNotHaveIsSaidAndTheDeviceIsConfigured(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	// A base template must fit every device to start a session, so the part that the plug lacks
	// comes from a template of the device's own.
	d := newJoinDevice(t)
	listed := addStandIn(t, s.h, d.address, standInMAC, "")
	own, err := strconv.Atoi(s.adminTemplate("own", "global", `{"roller":{"max_open_time":20}}`))
	require.NoError(t, err)
	require.NoError(t, s.h.applyConfig().AddTemplateToDevice(listed.ID, uint(own), -1))
	s.answers(d)
	id := s.joins(database.SessionDone, 0)

	s.look()
	s.look()

	row := s.row(id)
	assert.Equal(t, database.SessionConfigured, row.State, row.Reason)
	assert.Equal(t, "not on this model: Roller/Shutter Settings", row.Reason)
	assert.Contains(t, s.read(), "not on this model")
}

// A found device that cannot be sent to waits for its time and then ends: it is not tried for ever.
func TestSessionJoin_AFoundDeviceThatCannotBeSentToEnds(t *testing.T) {
	for name, c := range map[string]struct {
		block  func(*testing.T, *joinServer, uint)
		waits  bool
		reason string
	}{
		"the template cannot be read": {waits: true, reason: "template",
			block: func(t *testing.T, s *joinServer, _ uint) {
				require.NoError(t, s.db.GetDB().Exec("ALTER TABLE config_templates RENAME TO gone").Error)
			}},
		// No case within the time: each wait for the lock takes applyLockWait.
		"another send holds the device": {reason: "busy",
			block: func(t *testing.T, s *joinServer, device uint) {
				unlock, _, err := s.h.applyConfig().LockDevice(context.Background(), device, time.Second)
				require.NoError(t, err)
				t.Cleanup(unlock)
			}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newJoinServer(t, joinTemplate)
			d := newJoinDevice(t)
			listed := addStandIn(t, s.h, d.address, standInMAC, "")
			require.NoError(t, s.db.GetDB().Model(&database.Device{}).Where("id = ?", listed.ID).
				Update("last_seen", time.Now().Add(time.Hour)).Error)
			id := s.joins(database.SessionDone, time.Second)
			c.block(t, s, listed.ID)
			if c.waits {
				s.look()
				require.Equal(t, database.SessionDone, s.row(id).State)
			}
			require.NoError(t, s.db.GetDB().Model(&database.ProvisioningSessionDevice{}).Where("id = ?", id).
				Update("join_since", time.Now().Add(-joinLimit).UnixMilli()).Error)

			s.look()

			row := s.row(id)
			assert.Equal(t, database.SessionPartly, row.State)
			assert.Contains(t, row.Reason, c.reason)
		})
	}
}

func TestSessionJoin_ADeviceThatNeverComes(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	id := s.joins(database.SessionDone, 0)

	for range 5 {
		s.look()
	}
	assert.Equal(t, int32(1), s.searches.Load(), "one search, then a pause")
	assert.Equal(t, database.SessionDone, s.row(id).State)

	// Its time is over, and a search ran since it began to wait.
	require.NoError(t, s.db.GetDB().Model(&database.ProvisioningSessionDevice{}).Where("id = ?", id).
		Update("join_since", time.Now().Add(-joinLimit).UnixMilli()).Error)
	s.look()
	assert.Equal(t, database.SessionNotSeen, s.row(id).State)
	assert.Contains(t, s.read(), `"state":"not_seen"`)

	searches := s.searches.Load()
	s.look()
	assert.Equal(t, searches, s.searches.Load(), "nothing waits, so nothing is searched")

	code, out := s.admin(http.MethodPost, sessionRoute+"/devices/"+strconv.Itoa(int(id))+"/look-again", "")
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, database.SessionDone, s.row(id).State)
	code, out = s.admin(http.MethodPost, sessionRoute+"/devices/"+strconv.Itoa(int(id))+"/look-again", "")
	assert.Equal(t, http.StatusConflict, code, out)
}

// A search can end between the look in the list and the read of the search.
func TestSessionJoin_LooksOnceMoreBeforeGivingUp(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	id := s.joins(database.SessionDone, 0)
	s.look() // a search that finds nothing
	require.NoError(t, s.db.GetDB().Model(&database.ProvisioningSessionDevice{}).Where("id = ?", id).
		Update("join_since", time.Now().Add(-joinLimit).UnixMilli()).Error)
	listed := addStandIn(t, s.h, d.address, standInMAC, "")
	require.NoError(t, s.db.GetDB().Model(&database.Device{}).Where("id = ?", listed.ID).
		Update("last_seen", time.Now().Add(time.Hour)).Error)

	s.h.searchForJoined(context.Background(), []database.ProvisioningSessionDevice{s.row(id)}, time.Now())

	require.Equal(t, database.SessionDone, s.row(id).State)
	s.look()
	assert.Equal(t, database.SessionConfigured, s.row(id).State, s.row(id).Reason)
}

func TestSessionJoin_AListedDeviceIsKeptWhereASearchCannotStart(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	id := s.joins(database.SessionDone, 0)
	s.look() // a search that finds nothing
	require.NoError(t, s.db.GetDB().Model(&database.ProvisioningSessionDevice{}).Where("id = ?", id).
		Update("join_since", time.Now().Add(-joinLimit).UnixMilli()).Error)
	listed := addStandIn(t, s.h, d.address, standInMAC, "")
	require.NoError(t, s.db.GetDB().Model(&database.Device{}).Where("id = ?", listed.ID).
		Update("last_seen", time.Now().Add(time.Hour)).Error)
	// A later device asks for a search, and the configured network does not let one start.
	later := s.row(id)
	later.ID, later.Network, later.MAC = 0, "shelly1-654321", "A4CF12000000"
	later.JoinSince = time.Now().Add(2 * time.Second).UnixMilli()
	require.NoError(t, s.db.GetDB().Create(&later).Error)
	s.h.Service.Config.Discovery.Networks = []string{"2001:db8::/64"}

	s.h.searchForJoined(context.Background(), []database.ProvisioningSessionDevice{s.row(id), later}, time.Now())

	assert.Equal(t, database.SessionDone, s.row(id).State, s.row(id).Reason)
}

func TestSessionJoin_WaitsForAnotherSearch(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	id := s.joins(database.SessionDone, joinLimit+time.Second)
	claimed, err := database.ClaimDeviceSearch(s.db.GetDB(), &database.DeviceSearch{RunID: "of a person"}, time.Now())
	require.NoError(t, err)
	require.True(t, claimed)

	s.look()

	assert.Zero(t, s.searches.Load())
	assert.Equal(t, database.SessionDone, s.row(id).State, "it is not given up before a search of its own")
}

func TestSessionJoin_NothingWaitsSoNothingIsSearched(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	s.h.Service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		t.Error("a search without a waiting device")
		return nil, nil
	})

	s.look()
}

func TestSessionJoin_AServerThatDoesNotSearchByItselfSaysSo(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	s.h.Service.Config.Discovery.Automatic = false
	id := s.joins(database.SessionDone, 0)

	s.look()
	assert.Contains(t, s.read(), "This server does not search by itself")

	require.NoError(t, s.db.GetDB().Model(&database.ProvisioningSessionDevice{}).Where("id = ?", id).
		Update("join_since", time.Now().Add(-joinLimit).UnixMilli()).Error)
	s.look()
	assert.Zero(t, s.searches.Load())
	assert.Equal(t, database.SessionNotSeen, s.row(id).State)
}

func TestSessionJoin_TwoServersSendOnce(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	s.answers(d)
	id := s.joins(database.SessionDone, 0)
	s.look()
	other := s.another()
	hold := make(chan struct{})
	d.mu.Lock()
	d.hold = hold
	d.mu.Unlock()

	s.h.LookForJoined()
	other.LookForJoined()
	assert.Equal(t, database.SessionSending, s.row(id).State)
	assert.Zero(t, s.row(id).ClaimedAt%1000, "the claim is on the database's clock, in whole seconds")
	assert.Contains(t, s.read(), `"state":"sending"`)
	close(hold)
	s.h.WaitBackground()
	other.WaitBackground()

	assert.Equal(t, database.SessionConfigured, s.row(id).State, s.row(id).Reason)
	logins := 0
	for _, path := range d.written() {
		if path == "/settings/login" {
			logins++
		}
	}
	assert.Equal(t, 1, logins)
	assert.Equal(t, int32(1), s.searches.Load())
}

// held is a channel that keeps a stand-in waiting, and what lets it go, also when the test has failed.
func held(t *testing.T) (chan struct{}, func()) {
	hold := make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(release)
	return hold, release
}

// shut waits until a close of the gate keeps new holders out, while it still waits for the others, or has
// ended: then nobody held the gate.
func (s *joinServer) shut(wait time.Duration) <-chan error {
	closed := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		open, err := s.h.Gate().Close(ctx)
		if err == nil {
			open()
		}
		closed <- err
	}()
	require.Eventually(s.t, func() bool {
		leave, ok := s.h.Gate().Enter()
		leave()
		return !ok || len(closed) > 0
	}, 5*time.Second, time.Millisecond)
	return closed
}

// While a backup is put back the gate is closed: a look claims, searches and ends nothing.
func TestSessionJoin_AClosedGateStopsALook(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	id := s.joins(database.SessionDone, joinLimit+time.Second)
	open, err := s.h.Gate().Close(context.Background())
	require.NoError(t, err)

	s.look()

	open()
	assert.Zero(t, s.searches.Load())
	assert.Equal(t, database.SessionDone, s.row(id).State)
}

// A put back that waits for a look lets nothing new start in it.
func TestSessionJoin_ACloseThatWaitsForALookStartsNothing(t *testing.T) {
	for name, listed := range map[string]bool{"a device to send to": true, "a device to search for": false} {
		t.Run(name, func(t *testing.T) {
			s := newJoinServer(t, joinTemplate)
			d := newJoinDevice(t)
			if listed {
				device := addStandIn(t, s.h, d.address, standInMAC, "")
				require.NoError(t, s.db.GetDB().Model(&database.Device{}).Where("id = ?", device.ID).
					Update("last_seen", time.Now().Add(time.Hour)).Error)
			}
			id := s.joins(database.SessionDone, time.Second)
			var once sync.Once
			var closed <-chan error
			require.NoError(t, s.db.GetDB().Callback().Query().After("gorm:query").Register("test:shut", func(tx *gorm.DB) {
				if tx.Statement.Table == "provisioning_session_devices" {
					once.Do(func() { closed = s.shut(5 * time.Second) })
				}
			}))

			s.look()

			require.NotNil(t, closed)
			assert.NoError(t, <-closed, "it gets the gate once the look ends")
			assert.Zero(t, s.searches.Load())
			assert.Empty(t, d.written())
			assert.Equal(t, database.SessionDone, s.row(id).State)
		})
	}
}

// A send and a search each hold the gate until they end.
func TestSessionJoin_WorkUnderWayKeepsTheGateOpen(t *testing.T) {
	t.Run("a send", func(t *testing.T) {
		s := newJoinServer(t, joinTemplate)
		d := newJoinDevice(t)
		s.answers(d)
		id := s.joins(database.SessionDone, 0)
		s.look()
		hold, release := held(t)
		d.mu.Lock()
		d.hold = hold
		d.mu.Unlock()

		s.h.LookForJoined()

		assert.ErrorIs(t, <-s.shut(50*time.Millisecond), gate.ErrBusy)
		release()
		s.h.WaitBackground()
		assert.NoError(t, <-s.shut(time.Second))
		assert.Equal(t, database.SessionConfigured, s.row(id).State, s.row(id).Reason)
	})
	t.Run("a search", func(t *testing.T) {
		s := newJoinServer(t, joinTemplate)
		hold, release := held(t)
		s.h.Service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
			<-hold
			return nil, nil
		})
		s.joins(database.SessionDone, 0)

		s.h.LookForJoined()

		assert.ErrorIs(t, <-s.shut(50*time.Millisecond), gate.ErrBusy)
		release()
		s.h.WaitBackground()
		assert.NoError(t, <-s.shut(time.Second))
	})
}

// A row that waited an hour, as one of an old backup or of a server that was off, gets nothing by itself.
func TestSessionJoin_AnHourLaterNothingIsSent(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	listed := addStandIn(t, s.h, d.address, standInMAC, "")
	require.NoError(t, s.db.GetDB().Model(&database.Device{}).Where("id = ?", listed.ID).
		Update("last_seen", time.Now().Add(time.Hour)).Error)
	s.answers(d)
	id := s.joins(database.SessionDone, 2*time.Hour)

	s.look()

	assert.Equal(t, database.SessionNotSeen, s.row(id).State)
	assert.Empty(t, d.written())
	assert.Zero(t, s.searches.Load())

	code, out := s.admin(http.MethodPost, sessionRoute+"/devices/"+strconv.Itoa(int(id))+"/look-again", "")
	require.Equal(t, http.StatusOK, code, out)
	s.look()
	assert.Equal(t, database.SessionConfigured, s.row(id).State, s.row(id).Reason)
}

// A put back clears the session's template number: what has that number now is another template.
func TestSessionJoin_AfterAPutBackNothingIsSent(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	s.answers(d)
	id := s.joins(database.SessionDone, time.Second)
	require.NoError(t, s.db.GetDB().Model(&database.ProvisioningSession{}).Where("id = ?", s.session).
		Update("template_id", 0).Error)

	s.look()
	s.look()

	row := s.row(id)
	assert.Equal(t, database.SessionPartly, row.State)
	assert.Equal(t, "a backup was put back since this setup, so nothing was sent: "+
		"assign a template and send it from the page of the device", row.Reason)
	assert.Empty(t, d.written())
}

// A server died, or was stopped, during a send: the one that takes over sends the template's settings, not the
// old ones, also where the login was set already and the list holds none.
func TestSessionJoin_ATakeOverComputesTheSettingsAgain(t *testing.T) {
	for name, login := range map[string]string{
		"before the login": "", "after the login was set": joinLoginPassword,
	} {
		t.Run(name, func(t *testing.T) {
			s := newJoinServer(t, joinTemplate)
			d := newJoinDevice(t)
			if login != "" {
				d.user, d.password = "admin", login
			}
			listed := addStandIn(t, s.h, d.address, standInMAC, "")
			require.NoError(t, s.db.GetDB().Model(&database.Device{}).Where("id = ?", listed.ID).Updates(map[string]any{
				"template_ids": "[" + s.template + "]", "last_seen": time.Now().Add(time.Hour)}).Error)
			s.answers(d)
			id := s.joins(database.SessionSending, 0) // its claim ran out

			s.look()

			assert.Equal(t, database.SessionConfigured, s.row(id).State, s.row(id).Reason)
			assert.Equal(t, "made-up plug", d.name)
			assert.Equal(t, joinLoginPassword, d.password)
		})
	}
}

// A setup whose task nobody ended is ended by the server. Where the task was silent for longer than a row may
// wait, as after the server was off, nothing is looked for or sent until a person asks.
func TestSessionJoin_ATaskFoundStale(t *testing.T) {
	stale := func(t *testing.T, silent time.Duration) (*joinServer, *joinDevice, uint) {
		t.Helper()
		s := newJoinServer(t, joinTemplate)
		d := newJoinDevice(t)
		since := time.Now().Add(-silent)
		require.NoError(t, s.db.GetDB().Create(&database.ProvisioningTask{TaskID: "made-up-task", Type: named.TaskType,
			Status: "in_progress", AgentID: "made-up-agent", CreatedAt: since, UpdatedAt: since}).Error)
		row := &database.ProvisioningSessionDevice{SessionID: s.session, Network: "shelly1-123456", MAC: standInMAC,
			State: database.SessionSettingUp, TaskID: "made-up-task"}
		require.NoError(t, s.db.GetDB().Create(row).Error)
		return s, d, row.ID
	}
	t.Run("for longer than a row waits", func(t *testing.T) {
		s, d, id := stale(t, 2*time.Hour)

		s.look()

		assert.Equal(t, database.SessionNotSeen, s.row(id).State)
		assert.NotEmpty(t, s.row(id).Reason, "it can be set up again")
		assert.Zero(t, s.searches.Load())
		assert.Empty(t, d.written())

		code, out := s.admin(http.MethodPost, sessionRoute+"/devices/"+strconv.Itoa(int(id))+"/look-again", "")
		require.Equal(t, http.StatusOK, code, out)
		s.look()
		assert.Equal(t, int32(1), s.searches.Load())
	})
	// The server was off, and the agent's report comes before the first look.
	t.Run("and reported right after the start", func(t *testing.T) {
		s, d, id := stale(t, 2*time.Hour)

		s.h.SettleSessions()
		_, err := s.h.provisionerStore().UpdateTaskStatus(context.Background(),
			database.ProvisionerActor{Privileged: true}, "made-up-task", "completed", nil, time.Now())
		require.NoError(t, err)
		s.look()

		assert.Equal(t, database.SessionNotSeen, s.row(id).State)
		assert.Zero(t, s.searches.Load())
		assert.Empty(t, d.written())
	})
	t.Run("for less", func(t *testing.T) {
		s, _, id := stale(t, 30*time.Minute)
		before := time.Now()

		s.look()

		row := s.row(id)
		assert.Equal(t, database.SessionNotKnown, row.State)
		assert.GreaterOrEqual(t, row.JoinSince, before.UnixMilli(), "it waits from when it was ended")
		assert.Equal(t, int32(1), s.searches.Load())
	})
}

// Discovery stores a new device first and its model and generation in a second write: between the two there
// is nothing to send to yet.
func TestSessionJoin_ADeviceWithoutAReadingIsNotSentTo(t *testing.T) {
	for name, mac := range map[string]string{"with its hardware address": standInMAC, "added by hand without one": ""} {
		t.Run(name, func(t *testing.T) {
			s := newJoinServer(t, joinTemplate)
			d := newJoinDevice(t)
			listed := addStandIn(t, s.h, d.address, mac, "")
			require.NoError(t, s.db.GetDB().Model(&database.Device{}).Where("id = ?", listed.ID).
				Updates(map[string]any{"settings": "{}", "last_seen": time.Now().Add(time.Hour)}).Error)
			s.answers(d)
			id := s.joins(database.SessionDone, 0)

			s.look() // not yet found: searches, which fills it in
			assert.Empty(t, d.written())
			s.look()

			row := s.row(id)
			require.Equal(t, database.SessionConfigured, row.State, row.Reason)
			assert.Equal(t, listed.ID, row.DeviceID)
		})
	}
}

// The server that claimed a device died: its claim runs out and another finishes.
func TestSessionJoin_ADeadServersDeviceIsTakenOver(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	s.answers(d)
	id := s.joins(database.SessionDone, 0)
	s.look()
	claimed := func(at time.Time) {
		require.NoError(t, s.db.GetDB().Model(&database.ProvisioningSessionDevice{}).Where("id = ?", id).
			Updates(map[string]any{"state": database.SessionSending, "claim": "dead", "claimed_at": at.UnixMilli()}).Error)
	}

	claimed(time.Now())
	s.look()
	assert.Equal(t, database.SessionSending, s.row(id).State, "its claim holds")

	claimed(time.Now().Add(-database.SessionClaimLimit - time.Second))
	s.look()
	assert.Equal(t, database.SessionConfigured, s.row(id).State, s.row(id).Reason)
}

// Found is a device the list shows at an address and saw since it began to wait.
func TestSessionJoin_AnOldEntryOfTheListIsNotFound(t *testing.T) {
	for name, entry := range map[string]map[string]any{
		"not seen since it got the Wi-Fi": {"last_seen": time.Now().Add(-time.Hour)},
		"its address is another's now":    {"ip": nil, "last_seen": time.Now().Add(time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			s := newJoinServer(t, joinTemplate)
			d := newJoinDevice(t)
			listed := addStandIn(t, s.h, d.address, standInMAC, "")
			require.NoError(t, s.db.GetDB().Model(&database.Device{}).Where("id = ?", listed.ID).Updates(entry).Error)
			id := s.joins(database.SessionDone, 0)

			s.look()
			s.look()

			assert.Equal(t, database.SessionDone, s.row(id).State)
			assert.Empty(t, d.written())
		})
	}
}

// A device whose own settings name another Wi-Fi password than the one it got does not read as configured:
// the password is not sent, and no device reports it.
func TestSessionJoin_AnotherWiFiPasswordIsNotConfigured(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	listed := addStandIn(t, s.h, d.address, standInMAC, "")
	own, err := strconv.Atoi(s.adminTemplate("own", "global",
		`{"wifi":{"ssid":"HomeNet","password":"another-made-up-one"}}`))
	require.NoError(t, err)
	template, err := strconv.Atoi(s.template)
	require.NoError(t, err)
	require.NoError(t, s.h.applyConfig().AddTemplateToDevice(listed.ID, uint(template), -1))
	require.NoError(t, s.h.applyConfig().AddTemplateToDevice(listed.ID, uint(own), -1))
	s.answers(d)
	id := s.joins(database.SessionDone, 0)

	s.look()
	s.look()

	row := s.row(id)
	assert.Equal(t, database.SessionPartly, row.State)
	assert.Contains(t, row.Reason, "another Wi-Fi password")
	assert.NotContains(t, row.Reason, "another-made-up-one")
	assert.False(t, s.applied(row.DeviceID))
}

// The claim of a dead server ran out and the list no longer shows the device: it is not sent to for ever.
func TestSessionJoin_ADeadServersDeviceThatIsGoneReadsNotSeen(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	id := s.joins(database.SessionSending, joinLimit+time.Second)

	s.look()
	s.look()

	assert.Equal(t, database.SessionNotSeen, s.row(id).State)
}

// The session's template goes first, so a device's own template wins, also over the Wi-Fi: that one is
// not written.
func TestSessionJoin_AListedDevicesOwnTemplateNamesAnotherWiFi(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	listed := addStandIn(t, s.h, d.address, standInMAC, "")
	own, err := strconv.Atoi(s.adminTemplate("own", "global",
		`{"wifi":{"ssid":"OtherNet","password":"another-made-up-one"}}`))
	require.NoError(t, err)
	require.NoError(t, s.h.applyConfig().AddTemplateToDevice(listed.ID, uint(own), -1))
	s.answers(d)
	id := s.joins(database.SessionDone, 0)

	s.look()
	s.look()

	row := s.row(id)
	assert.Equal(t, database.SessionPartly, row.State)
	assert.NotContains(t, row.Reason, "another-made-up-one")
	assert.NotContains(t, d.written(), "/settings/sta")
	assert.False(t, s.applied(listed.ID))
}

// A listed device that is set up again keeps its templates, and they win over the session's.
func TestSessionJoin_AListedDeviceKeepsItsTemplates(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	listed := addStandIn(t, s.h, d.address, standInMAC, "")
	own, err := strconv.Atoi(s.adminTemplate("own", "global", `{"system":{"device":{"name":"kept"}}}`))
	require.NoError(t, err)
	template, err := strconv.Atoi(s.template)
	require.NoError(t, err)
	require.NoError(t, s.h.applyConfig().AddTemplateToDevice(listed.ID, uint(own), -1))
	s.answers(d)
	id := s.joins(database.SessionDone, 0)

	s.look()
	s.look()

	assert.Equal(t, database.SessionConfigured, s.row(id).State, s.row(id).Reason)
	assert.Equal(t, []uint{uint(template), uint(own)}, s.assigned(listed.ID))
	assert.Equal(t, "kept", d.name)
}

// A setup that was not known to have worked is searched for like the others, and can be run again only when
// the device was not seen.
func TestSessionJoin_NotKnown(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	id := s.joins(database.SessionNotKnown, 0)
	require.NoError(t, s.db.GetDB().Model(&database.ProvisioningSessionDevice{}).Where("id = ?", id).
		Update("reason", "it is not known").Error)
	again := sessionRoute + "/devices/" + strconv.Itoa(int(id)) + "/set-up-again"

	s.look()
	answer := s.read()
	assert.Contains(t, answer, `"state":"done"`)
	assert.False(t, strings.Contains(answer, "it is not known"), answer)
	code, out := s.admin(http.MethodPost, again, "")
	assert.Equal(t, http.StatusConflict, code, out)

	require.NoError(t, s.db.GetDB().Model(&database.ProvisioningSessionDevice{}).Where("id = ?", id).
		Update("join_since", time.Now().Add(-joinLimit).UnixMilli()).Error)
	s.look()
	assert.Equal(t, database.SessionNotSeen, s.row(id).State)
	code, out = s.admin(http.MethodPost, again, "")
	assert.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, database.SessionWaiting, s.row(id).State)
}
