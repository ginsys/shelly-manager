package api

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/notification"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/backup"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/gitops"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/jsonexport"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/registry"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/sma"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/yamlexport"
	"github.com/ginsys/shelly-manager/internal/sync"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// No answer of a route that reads shows a saved password. The test puts a made-up password in every
// place that can hold one and then reads every GET route of the real table with the admin key. The walk
// is the census: a new route is read without a change here, and it fails when its answer holds a
// password, or when it does not answer (give it a path that does, in walkPaths).

const (
	walkKey = "admin-secret"
	walkMAC = "68C63A123456"
	// A made-up password is planted + its place + plantedEnd, so no one is part of another.
	planted    = "made-up-"
	plantedEnd = "-word"
)

// showsByDesign are the routes that answer with saved passwords on purpose.
var showsByDesign = map[string]string{
	"/api/v1/export/backup/{id}/download": "the file a restore reads",
}

// The floor keeps a walk that lost part of the table from passing.
const minReadRoutes = 75

// mustShow names the routes that answer with records of a store that holds a password, and a text each
// answer holds: an empty list would show no password whatever the route did.
//
// Two routes answer an empty list here, so the walk proves nothing of them: the task poll of the agent,
// which the walk asks without the agent's token, and the runs of a drift schedule that never ran.
var mustShow = map[string]string{
	"/api/v1/config/drift-reports":                   `"report_type":"device"`,
	"/api/v1/config/drift-trends":                    `"path":`,
	"/api/v1/config/template-fit":                    "Test Device",
	"/api/v1/config/templates/new":                   `"name":"Global"`,
	"/api/v1/config/templates/new/{id}":              `"name":"Global"`,
	"/api/v1/devices":                                "Test Device",
	"/api/v1/devices/{id}":                           "Test Device",
	"/api/v1/devices/{id}/config":                    "import_source",
	"/api/v1/devices/{id}/config/current":            "import_source",
	"/api/v1/devices/{id}/config/current/normalized": `"ssid":"net"`,
	"/api/v1/devices/{id}/config/drift":              `"differences":[{`,
	"/api/v1/devices/{id}/config/history":            `"old_config":{`,
	"/api/v1/devices/{id}/config/typed":              `"ssid":"net"`,
	"/api/v1/devices/{id}/config/typed/normalized":   `"ssid":"net"`,
	"/api/v1/devices/{id}/desired-config":            "btn_on_url",
	"/api/v1/devices/{id}/desired-config/history":    `"history":[{`,
	"/api/v1/devices/{id}/overrides/new":             `"mqtt":`,
	"/api/v1/devices/{id}/templates/new":             `"name":"Global"`,
	"/api/v1/notifications/channels":                 `"type":"slack"`,
	"/api/v1/notifications/channels/{id}":            `"config":{`,
	"/api/v1/notifications/history":                  "walk-history",
	"/api/v1/notifications/rules":                    `"type":"webhook"`,
	"/api/v1/provisioner/tasks":                      "provision_device",
	"/api/v1/provisioning/tasks":                     "provision_device",
	"/api/v1/provisioning/tasks/{id}":                "provision_device",
	"/api/v1/tags/new/{tag}/devices":                 `"template_count":1`,
}

type secretWalk struct {
	t      *testing.T
	router *mux.Router
	// places names where a password was put. The password of a place is planted + its name.
	places []string
}

// password returns the made-up password of a place and remembers the place.
func (s *secretWalk) password(place string) string {
	s.places = append(s.places, place)
	return planted + place + plantedEnd
}

// secretFields is a configuration with a password in every secret field a template or an override has.
func (s *secretWalk) secretFields(prefix string) string {
	return fmt.Sprintf(`{"wifi":{"password":%q,"ap":{"pass":%q,"key":%q}},`+
		`"network":{"wifi":{"sta":{"pass":%q},"ap":{"pass":%q}}},"mqtt":{"pass":%q},"auth":{"pass":%q},`+
		`"actions":[{"name":"btn_on_url","index":0,"secret_urls":["http://hook.example/%s"]}]}`,
		s.password(prefix+"wifi"), s.password(prefix+"ap"), s.password(prefix+"ap-key"),
		s.password(prefix+"station"), s.password(prefix+"network-ap"), s.password(prefix+"mqtt"),
		s.password(prefix+"login"), s.password(prefix+"action"))
}

