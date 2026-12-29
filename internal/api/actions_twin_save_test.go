package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
)

// Two entries of one action, stored or sent, cannot be told apart, so a save that does not name the
// stored addresses of that action is refused: it would drop them. These tests pin the refusal and what
// still saves.

const (
	twinActions = `{"actions":[` +
		`{"name":"out_on_url","index":0,"enabled":true,"secret_urls":["http://192.0.2.10/first"]},` +
		`{"name":"out_on_url","index":0,"enabled":false,"secret_urls":["http://192.0.2.11/second"]}]}`
	onceActions = `{"actions":[{"name":"out_on_url","index":0,"enabled":true,"secret_urls":["http://192.0.2.10/first"]}]}`
	unnamedOnce = `{"actions":[{"name":"out_on_url","index":0,"enabled":false}]}`
	unnamedTwin = `{"actions":[{"name":"out_on_url","index":0,"enabled":true},{"name":"out_on_url","index":0,"enabled":false}]}`

	refusalHead = `The stored addresses of the action out_on_url (number 0) cannot be kept, because it is listed ` +
		`more than once, in the stored `
	refusalTail = ` or in this save. List it once and type its addresses again in "secret_urls", or set ` +
		`"secret_urls": null to save it without them. Nothing was saved.`
	templateRefusal = refusalHead + "template" + refusalTail
	deviceRefusal   = refusalHead + "device settings" + refusalTail
)

// The three ways a save can meet an action listed twice.
var twinSaves = map[string]struct{ stored, sent string }{
	"twice stored and twice sent": {twinActions, unnamedTwin},
	"twice stored and once sent":  {twinActions, unnamedOnce},
	"once stored and twice sent":  {onceActions, unnamedTwin},
}

func refusalOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	_, message := errorOf(t, w)
	return message
}

func rawOverrides(t *testing.T, handler *Handler, id uint) string {
	t.Helper()
	db, ok := handler.DB.(*database.Manager)
	require.True(t, ok)
	return storedOverrides(t, db, id)
}

func assertNoTwinAddress(t *testing.T, what, text string) {
	t.Helper()
	assert.NotContains(t, text, "192.0.2.1", "%s holds an action address", what)
}

func TestTwinActions_ATemplateSaveThatWouldDropAddressesIsRefused(t *testing.T) {
	for name, c := range twinSaves {
		t.Run(name, func(t *testing.T) {
			handler, cleanup := setupTestHandler(t)
			defer cleanup()
			id := newKeepTemplate(t, handler, c.stored)

			w := putKeepTemplate(t, handler, id, `{"config":`+c.sent+`}`)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Equal(t, templateRefusal, refusalOf(t, w))
			assert.Equal(t, c.stored, storedTemplateConfig(t, handler, id), "the stored template changed")
			assertNoTwinAddress(t, "the answer", w.Body.String())
		})
	}
}

func TestTwinActions_AnOverridesSaveThatWouldDropAddressesIsRefused(t *testing.T) {
	for _, method := range []string{"PUT", "PATCH"} {
		for name, c := range twinSaves {
			t.Run(method+" "+name, func(t *testing.T) {
				handler, cleanup := setupTestHandler(t)
				defer cleanup()
				id := keepOverrideDevice(t, handler, c.stored)
				before := rawOverrides(t, handler, id)

				w := sendOverrides(t, handler, method, id, c.sent)

				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				assert.Equal(t, deviceRefusal, refusalOf(t, w))
				assert.Equal(t, before, rawOverrides(t, handler, id), "the stored overrides changed")
				assertNoTwinAddress(t, "the answer", w.Body.String())
			})
		}
	}
}

// A mask cannot be given back to one of two entries, so it names no address either.
func TestTwinActions_AMaskNamesNoAddress(t *testing.T) {
	for name, list := range map[string]string{
		"a mask":                `["********"]`,
		"a mask beside a URL":   `["********","http://192.0.2.12/new"]`,
		"a mask inside one URL": `["********\nhttp://192.0.2.12/new"]`,
	} {
		t.Run(name, func(t *testing.T) {
			handler, cleanup := setupTestHandler(t)
			defer cleanup()
			id := keepOverrideDevice(t, handler, twinActions)
			before := rawOverrides(t, handler, id)

			w := sendOverrides(t, handler, "PUT", id,
				`{"actions":[{"name":"out_on_url","index":0,"secret_urls":`+list+`}]}`)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Equal(t, deviceRefusal, refusalOf(t, w))
			assert.Equal(t, before, rawOverrides(t, handler, id))
		})
	}
}

