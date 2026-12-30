package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// ginsys/shelly-manager#1124: another name, template, Wi-Fi or login for one device of a session that asks.

const (
	typedWiFiPassword  = "other-made-up-password"
	typedLoginPassword = "typed-made-up-login"
	typedChoice        = `{"name":"Made-up lamp","wifiName":"OtherNet","wifiPassword":"` + typedWiFiPassword +
		`","loginPassword":"` + typedLoginPassword + `"}`
)

func noTypedPassword(t *testing.T, text string) {
	t.Helper()
	assert.NotContains(t, text, typedWiFiPassword)
	assert.NotContains(t, text, typedLoginPassword)
}

func TestSessionChoice_TheTypedValuesGoToTheAgentAndToNoAnswer(t *testing.T) {
	b := newSessionHarness(t, nil)
	_, id, poll := startAskingWithADevice(t, b)

	code, out := b.admin(http.MethodPost, sessionRoute+"/devices/"+id+"/set-up-with", typedChoice)
	require.Equal(t, http.StatusOK, code, out)
	noTypedPassword(t, out)
	assert.Contains(t, out, `"state":"waiting"`)

	task := poll()
	assert.Contains(t, task, typedWiFiPassword)
	assert.Contains(t, task, "OtherNet")
	assert.NotContains(t, task, "made-up-login", "the login is not the agent's")

	_, out = b.admin(http.MethodGet, sessionRoute, "")
	noTypedPassword(t, out)
}

// The marker of a removed choice is the server's own: a caller that sends it gets a plain press.
func TestSessionChoice_ACallerCannotSayThatSomethingWasRemoved(t *testing.T) {
	b := newSessionHarness(t, nil)
	_, id, _ := startAskingWithADevice(t, b)
	code, out := b.admin(http.MethodPost, sessionRoute+"/devices/"+id+"/set-up-with", `{"removed":true}`)
	require.Equal(t, http.StatusOK, code, out)
	assert.NotContains(t, out, "typedRemoved")
}

func TestSessionChoice_Refusals(t *testing.T) {
	b := newSessionHarness(t, nil)
	_, id, poll := startAskingWithADevice(t, b)
	for body, want := range map[string]string{
		`{"wifiPassword":"short"}`: "The Wi-Fi password must be 8 to 63 characters long.",
		`{"wifiName":"a-name-that-is-longer-than-32-bytes","wifiPassword":"` + typedWiFiPassword + `"}`: "The Wi-Fi network name must be 1 to 32 bytes long.",
		// Without its password the device would get the network with the template's, and could not join.
		`{"wifiName":"OtherNet"}`: "Type the password of this Wi-Fi network.",
		`{"templateId":999}`:      "There is no such template.",
		`{"loginName":"admin"}`:   "Type a password for the login.",
		`{"loginName":"made-up","loginPassword":"` + typedLoginPassword + `"}`: "It does not fit every device.",
		`{"name":"` + strings.Repeat("a", 256) + `"}`:                          "The name is too long.",
		`nonsense`: "Invalid JSON",
		// A field this server does not know would leave a typed value out in silence.
		`{"login_password":"` + typedLoginPassword + `"}`:                          "Invalid JSON request body",
		`{"wifiName":"Other\u0000Net","wifiPassword":"` + typedWiFiPassword + `"}`: "A typed value holds a character that cannot be used.",
		`{"name":"made\u0000up"}`:                                                  "A typed value holds a character that cannot be used.",
	} {
		code, out := b.admin(http.MethodPost, sessionRoute+"/devices/"+id+"/set-up-with", body)
		assert.Equal(t, http.StatusBadRequest, code, "%s: %s", body, out)
		assert.Contains(t, out, want, body)
		noTypedPassword(t, out)
	}
	assert.NotContains(t, poll(), "made-up-password", "no press counted")
}

func TestSessionChoice_WaitsForTheUpdate(t *testing.T) {
	b := newSessionHarness(t, nil)
	_, id, _ := startAskingWithADevice(t, b)
	db := b.h.DB.GetDB()
	require.NoError(t, db.Exec("INSERT INTO running_servers (id, step, version, host, renewed_at) "+
		"VALUES ('older', 16, 'made-up', 'made-up', CAST(strftime('%s','now') AS integer))").Error)

	code, out := b.admin(http.MethodPost, sessionRoute+"/devices/"+id+"/set-up-with", typedChoice)
	assert.Equal(t, http.StatusConflict, code, out)
	assert.Contains(t, out, "Try again when the update is over.")
	noTypedPassword(t, out)
}

