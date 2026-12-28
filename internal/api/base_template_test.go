package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/testutil"
)

// ginsys/shelly-manager#1120: one template is marked as the base template.

const templatesPath = "/api/v1/config/templates/new"

type baseHarness struct {
	t      *testing.T
	h      *Handler
	router *mux.Router
}

func newBaseHarness(t *testing.T) *baseHarness {
	t.Helper()
	handler, cleanup := setupTemplateScopeHandler(t)
	t.Cleanup(cleanup)
	return &baseHarness{t: t, h: handler, router: SetupRoutes(handler)}
}

func (b *baseHarness) call(method, path, body string) (int, string) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", "made-up-client")
	b.router.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func (b *baseHarness) template(name, scope, config string) uint {
	b.t.Helper()
	code, out := b.call(http.MethodPost, templatesPath,
		`{"name":"`+name+`","scope":"`+scope+`","config":`+config+`}`)
	require.Equal(b.t, http.StatusCreated, code, out)
	var created struct {
		Data struct {
			Template struct {
				ID uint `json:"id"`
			} `json:"template"`
		} `json:"data"`
	}
	require.NoError(b.t, json.Unmarshal([]byte(out), &created))
	return created.Data.Template.ID
}

func basePath(id uint) string { return templatesPath + "/" + strconv.Itoa(int(id)) + "/base" }

func (b *baseHarness) mark(id uint) (int, string) { return b.call(http.MethodPut, basePath(id), "") }

func (b *baseHarness) unmark(id uint) (int, string) {
	return b.call(http.MethodDelete, basePath(id), "")
}

type baseRow struct {
	ID          uint     `json:"id"`
	Name        string   `json:"name"`
	IsBase      bool     `json:"base_template"`
	BaseRefused []string `json:"base_refused"`
}

func (b *baseHarness) one(id uint) baseRow {
	b.t.Helper()
	code, out := b.call(http.MethodGet, templatesPath+"/"+strconv.Itoa(int(id)), "")
	require.Equal(b.t, http.StatusOK, code, out)
	var got struct {
		Data struct {
			Template baseRow `json:"template"`
		} `json:"data"`
	}
	require.NoError(b.t, json.Unmarshal([]byte(out), &got))
	return got.Data.Template
}

// marked are the names of the templates the list says are the base template.
func (b *baseHarness) marked() []string {
	b.t.Helper()
	code, out := b.call(http.MethodGet, templatesPath, "")
	require.Equal(b.t, http.StatusOK, code, out)
	var list struct {
		Data struct {
			Templates []baseRow `json:"templates"`
		} `json:"data"`
	}
	require.NoError(b.t, json.Unmarshal([]byte(out), &list))
	names := []string{}
	for _, row := range list.Data.Templates {
		if row.IsBase {
			names = append(names, row.Name)
		}
	}
	return names
}

func (b *baseHarness) rows() int64 {
	b.t.Helper()
	var rows int64
	require.NoError(b.t, b.h.DB.GetDB().Table("base_templates").Count(&rows).Error)
	return rows
}

func (b *baseHarness) mustMark(id uint) string {
	b.t.Helper()
	code, out := b.mark(id)
	require.Equal(b.t, http.StatusOK, code, out)
	return out
}

const cloudOn = `{"cloud":{"enable":true}}`

func TestBaseTemplate_MarkMoveAndTakeOff(t *testing.T) {
	b := newBaseHarness(t)
	first := b.template("made-up a", "global", cloudOn)
	second := b.template("made-up b", "group", cloudOn)
	assert.Empty(t, b.marked())

	assert.NotContains(t, b.mustMark(first), `"previous"`)
	assert.Equal(t, []string{"made-up a"}, b.marked())
	assert.True(t, b.one(first).IsBase)
	assert.False(t, b.one(second).IsBase)

	assert.Contains(t, b.mustMark(second), `"previous":"made-up a"`)
	assert.Equal(t, []string{"made-up b"}, b.marked())
	assert.Equal(t, int64(1), b.rows())

	assert.NotContains(t, b.mustMark(second), `"previous"`)
	assert.Equal(t, int64(1), b.rows())

	// Taking the mark off a template that does not have it leaves it where it is.
	code, out := b.unmark(first)
	require.Equal(t, http.StatusNoContent, code, out)
	assert.Equal(t, []string{"made-up b"}, b.marked())

	for range 2 {
		code, out = b.unmark(second)
		require.Equal(t, http.StatusNoContent, code, out)
		assert.Empty(t, b.marked())
		assert.Equal(t, int64(0), b.rows())
	}

	code, out = b.mark(99)
	assert.Equal(t, http.StatusNotFound, code, out)
	assert.Contains(t, out, "Template")
}