// shown names the places whose password body holds.
func (s *secretWalk) shown(body string) []string {
	var found []string
	for _, place := range s.places {
		if strings.Contains(body, planted+place+plantedEnd) {
			found = append(found, place)
		}
	}
	return found
}

// call serves one request and returns the status and the body, unpacked when it is a packed file.
func (s *secretWalk) call(method, path, body string) (int, string) {
	s.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+walkKey)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	return w.Code, unpack(s.t, w.Body.Bytes())
}

// seed sends a request that must succeed and returns the "data" member of its answer.
func (s *secretWalk) seed(method, path, body string) map[string]any {
	s.t.Helper()
	code, out := s.call(method, "/api/v1"+path, body)
	require.Less(s.t, code, 300, "%s %s: %s", method, path, out)
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if out != "" {
		require.NoError(s.t, json.Unmarshal([]byte(out), &envelope), "%s %s", method, path)
	}
	return envelope.Data
}

func unpack(t *testing.T, raw []byte) string {
	t.Helper()
	switch {
	case bytes.HasPrefix(raw, []byte{0x1f, 0x8b}):
		r, err := gzip.NewReader(bytes.NewReader(raw))
		require.NoError(t, err)
		plain, err := io.ReadAll(r)
		require.NoError(t, err)
		return unpack(t, plain)
	case bytes.HasPrefix(raw, []byte("PK\x03\x04")):
		r, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		require.NoError(t, err)
		var all strings.Builder
		for _, f := range r.File {
			content, err := f.Open()
			require.NoError(t, err)
			plain, err := io.ReadAll(content)
			require.NoError(t, err)
			require.NoError(t, content.Close())
			all.WriteString(unpack(t, plain))
		}
		return all.String()
	}
	return string(raw)
}