func TestSessionChoice_ADeletedTemplateAsksAgain(t *testing.T) {
	b := newSessionHarness(t, nil)
	_, id, poll := startAskingWithADevice(t, b)
	other := b.adminTemplate("garden", "global", wifiConfig)
	code, out := b.admin(http.MethodPost, sessionRoute+"/devices/"+id+"/set-up-with", `{"templateId":`+other+`}`)
	require.Equal(t, http.StatusOK, code, out)
	code, out = b.admin(http.MethodDelete, templatesPath+"/"+other, "")
	require.Less(t, code, http.StatusBadRequest, out)

	assert.NotContains(t, poll(), "made-up-password")
	_, out = b.admin(http.MethodGet, sessionRoute, "")
	assert.Contains(t, out, `"state":"asking"`)
	assert.Contains(t, out, "There is no such template.")
}

// choose puts what was typed into the row of a device that joins, as a press and its setup leave it.
func (s *joinServer) choose(row uint, choice string) {
	s.t.Helper()
	require.NoError(s.t, s.db.GetDB().Model(&database.ProvisioningSessionDevice{}).Where("id = ?", row).
		Update("choice", choice).Error)
}

func (s *joinServer) own(device uint) *configuration.DeviceConfiguration {
	s.t.Helper()
	own, err := s.h.applyConfig().GetDeviceOverrides(device)
	require.NoError(s.t, err)
	return own
}

func text(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// onOtherNet is a new device that joined the typed Wi-Fi.
func onOtherNet(t *testing.T) *joinDevice {
	t.Helper()
	d := newJoinDevice(t)
	d.ssid = "OtherNet"
	return d
}

// anotherTemplate is a second template, saved before the device of a row got its Wi-Fi.
func (s *joinServer) anotherTemplate() string {
	s.t.Helper()
	id := s.adminTemplate("garden", "global", joinTemplate)
	require.NoError(s.t, s.db.GetDB().Model(&database.ProvisioningSession{}).Where("id = ?", s.session).
		Update("started_at", time.Now().Add(time.Minute)).Error)
	return id
}

// keptAsOwn checks what was typed on the device record, and that a later send of the template leaves it.
func (s *joinServer) keptAsOwn(device uint) {
	s.t.Helper()
	require.NoError(s.t, s.h.applyConfig().RecomputeDesiredConfig(device))
	desired, _, err := s.h.applyConfig().GetDesiredConfig(device)
	require.NoError(s.t, err)
	require.NotNil(s.t, desired.WiFi)
	assert.Equal(s.t, "OtherNet", text(desired.WiFi.SSID))
	assert.Equal(s.t, typedWiFiPassword, text(desired.WiFi.Password))
	require.NotNil(s.t, desired.Auth)
	assert.Equal(s.t, "admin", text(desired.Auth.Username))
	assert.Equal(s.t, typedLoginPassword, text(desired.Auth.Password))
	own := s.own(device)
	require.NotNil(s.t, own.WiFi)
	require.NotNil(s.t, own.Auth)
}

func TestSessionChoice_ADeviceThatJoinedKeepsWhatWasTyped(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "json", Output: log})
	require.NoError(t, err)
	before := logging.GetDefault()
	logging.SetDefault(logger)
	t.Cleanup(func() { logging.SetDefault(before) })

	s := newJoinServer(t, joinTemplate)
	d := onOtherNet(t)
	d.hostname = "shellyplug-s-123456"
	s.answers(d)
	id := s.joins(database.SessionDone, 0)
	s.choose(id, typedChoice)

	s.look()
	s.look()
	s.look()

	row := s.row(id)
	require.Equal(t, database.SessionConfigured, row.State, row.Reason)
	assert.Empty(t, row.Chosen)
	assert.Equal(t, typedLoginPassword, d.password)
	listed, err := s.db.GetDevice(row.DeviceID)
	require.NoError(t, err)
	assert.Equal(t, "Made-up lamp", listed.Name, "the typed name, not the first host name")
	s.keptAsOwn(row.DeviceID)
	noTypedPassword(t, s.read())
	written, err := os.ReadFile(log)
	require.NoError(t, err)
	require.NotEmpty(t, written)
	noTypedPassword(t, string(written))
}