func TestBaseTemplate_RefusedWithTheReason(t *testing.T) {
	const (
		notFitting = "It does not fit every device."
		noPassword = "It names a Wi-Fi network but has no saved password for it."
		apOff      = "It switches the access point off and also gives a Wi-Fi name or password. " +
			"A second generation device does not take both in one send."
	)
	cases := []struct{ name, scope, config, stored, reason string }{
		{name: "no setting", scope: "global", config: `{}`, reason: "It holds no setting."},
		// None of these is ever sent.
		{name: "only empty Wi-Fi values", scope: "global", config: `{"wifi":{"ssid":"","password":""}}`,
			reason: "It holds no setting."},
		{name: "only an empty access point password", scope: "global", config: `{"wifi":{"ap":{"pass":""}}}`,
			reason: "It holds no setting."},
		{name: "not fitting", scope: "global", config: `{"mqtt":{"keep_alive":60}}`, reason: notFitting},
		{name: "unreadable", scope: "global", config: cloudOn, stored: `{`,
			reason: "It could not be checked against every device."},
		{name: "network without password", scope: "global",
			config: `{"wifi":{"ssid":"made-up-net"}}`, reason: noPassword},
		{name: "access point off with a network", scope: "group",
			config: `{"wifi":{"ssid":"made-up-net","password":"made-up-secret","ap":{"enable":false}}}`, reason: apOff},
		{name: "access point off with a password", scope: "global",
			config: `{"wifi":{"password":"made-up-secret","ap":{"enable":false}}}`, reason: apOff},
	}
	b := newBaseHarness(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b.t = t
			id := b.template("made-up "+c.name, c.scope, c.config)
			if c.stored != "" {
				require.NoError(t, b.h.DB.GetDB().
					Exec("UPDATE config_templates SET config = ? WHERE id = ?", c.stored, id).Error)
			}

			code, out := b.mark(id)
			assert.Equal(t, http.StatusConflict, code, out)
			assert.Contains(t, out, c.reason)
			assert.NotContains(t, out, "made-up-secret")
			assert.NotContains(t, out, "made-up-net")
			assert.Equal(t, []string{c.reason}, b.one(id).BaseRefused)
			assert.Empty(t, b.marked())
		})
	}
	t.Run("one model", func(t *testing.T) {
		b.t = t
		code, out := b.call(http.MethodPost, templatesPath,
			`{"name":"made-up model","scope":"device_type","device_type":"SHSW-25","config":`+cloudOn+`}`)
		require.Equal(t, http.StatusCreated, code, out)
		id := uint(len(cases) + 1)
		code, out = b.mark(id)
		assert.Equal(t, http.StatusConflict, code, out)
		assert.Contains(t, out, "It is made for one model.")
		assert.Equal(t, []string{"It is made for one model."}, b.one(id).BaseRefused)
		assert.Empty(t, b.marked())
	})
}