// A save that says what the addresses are goes through, and so does one that drops the action.
func TestTwinActions_ASaveThatNamesTheAddressesIsStored(t *testing.T) {
	entry := `{"actions":[{"name":"out_on_url","index":0,"secret_urls":%s}]}`
	for name, c := range map[string]struct{ sent, want string }{
		"new addresses":  {fmt.Sprintf(entry, `["http://192.0.2.12/new"]`), `"secret_urls":["http://192.0.2.12/new"]`},
		"an empty list":  {fmt.Sprintf(entry, `[]`), `"secret_urls":[]`},
		"null":           {fmt.Sprintf(entry, `null`), `{"name":"out_on_url","index":0}`},
		"the action out": {`{"actions":[]}`, `"actions":[]`},
	} {
		t.Run(name, func(t *testing.T) {
			handler, cleanup := setupTestHandler(t)
			defer cleanup()
			id := newKeepTemplate(t, handler, twinActions)

			w := putKeepTemplate(t, handler, id, `{"config":`+c.sent+`}`)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			stored := storedTemplateConfig(t, handler, id)
			assert.Contains(t, stored, c.want)
			assert.NotContains(t, stored, "192.0.2.10")
			assert.NotContains(t, stored, "192.0.2.11")
		})
	}
}

// Each entry has to name its own addresses: a named first twin says nothing about the second.
func TestTwinActions_ANamedFirstTwinDoesNotNameTheSecond(t *testing.T) {
	entry := `{"actions":[{"name":"out_on_url","index":0,"secret_urls":["http://192.0.2.12/new"]},` +
		`{"name":"out_on_url","index":0%s}]}`
	for name, second := range map[string]string{
		"the second left out": ``,
		"the second masked":   `,"secret_urls":["********"]`,
	} {
		t.Run(name, func(t *testing.T) {
			handler, cleanup := setupTestHandler(t)
			defer cleanup()
			id := newKeepTemplate(t, handler, twinActions)

			w := putKeepTemplate(t, handler, id, `{"config":`+fmt.Sprintf(entry, second)+`}`)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Equal(t, templateRefusal, refusalOf(t, w))
			assert.Equal(t, twinActions, storedTemplateConfig(t, handler, id), "the stored template changed")
		})
	}
}

func TestTwinActions_TwinsThatBothNameTheirAddressesSave(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	id := newKeepTemplate(t, handler, twinActions)

	w := putKeepTemplate(t, handler, id, `{"config":{"actions":[`+
		`{"name":"out_on_url","index":0,"secret_urls":["http://192.0.2.12/new"]},`+
		`{"name":"out_on_url","index":0,"secret_urls":["http://192.0.2.13/new"]}]}}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// Where no stored entry holds an address there is nothing to drop.
func TestTwinActions_TwinsWithNoStoredAddressSave(t *testing.T) {
	for name, stored := range map[string]string{
		"no lists": unnamedTwin,
		"lists of empty addresses": `{"actions":[{"name":"out_on_url","index":0,"secret_urls":["",""]},` +
			`{"name":"out_on_url","index":0,"secret_urls":[""]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			handler, cleanup := setupTestHandler(t)
			defer cleanup()
			id := newKeepTemplate(t, handler, stored)

			w := putKeepTemplate(t, handler, id, `{"config":`+unnamedOnce+`}`)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		})
	}
}

func TestTwinActions_BulkApplyRefusesTheDeviceAndStoresNothing(t *testing.T) {
	handler, db, fleet := applyFleet(t, 1)
	id := fleet[0].device.ID
	w := sendOverrides(t, handler, "PUT", id, twinActions)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	before := storedOverrides(t, db, id)

	w = postApply(handler, applyBody(unnamedOnce, false, id))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"status":"refused"`)
	assert.Contains(t, w.Body.String(), "cannot be kept")
	assert.Equal(t, before, storedOverrides(t, db, id))
	assert.Zero(t, totalHits(fleet), "the device was contacted")
	assertNoTwinAddress(t, "the answer", w.Body.String())
}