func TestSessionChoice_AnotherTemplateIsAssigned(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	other := s.anotherTemplate()
	d := newJoinDevice(t)
	s.answers(d)
	id := s.joins(database.SessionDone, 0)
	s.choose(id, `{"templateId":`+other+`}`)

	s.look()
	s.look()

	row := s.row(id)
	require.Equal(t, database.SessionConfigured, row.State, row.Reason)
	want, err := strconv.Atoi(other)
	require.NoError(t, err)
	assert.Equal(t, []uint{uint(want)}, s.assigned(row.DeviceID))
}

// A server stopped after it wrote the own settings and before the row ended: the next one still knows the
// chosen template and the typed values, and leaves a name that a person gave meanwhile.
func TestSessionChoice_AServerThatStoppedAfterTheWriteIsTakenOver(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	other := s.anotherTemplate()
	d := onOtherNet(t)
	s.answers(d)
	listed := addStandIn(t, s.h, d.address, standInMAC, "")
	require.NoError(t, s.db.GetDB().Model(&database.Device{}).Where("id = ?", listed.ID).Updates(map[string]any{
		"name": "kitchen", "last_seen": time.Now().Add(time.Hour)}).Error)
	id := s.joins(database.SessionSending, 0) // its claim ran out
	s.choose(id, `{"templateId":`+other+`,"wifiName":"OtherNet","wifiPassword":"`+typedWiFiPassword+
		`","loginPassword":"`+typedLoginPassword+`"}`)

	s.look()

	row := s.row(id)
	require.Equal(t, database.SessionConfigured, row.State, row.Reason)
	want, err := strconv.Atoi(other)
	require.NoError(t, err)
	assert.Equal(t, []uint{uint(want)}, s.assigned(row.DeviceID))
	kept, err := s.db.GetDevice(row.DeviceID)
	require.NoError(t, err)
	assert.Equal(t, "kitchen", kept.Name)
	s.keptAsOwn(row.DeviceID)
}

// A server whose claim was taken over writes nothing on the device record.
func TestSessionChoice_AServerThatLostItsClaimKeepsNothing(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	s.answers(d)
	listed := addStandIn(t, s.h, d.address, standInMAC, "")
	id := s.joins(database.SessionSending, 0)
	s.choose(id, typedChoice)

	state, _ := s.h.sendToJoined(context.Background(), s.row(id), "another claim", listed.ID)

	assert.Empty(t, state)
	if own := s.own(listed.ID); own != nil {
		assert.Nil(t, own.WiFi)
		assert.Nil(t, own.Auth)
	}
}

// Also where the send cannot be made: the typed values are on the device record.
func TestSessionChoice_WhatWasTypedIsKeptWhereNothingIsSent(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	s.answers(d)
	id := s.joins(database.SessionDone, 0)
	s.choose(id, `{"templateId":999,"wifiName":"OtherNet","wifiPassword":"`+typedWiFiPassword+
		`","loginPassword":"`+typedLoginPassword+`"}`)

	s.look()
	s.look()

	row := s.row(id)
	assert.Equal(t, database.SessionPartly, row.State)
	assert.Equal(t, "There is no such template.", row.Reason)
	assert.Empty(t, row.Chosen)
	own := s.own(row.DeviceID)
	require.NotNil(t, own.WiFi)
	assert.Equal(t, typedWiFiPassword, text(own.WiFi.Password))
	require.NotNil(t, own.Auth)
	assert.Equal(t, typedLoginPassword, text(own.Auth.Password))
}

// What was removed is not replaced by the template's values in silence.
func TestSessionChoice_LookAgainAfterTheValuesWereRemovedSendsNothing(t *testing.T) {
	s := newJoinServer(t, joinTemplate)
	d := newJoinDevice(t)
	s.answers(d)
	id := s.joins(database.SessionDone, 0)
	s.choose(id, typedChoice)
	require.NoError(t, s.h.provisionerStore().GiveUpJoined(context.Background(), id, s.row(id).JoinSince))
	answer := s.read()
	assert.Contains(t, answer, `"typedRemoved":true`)
	noTypedPassword(t, answer)

	code, out := s.admin(http.MethodPost, sessionRoute+"/devices/"+strconv.Itoa(int(id))+"/look-again", "")
	require.Equal(t, http.StatusOK, code, out)
	s.look()
	s.look()

	row := s.row(id)
	assert.Equal(t, database.SessionPartly, row.State)
	assert.Equal(t, "what you typed for this device was removed, so nothing was sent: "+
		"assign a template and send it from the page of the device", row.Reason)
	assert.Empty(t, d.written())
}