// The settings the guide names for a base template, all in one, and the access point switched off
// with no Wi-Fi setting beside it.
func TestBaseTemplate_TakesTheSettingsTheGuideNames(t *testing.T) {
	b := newBaseHarness(t)
	for name, config := range map[string]string{
		"made-up listed": `{"wifi":{"enable":true,"ssid":"made-up-net","password":"made-up-secret","ipv4mode":"dhcp"},` +
			`"auth":{"enable":true,"user":"admin","pass":"made-up-secret"},` +
			`"mqtt":{"enable":true,"server":"broker.example","port":1883,"user":"made-up-user","pass":"made-up-secret"},` +
			`"system":{"sntp":{"server":"time.example"},"device":{"eco_mode":true,"discoverable":true}},` +
			`"location":{"tz":"Europe/Brussels","lat":50.5,"lng":4.5},"cloud":{"enable":false}}`,
		"made-up access point": `{"wifi":{"ap":{"enable":false}}}`,
	} {
		id := b.template(name, "global", config)
		assert.NotContains(t, b.mustMark(id), "made-up-secret")
		row := b.one(id)
		assert.True(t, row.IsBase, name)
		assert.Empty(t, row.BaseRefused, name)
	}
}

func TestBaseTemplate_AChangeKeepsTheMarkAndSaysWhy(t *testing.T) {
	b := newBaseHarness(t)
	id := b.template("made-up a", "global", cloudOn)
	b.mustMark(id)
	require.Empty(t, b.one(id).BaseRefused)

	code, out := b.call(http.MethodPut, templatesPath+"/"+strconv.Itoa(int(id)),
		`{"config":{"mqtt":{"keep_alive":60}}}`)
	require.Equal(t, http.StatusOK, code, out)

	row := b.one(id)
	assert.True(t, row.IsBase)
	assert.Equal(t, []string{"It does not fit every device."}, row.BaseRefused)

	// Marking the marked one again succeeds, whatever a later change made of it.
	assert.NotContains(t, b.mustMark(id), `"previous"`)
}

func TestBaseTemplate_Delete(t *testing.T) {
	b := newBaseHarness(t)
	require.NoError(t, b.h.DB.AddDevice(testutil.TestDevice()))
	id := b.template("made-up a", "global", cloudOn)
	b.mustMark(id)
	path := templatesPath + "/" + strconv.Itoa(int(id))

	// Refused while a device uses it: the mark stays.
	code, out := b.call(http.MethodPut, "/api/v1/devices/1/templates/new",
		`{"template_ids":[`+strconv.Itoa(int(id))+`]}`)
	require.Equal(t, http.StatusOK, code, out)
	code, out = b.call(http.MethodDelete, path, "")
	require.Equal(t, http.StatusConflict, code, out)
	assert.Equal(t, []string{"made-up a"}, b.marked())

	code, out = b.call(http.MethodPut, "/api/v1/devices/1/templates/new", `{"template_ids":[]}`)
	require.Equal(t, http.StatusOK, code, out)
	code, out = b.call(http.MethodDelete, path, "")
	require.Equal(t, http.StatusNoContent, code, out)
	assert.Equal(t, int64(0), b.rows(), "a row names a template that is gone")

	// A server from before the mark deletes the template and leaves the row.
	gone := b.template("made-up b", "global", cloudOn)
	b.mustMark(gone)
	require.NoError(t, b.h.DB.GetDB().Exec("DELETE FROM config_templates WHERE id = ?", gone).Error)
	assert.Empty(t, b.marked())
	next := b.template("made-up c", "global", cloudOn)
	assert.Empty(t, b.marked(), "a new template took the mark of a gone one")
	assert.NotContains(t, b.mustMark(next), `"previous"`)
	assert.Equal(t, []string{"made-up c"}, b.marked())
	assert.Equal(t, int64(1), b.rows())
}

func TestBaseTemplate_MarksAtTheSameTimeLeaveOne(t *testing.T) {
	b := newBaseHarness(t)
	ids := []uint{b.template("made-up a", "global", cloudOn), b.template("made-up b", "global", cloudOn)}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, out := b.mark(ids[i%2])
			assert.Equal(t, http.StatusOK, code, out)
		}()
	}
	wg.Wait()

	assert.Len(t, b.marked(), 1)
	assert.Equal(t, int64(1), b.rows())
}

func TestBaseTemplate_AsksForTheAdminKey(t *testing.T) {
	b := newBaseHarness(t)
	b.h.SetAdminAPIKey("made-up-admin-key")
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		code, out := b.call(method, basePath(1), "")
		assert.Equal(t, http.StatusUnauthorized, code, "%s: %s", method, out)
	}
}