// fakeDevice answers like a Gen1 device that holds passwords. It is the only device of the walk.
func (s *secretWalk) fakeDevice() *httptest.Server {
	settings := fmt.Sprintf(`{"device":{"type":"SHSW-25","mac":%q,"hostname":"shelly1"},
		"wifi_sta":{"enabled":true,"ssid":"net","key":%q},"wifi_ap":{"enabled":false,"ssid":"shelly1","key":%q},
		"login":{"enabled":true,"username":"admin","password":%q},
		"mqtt":{"enable":true,"server":"mqtt.example.net","pass":%q},"name":"Live","fw":"1.14.0","pin_code":%q}`,
		walkMAC, s.password("live-station"), s.password("live-access-point"), s.password("live-login"),
		s.password("live-mqtt"), s.password("live-pin"))
	device := http.NewServeMux()
	device.HandleFunc("/shelly", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"type":"SHSW-25","mac":%q,"auth":false,"fw":"1.14.0"}`, walkMAC)
	})
	device.HandleFunc("/settings", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, settings) })
	device.HandleFunc("/ota", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"status":"idle","has_update":false,"old_version":"1.14.0"}`)
	})
	device.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"wifi_sta":{"connected":true,"ssid":"net"},"relays":[],"meters":[{"power":1,"total":60}],"uptime":1}`)
	})
	return httptest.NewServer(device)
}

// newSecretWalk builds the real route table with the export plugins a server loads, the network one
// (opnsense) left out: it would reach for a router.
func newSecretWalk(t *testing.T) (*secretWalk, *Handler) {
	t.Helper()
	t.Chdir(t.TempDir()) // the exports write their files below the working directory

	h, logger := guardWalkHandler(t, walkKey, "")
	manager, ok := h.DB.(*database.Manager)
	require.True(t, ok)
	engine := sync.NewSyncEngine(manager, logger)
	backups := backup.NewPlugin()
	for _, plugin := range []sync.SyncPlugin{backups, gitops.NewPlugin(), sma.NewPlugin(), jsonexport.NewPlugin(), yamlexport.NewPlugin()} {
		require.NoError(t, engine.RegisterPlugin(plugin))
	}
	backupPlugin, ok := backups.(*backup.BackupPlugin)
	require.True(t, ok)
	backupPlugin.SetDatabaseManager(&registry.DatabaseManagerAdapter{Manager: manager})
	h.ExportHandlers = NewSyncHandlers(engine, logger)
	h.ExportHandlers.SetAdminAPIKey(walkKey)
	h.ImportHandlers = NewImportHandlers(engine, logger)
	h.ImportHandlers.SetAdminAPIKey(walkKey)
	// Restore is for SQLite files only; with one named, its status route answers.
	h.ImportHandlers.SetRestoreDatabase(provider.DatabaseConfig{Provider: "sqlite", DSN: "walk.db"})

	router := mux.NewRouter()
	registerAPIRoutes(router.PathPrefix("/api/v1").Subrouter(), h)
	return &secretWalk{t: t, router: router}, h
}

func TestReadRoutes_NoAnswerShowsASavedPassword(t *testing.T) {
	walk, h := newSecretWalk(t)
	live := walk.fakeDevice()
	defer live.Close()

	// The stored device: its login, and the settings, overrides and desired configuration.
	device := testutil.TestDevice()
	device.IP = strings.TrimPrefix(live.URL, "http://")
	device.MAC = walkMAC
	device.Type = "SHSW-25"
	device.Settings = fmt.Sprintf(`{"model":"SHSW-25","gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":%q,`+
		`"auth":{"username":"admin","password":%q}}`, walk.password("device-login"), walk.password("device-login-nested"))
	require.NoError(t, h.DB.AddDevice(device))

	walk.seed("POST", "/config/templates/new",
		`{"name":"Global","scope":"global","config":`+walk.secretFields("template-")+`}`)
	walk.seed("PUT", "/devices/1/templates/new", `{"template_ids":[1]}`)
	// A base template, so that the exports below are of a database that holds the mark.
	walk.seed("POST", "/config/templates/new", `{"name":"Base","scope":"global","config":{"cloud":{"enable":true}}}`)
	code, marked := walk.call("PUT", "/api/v1/config/templates/new/2/base", "")
	require.Equal(t, http.StatusOK, code, marked)
	walk.seed("PUT", "/devices/1/overrides/new", walk.secretFields("override-"))
	walk.seed("POST", "/devices/1/tags/new", `{"tag":"walk-tag"}`)

	// The stored reading, its history and what drift keeps of both.
	walk.seed("POST", "/devices/1/config/import", "")
	walk.seed("PUT", "/devices/1/config", fmt.Sprintf(`{"mqtt":{"pass":%q}}`, walk.password("stored-edit")))
	walk.seed("POST", "/devices/1/drift-report", "{}")
	walk.seed("POST", "/config/drift-schedules", `{"name":"s","cron_spec":"0 0 * * *","device_ids":[1]}`)
	// A run is written by the scheduler only. It holds a password as a difference would.
	stored := planted + "stored-edit" + plantedEnd
	require.NoError(t, h.DB.(*database.Manager).GetDB().Create(&configuration.DriftDetectionRun{
		ScheduleID: 1, Status: configuration.DriftRunCompleted, StartedAt: time.Now(),
		Results: json.RawMessage(fmt.Sprintf(`{"total":1,"drifted":1,"results":[{"device_id":1,"status":"drift",`+
			`"drift":{"differences":[{"path":"mqtt.pass","expected":%q,"actual":%q}]}}]}`, stored, stored)),
	}).Error)

	walk.seed("POST", "/notifications/channels", fmt.Sprintf(
		`{"name":"c","type":"webhook","config":{"url":"https://hook.example/%s","secret":%q,"headers":{"Authorization":%q}}}`,
		walk.password("channel-address"), walk.password("channel-signing"), walk.password("channel-header")))
	walk.seed("POST", "/notifications/channels", fmt.Sprintf(
		`{"name":"s","type":"slack","config":{"webhook_url":"https://hook.example/%s"}}`, walk.password("channel-slack")))
	walk.seed("POST", "/notifications/rules", `{"name":"r","channel_id":1,"alert_level":"info"}`)
	// A history row is written by a delivery, which would reach for the network.
	require.NoError(t, h.DB.(*database.Manager).GetDB().Create(&notification.NotificationHistory{
		RuleID: 1, ChannelID: 1, TriggerType: "manual", Status: "sent", Subject: "walk-history"}).Error)

	// The two kinds of provisioning task.
	walk.seed("POST", "/provisioner/agents/register", `{"id":"a1","hostname":"host"}`)
	walk.seed("POST", "/provisioner/tasks", fmt.Sprintf(
		`{"type":"provision_device","agent_id":"a1","device_mac":%q,"target_ssid":"net","config":{"password":%q}}`,
		walkMAC, walk.password("task")))
	walk.seed("POST", "/provisioning/tasks", fmt.Sprintf(
		`{"taskType":"provision_device","deviceId":"1","targetSsid":"net","config":{"wifi_password":%q}}`,
		walk.password("page-task")))
	code, out := walk.call("GET", "/api/v1/provisioner/tasks", "")
	require.Equal(t, http.StatusOK, code, out)

	var tasks struct {
		Data struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &tasks))
	require.Len(t, tasks.Data.Tasks, 2)

	// One export of each kind at its default settings, and an import of one of them.
	export := map[string]string{}
	for _, format := range []string{"backup", "json", "yaml", "sma", "gitops"} {
		id, ok := walk.seed("POST", "/export/"+format, `{"name":"e","config":{},"filters":{},"output":{"type":"file"}}`)["export_id"].(string)
		require.True(t, ok, format)
		export[format] = id
	}
	code, out = walk.call("GET", "/api/v1/export/"+export["sma"]+"/download", "")
	require.Equal(t, http.StatusOK, code)
	imported, ok := walk.seed("POST", "/import", fmt.Sprintf(
		`{"plugin_name":"sma","format":"sma","source":{"type":"data","data":%q},"config":{},"options":{"dry_run":true}}`,
		base64.StdEncoding.EncodeToString([]byte(out))))["import_id"].(string)
	require.True(t, ok)

	// Control: the backup holds every password, so every one of them is stored.
	code, out = walk.call("GET", "/api/v1/export/backup/"+export["backup"]+"/download", "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, walk.places, walk.shown(out), "a password did not reach the database: the walk would prove nothing for it")

	// Control: the other export files can be read, so finding no password in one means it holds none.
	downloads := []string{export["json"], export["yaml"], export["sma"], export["gitops"]}
	for _, id := range downloads {
		code, out = walk.call("GET", "/api/v1/export/"+id+"/download", "")
		require.Equal(t, http.StatusOK, code)
		require.Contains(t, strings.ToUpper(strings.ReplaceAll(out, ":", "")), walkMAC, "the walk cannot read this export file")
		// The mark is in no export (ginsys/shelly-manager#1120). The database backup is the database.
		require.NotContains(t, out, "base_template")
	}

	// The paths of the routes whose sample path ("1") reads nothing. The two routes that take any
	// export id carry their id pattern in the template.
	const exportID = "/api/v1/export/{id:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}}"
	under := func(prefix, suffix string, ids ...string) []string {
		paths := make([]string, len(ids))
		for i, id := range ids {
			paths[i] = prefix + id + suffix
		}
		return paths
	}
	walkPaths := map[string][]string{
		"/api/v1/config/template-fit":                      {"/api/v1/config/template-fit?template_id=1"},
		"/api/v1/config/drift-schedules/{id}/runs/{runId}": {"/api/v1/config/drift-schedules/1/runs/1"},
		exportID:                              under("/api/v1/export/", "", downloads...),
		exportID + "/download":                under("/api/v1/export/", "/download", downloads...),
		"/api/v1/export/backup/{id}":          under("/api/v1/export/backup/", "", export["backup"]),
		"/api/v1/export/backup/{id}/download": under("/api/v1/export/backup/", "/download", export["backup"]),
		"/api/v1/export/json/{id}/download":   under("/api/v1/export/json/", "/download", export["json"]),
		"/api/v1/export/yaml/{id}/download":   under("/api/v1/export/yaml/", "/download", export["yaml"]),
		"/api/v1/export/sma/{id}/download":    under("/api/v1/export/sma/", "/download", export["sma"]),
		"/api/v1/export/gitops/{id}/download": under("/api/v1/export/gitops/", "/download", export["gitops"]),
		"/api/v1/export/history/{id}": under("/api/v1/export/history/", "",
			export["backup"], export["json"], export["yaml"], export["sma"], export["gitops"]),
		"/api/v1/export/plugins/{name}": under("/api/v1/export/plugins/", "", "backup", "gitops", "sma", "json", "yaml"),
		"/api/v1/export/plugins/{name}/schema": under("/api/v1/export/plugins/", "/schema",
			"backup", "gitops", "sma", "json", "yaml"),
		"/api/v1/tags/new/{tag}/devices":                 {"/api/v1/tags/new/walk-tag/devices"},
		"/api/v1/notifications/channels/{id}":            under("/api/v1/notifications/channels/", "", "1", "2"),
		"/api/v1/import/history/{id}":                    {"/api/v1/import/history/" + imported},
		"/api/v1/import/{id}":                            {"/api/v1/import/" + imported},
		"/api/v1/provisioner/agents/{id:(?s).+}/tasks":   {"/api/v1/provisioner/agents/a1/tasks"},
		"/api/v1/provisioning/agents/{id:(?s).+}/status": {"/api/v1/provisioning/agents/a1/status"},
		"/api/v1/provisioning/tasks/{id}":                under("/api/v1/provisioning/tasks/", "", tasks.Data.Tasks[0].ID, tasks.Data.Tasks[1].ID),
	}

	read := map[string]bool{}
	for _, route := range walkGuardRoutes(t, walk.router) {
		if route.method != http.MethodGet {
			continue
		}
		read[route.template] = true
		paths, ok := walkPaths[route.template]
		if !ok {
			paths = []string{route.path}
		}
		assert.NotEmpty(t, paths, "GET %s has no path to read", route.template)
		for _, path := range paths {
			// The answer itself stays out of every message: it may hold a password.
			var match mux.RouteMatch
			if !assert.True(t, walk.router.Match(httptest.NewRequest(http.MethodGet, path, nil), &match) && match.Route == route.route,
				"GET %s: the path of the walk reaches another route", route.template) {
				continue
			}
			code, body := walk.call(http.MethodGet, path, "")
			if !assert.Less(t, code, 300, "GET %s answers %d, so nothing was read: give it a path in walkPaths", route.template, code) {
				continue
			}
			if want, ok := mustShow[route.template]; ok {
				assert.True(t, strings.Contains(body, want), "GET %s answers without %s, so its records were not read", route.template, want)
			}
			found := walk.shown(body)
			if why, listed := showsByDesign[route.template]; listed {
				assert.NotEmpty(t, found, "%s is listed (%s) but shows no password: remove it from the list", route.template, why)
				continue
			}
			assert.Empty(t, found, "GET %s shows the saved password of: %s", route.template, strings.Join(found, ", "))
		}
	}

	var listed []string
	for template := range walkPaths {
		listed = append(listed, template)
	}
	for template := range showsByDesign {
		listed = append(listed, template)
	}
	for template := range mustShow {
		listed = append(listed, template)
	}
	sort.Strings(listed)
	for _, template := range listed {
		assert.True(t, read[template], "%s is listed but is no longer a route that reads: remove it", template)
	}
	assert.GreaterOrEqual(t, len(read), minReadRoutes, "the walk read too few routes to prove anything")
	t.Logf("read %d GET routes with %d passwords planted", len(read), len(walk.places))
}
