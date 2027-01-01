package sync

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// madeUp is one made-up installation, as the rows that hold its passwords.
type madeUp struct {
	devices   []database.Device
	typed     map[string]string // MAC to the device's stored configuration
	templates []configuration.ConfigTemplate
	channels  []notification.NotificationChannel
}

func installation() *madeUp {
	broker := `{"mqtt":{"server":"broker.test:1883","user":"shelly","pass":"mqtt-word"},` +
		`"wifi":{"ssid":"home","password":"wifi-word"}}`
	return &madeUp{
		devices: []database.Device{
			{MAC: "AA0000000001", IP: "192.0.2.1", Name: "kitchen",
				Settings: `{"auth_user":"admin","auth_pass":"login-word"}`, DesiredConfig: broker},
			{IP: "192.0.2.2", Name: "hall", Settings: `{"auth_pass":"hall-word"}`},
		},
		typed: map[string]string{"AA0000000001": broker},
		templates: []configuration.ConfigTemplate{{Name: "base", Scope: "global",
			Config: json.RawMessage(`{"mqtt":{"server":"broker.test:1883","pass":"template-word"}}`)}},
		channels: []notification.NotificationChannel{{Name: "ops", Type: "webhook",
			Config: json.RawMessage(`{"url":"https://hooks.test/aaa","headers":{"X-Token":"token-word"},"secret":"sign-word"}`)}},
	}
}

func (m *madeUp) seed(t *testing.T) *gorm.DB {
	t.Helper()
	db := openImportManager(t, provider.DatabaseConfig{Provider: "sqlite",
		DSN: filepath.Join(t.TempDir(), "shelly.db")}).GetDB()
	m.seedInto(t, db)
	return db
}

func (m *madeUp) seedInto(t *testing.T, db *gorm.DB) {
	t.Helper()
	for n := range m.devices {
		device := m.devices[n]
		device.LastSeen = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		require.NoError(t, db.Create(&device).Error)
		if typed, ok := m.typed[device.MAC]; ok {
			require.NoError(t, db.Create(&configuration.DeviceConfig{DeviceID: device.ID, Config: json.RawMessage(typed)}).Error)
		}
	}
	for n := range m.templates {
		row := m.templates[n]
		require.NoError(t, db.Create(&row).Error)
	}
	for n := range m.channels {
		row := m.channels[n]
		require.NoError(t, db.Create(&row).Error)
	}
	require.NoError(t, db.Create(&configuration.ConfigHistory{DeviceID: 1, Action: "apply",
		NewConfig: json.RawMessage(`{"mqtt":{"pass":"history-word"}}`)}).Error)
}

// fileWithoutPasswords is what a backup without passwords of m holds.
func (m *madeUp) fileWithoutPasswords(t *testing.T) *gorm.DB {
	t.Helper()
	db := m.seed(t)
	require.NoError(t, database.RemovePasswords(context.Background(), db))
	return db
}

// texts are the columns that hold the passwords, by the row they stand in.
func texts(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()
	out := map[string]string{}
	for what, query := range map[string]string{
		"login":   "SELECT name, settings FROM devices",
		"desired": "SELECT name, desired_config FROM devices",
		"typed":   "SELECT d.name, c.config FROM device_configs c JOIN devices d ON d.id = c.device_id",
		"tpl":     "SELECT name, config FROM config_templates",
		"channel": "SELECT name, config FROM notification_channels",
		"history": "SELECT device_id, new_config FROM config_histories",
	} {
		rows, err := db.Raw(query).Rows()
		require.NoError(t, err)
		for rows.Next() {
			var name string
			var text *string
			require.NoError(t, rows.Scan(&name, &text))
			if text != nil {
				out[what+" "+name] = *text
			}
		}
		require.NoError(t, rows.Close())
	}
	return out
}

func markOf(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var mark int64
	require.NoError(t, db.Raw("PRAGMA application_id").Scan(&mark).Error)
	return mark
}

func TestKeepPasswords_TheSameRowsKeepTheirs(t *testing.T) {
	live := installation().seed(t)
	file := installation().fileWithoutPasswords(t)
	require.EqualValues(t, restore.NoPasswordsMark, markOf(t, file))

	need, err := KeepPasswords(context.Background(), live, file, nil)

	require.NoError(t, err)
	assert.Empty(t, need)
	want, got := texts(t, live), texts(t, file)
	assert.NotContains(t, got["history 1"], "history-word", "a history row stays without")
	delete(want, "history 1")
	delete(got, "history 1")
	assert.Equal(t, want, got)
	assert.Zero(t, markOf(t, file), "the file is no longer one without passwords")
}

func TestKeepPasswords_NamesWhatIsNotSavedHere(t *testing.T) {
	live := installation().seed(t)
	then := installation()
	// The address of the kitchen device was another one, which is no reason to lose its login.
	then.devices[0].IP = "192.0.2.99"
	// The server and the Wi-Fi name in the file are not the ones saved here.
	other := `{"mqtt":{"server":"old.test:1883","user":"shelly","pass":"x"},"wifi":{"ssid":"old","password":"x"}}`
	then.devices[0].DesiredConfig, then.typed["AA0000000001"] = other, other
	then.templates[0].Config = json.RawMessage(`{"mqtt":{"server":"old.test:1883","pass":"x"}}`)
	then.devices = append(then.devices, database.Device{MAC: "AA0000000009", IP: "192.0.2.9", Name: "attic",
		Settings: `{"auth_pass":"x"}`})
	then.templates = append(then.templates, configuration.ConfigTemplate{Name: "spare", Scope: "global",
		Config: json.RawMessage(`{"mqtt":{"server":"broker.test:1883","pass":"x"}}`)})
	then.channels = append(then.channels, notification.NotificationChannel{Name: "chat", Type: "slack",
		Config: json.RawMessage(`{"webhook_url":"https://hooks.test/bbb"}`)})
	file := then.fileWithoutPasswords(t)

	need, err := KeepPasswords(context.Background(), live, file, nil)

	require.NoError(t, err)
	assert.Equal(t, []string{
		"Device kitchen (AA0000000001): mqtt.pass, wifi.password",
		"Device attic (AA0000000009): login password",
		"Template base: mqtt.pass",
		"Template spare: mqtt.pass",
		"Channel chat: webhook_url",
	}, need)
	got := texts(t, file)
	assert.Contains(t, got["login kitchen"], "login-word")
	assert.Contains(t, got["login hall"], "hall-word", "a device without a MAC is found by its address")
	assert.NotContains(t, got["desired kitchen"]+got["typed kitchen"]+got["tpl base"], "-word",
		"a password went to another server or network")
	assert.Contains(t, got["desired kitchen"], `"old.test:1883"`)
	assert.Contains(t, got["desired kitchen"], `"enc:lost"`)
}

func TestKeepPasswords_WithNothingSavedHere(t *testing.T) {
	file := installation().fileWithoutPasswords(t)

	need, err := KeepPasswords(context.Background(), nil, file, nil)

	require.NoError(t, err)
	assert.Equal(t, []string{
		"Device kitchen (AA0000000001): login password, mqtt.pass, wifi.password",
		"Device hall (192.0.2.2): login password",
		"Template base: mqtt.pass",
		"Channel ops: headers, secret, url",
	}, need)
	assert.Zero(t, markOf(t, file))
}

// The same file restored twice: a mark that is saved here is no password. Its place is named again,
// and what the first restore kept stays.
func TestKeepPasswords_AMarkSavedHereIsNoPassword(t *testing.T) {
	saved := installation()
	saved.devices[0].DesiredConfig = `{"mqtt":{"server":"broker.test:1883","user":"shelly","pass":"enc:lost"},` +
		`"wifi":{"ssid":"home","password":"wifi-word"}}`
	saved.devices[1].Settings = `{"auth_pass":"enc:lost"}`
	live := saved.seed(t)
	first := installation().fileWithoutPasswords(t)
	need, err := KeepPasswords(context.Background(), live, first, nil)
	require.NoError(t, err)
	require.Equal(t, []string{
		"Device kitchen (AA0000000001): mqtt.pass",
		"Device hall (192.0.2.2): login password",
	}, need)
	require.Contains(t, texts(t, first)["desired kitchen"], "wifi-word")
	second := installation().fileWithoutPasswords(t)

	repeated, err := KeepPasswords(context.Background(), first, second, nil)

	require.NoError(t, err)
	assert.Equal(t, need, repeated)
	assert.Equal(t, texts(t, first), texts(t, second))
}

// A present database that cannot be read is no database without passwords. The reason names no path.
func TestKeepPasswordsFromFile_RefusesADatabaseThatCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	then := installation().fileWithoutPasswords(t)
	unpacked := filepath.Join(dir, "unpacked.db")
	require.NoError(t, then.Exec("VACUUM INTO '"+unpacked+"'").Error)
	// One that is no database, and one that opens and has a table that cannot be read.
	garbage := filepath.Join(dir, "garbage.db")
	require.NoError(t, os.WriteFile(garbage, []byte("SQLite format 3\x00 and then no database"), 0o600))
	broken := filepath.Join(dir, "broken.db")
	require.NoError(t, then.Exec("VACUUM INTO '"+broken+"'").Error)
	odd := openImportManager(t, provider.DatabaseConfig{Provider: "sqlite", DSN: broken}).GetDB()
	require.NoError(t, odd.Exec("DROP TABLE config_templates").Error)
	require.NoError(t, odd.Exec("CREATE TABLE config_templates (name text)").Error)

	for _, live := range []string{garbage, broken} {
		_, err := KeepPasswordsFromFile(context.Background(), live, unpacked, nil)

		var refused *restore.CheckError
		require.ErrorAs(t, err, &refused, live)
		assert.ErrorIs(t, err, ErrSavedUnreadable, live)
		assert.Contains(t, refused.Reason, "cannot be read, so its passwords cannot be kept")
		assert.NotContains(t, refused.Reason, dir)
	}
}

// layered has passwords that stand without their server, which another layer of the configuration
// names: in a device's own settings and in a template.
func layered() *madeUp {
	login := `"auth":{"user":"admin","pass":"ap-word"}`
	return &madeUp{
		devices: []database.Device{{MAC: "AA0000000001", IP: "192.0.2.1", Name: "kitchen",
			Settings:      `{"auth_user":"admin","auth_pass":"login-word"}`,
			Overrides:     `{"mqtt":{"user":"sensors","pass":"override-word"},` + login + `}`,
			DesiredConfig: `{"mqtt":{"server":"broker.test:1883","pass":"override-word"},` + login + `}`}},
		templates: []configuration.ConfigTemplate{
			// A user with an @ is left out of the file, and is still the same user.
			{Name: "base", Scope: "global", Config: json.RawMessage(`{"mqtt":{"server":"broker.test:1883","user":"a@example.test"}}`)},
			{Name: "spare", Scope: "global", Config: json.RawMessage(`{"mqtt":{"server":"spare.test:1883"}}`)},
			{Name: "secretonly", Scope: "global", Config: json.RawMessage(`{"mqtt":{"pass":"orphan-word"}}`)},
		},
	}
}

func server(name string) json.RawMessage {
	return json.RawMessage(`{"mqtt":{"server":"` + name + `"}}`)
}

// A password without its server beside it goes to the server that another layer names. Where any
// server differs from the one saved here, it is not kept; a device's own login is.
func TestKeepPasswords_APasswordWithoutItsServerFollowsNoOtherServer(t *testing.T) {
	for name, change := range map[string]func(live, then *madeUp){
		"the template's server changed": func(live, _ *madeUp) {
			live.templates[0].Config = server("other.test:1883")
		},
		"two templates swapped their servers": func(live, _ *madeUp) {
			live.templates[0].Config, live.templates[1].Config = live.templates[1].Config, live.templates[0].Config
		},
		"the device moved to another server": func(live, _ *madeUp) {
			live.devices[0].DesiredConfig = strings.Replace(live.devices[0].DesiredConfig, "broker.test", "spare.test", 1)
		},
		"a template with a server is gone here": func(live, _ *madeUp) {
			live.templates = append(live.templates[:1], live.templates[2])
		},
		"a template with a server is new here": func(live, _ *madeUp) {
			live.templates = append(live.templates, configuration.ConfigTemplate{Name: "new", Scope: "global",
				Config: server("new.test:1883")})
		},
		"only the user changed": func(live, then *madeUp) {
			then.templates[0].Config = json.RawMessage(`{"mqtt":{"server":"broker.test:1883","user":"sensors"}}`)
			live.templates[0].Config = json.RawMessage(`{"mqtt":{"server":"broker.test:1883","user":"cameras"}}`)
		},
		"the device has other templates": func(live, then *madeUp) {
			then.devices[0].TemplateIDs, live.devices[0].TemplateIDs = "[1]", "[2]"
		},
		// The device's list of numbers reads the same and now means the other template.
		"two templates have each other's number here": func(live, then *madeUp) {
			live.templates[0], live.templates[1] = live.templates[1], live.templates[0]
			then.devices[0].TemplateIDs, live.devices[0].TemplateIDs = "[1]", "[1]"
		},
		"two templates that hold only a password have each other's number here": func(live, then *madeUp) {
			only := configuration.ConfigTemplate{Name: "otheronly", Scope: "global",
				Config: json.RawMessage(`{"mqtt":{"pass":"second-word"}}`)}
			live.templates, then.templates = append(live.templates, only), append(then.templates, only)
			live.templates[2], live.templates[3] = live.templates[3], live.templates[2]
		},
		// A variable can stand for a server, under any name.
		"a variable's default changed": func(live, then *madeUp) {
			then.templates[0].Variables = json.RawMessage(`[{"name":"broker","default_value":"broker.test"}]`)
			live.templates[0].Variables = json.RawMessage(`[{"name":"broker","default_value":"spare.test"}]`)
		},
		"a template is for other devices here": func(live, _ *madeUp) {
			live.templates[1].DeviceType = "SHSW-1"
		},
		"a device that uses templates is only in the file": func(_, then *madeUp) {
			then.devices = append(then.devices, database.Device{MAC: "AA0000000009", IP: "192.0.2.9", Name: "attic",
				TemplateIDs: "[1,3]"})
		},
		"a device with a server is only in the file": func(_, then *madeUp) {
			then.devices = append(then.devices, database.Device{MAC: "AA0000000009", IP: "192.0.2.9", Name: "attic",
				DesiredConfig: `{"mqtt":{"server":"broker.test:1883"}}`})
		},
	} {
		t.Run(name, func(t *testing.T) {
			saved, then := layered(), layered()
			change(saved, then)
			file := then.fileWithoutPasswords(t)

			need, err := KeepPasswords(context.Background(), saved.seed(t), file, nil)

			require.NoError(t, err)
			assert.Contains(t, need, "Template secretonly: mqtt.pass")
			assert.Contains(t, need, "Device kitchen (AA0000000001): mqtt.pass")
			got := texts(t, file)
			assert.NotContains(t, got["tpl secretonly"], "-word")
			var overrides string
			require.NoError(t, file.Raw("SELECT overrides FROM devices WHERE name = 'kitchen'").Scan(&overrides).Error)
			assert.NotContains(t, overrides, "override-word")
			assert.Contains(t, overrides, "ap-word", "the device's own login goes with the device")
			assert.Contains(t, got["login kitchen"], "login-word")
		})
	}
}

// Once anything that decides a server differs, no password of a template comes back, also not one with
// its server beside it: a device can put another server over that one.
func TestKeepPasswords_ATemplateKeepsNoPasswordOnceAServerDiffers(t *testing.T) {
	made := func(override string) *madeUp {
		return &madeUp{
			devices: []database.Device{{MAC: "AA0000000001", IP: "192.0.2.1", Name: "kitchen",
				TemplateIDs: "[1]", Overrides: override}},
			templates: []configuration.ConfigTemplate{{Name: "base", Scope: "global",
				Config: json.RawMessage(`{"mqtt":{"server":"broker.test","pass":"beside-word"},` +
					`"proxy":{"server":"one.test","auth":{"pass":"proxy-word"}},"auth":{"pass":"ap-word"}}`)}},
		}
	}
	file := made(`{"mqtt":{"server":"other.test"}}`).fileWithoutPasswords(t)

	need, err := KeepPasswords(context.Background(), made(`{}`).seed(t), file, nil)

	require.NoError(t, err)
	got := texts(t, file)["tpl base"]
	assert.NotContains(t, got, "beside-word")
	assert.NotContains(t, got, "proxy-word", "a login inside a server's part is that server's")
	assert.Contains(t, got, "ap-word", "the device's own login goes with the device")
	assert.Equal(t, []string{"Template base: mqtt.pass, proxy.auth.pass"}, need)
}

// A setting that decides no server costs no password.
func TestKeepPasswords_AnotherSettingOfATemplateCostsNoPassword(t *testing.T) {
	saved, then := layered(), layered()
	then.devices[0].TemplateIDs, saved.devices[0].TemplateIDs = "[1,3]", "[1, 3]"
	// No template is the same, however it is written.
	hall := database.Device{MAC: "AA0000000002", IP: "192.0.2.2", Name: "hall", TemplateIDs: "[]"}
	then.devices = append(then.devices, hall)
	hall.TemplateIDs = "null"
	saved.devices = append(saved.devices, hall)
	then.templates[1].Config = json.RawMessage(`{"mqtt":{"server":"spare.test:1883","keepalive":60}}`)
	file := then.fileWithoutPasswords(t)

	need, err := KeepPasswords(context.Background(), saved.seed(t), file, nil)

	require.NoError(t, err)
	assert.Empty(t, need)
	assert.Contains(t, texts(t, file)["tpl secretonly"], "orphan-word")
}

// The address of an action names its server itself, so another server elsewhere costs it nothing.
func TestKeepPasswords_AnActionAddressNeedsNoServerBesideIt(t *testing.T) {
	then := layered()
	then.devices[0].Overrides = `{"mqtt":{"pass":"override-word"},"urls":["http://hook.test/top-word"],` +
		`"actions":[{"name":"press","index":0,"secret_urls":["http://u:url-word@hook.test/a"]},` +
		`{"name":"hold","index":0,"secret_urls":["http://hook.test/b"],"pass":"entry-word"}]}`
	saved := layered()
	saved.devices[0].Overrides = then.devices[0].Overrides
	saved.templates[0].Config = server("other.test:1883")
	file := then.fileWithoutPasswords(t)

	_, err := KeepPasswords(context.Background(), saved.seed(t), file, nil)

	require.NoError(t, err)
	var overrides string
	require.NoError(t, file.Raw("SELECT overrides FROM devices WHERE name = 'kitchen'").Scan(&overrides).Error)
	assert.Contains(t, overrides, "url-word")
	assert.Contains(t, overrides, "top-word")
	assert.NotContains(t, overrides, "override-word")
	assert.NotContains(t, overrides, "entry-word", "another password beside an address has no server with it")
}

// Only the device's own login goes with the device: a part named auth inside a server's part is that
// server's.
func TestKeepPasswords_ALoginOfAChangedServerStaysOut(t *testing.T) {
	proxy := func(server string) *madeUp {
		return &madeUp{templates: []configuration.ConfigTemplate{{Name: "proxy", Scope: "global",
			Config: json.RawMessage(`{"proxy":{"server":"` + server + `","auth":{"pass":"proxy-word"}}}`)}}}
	}
	file := proxy("one.test").fileWithoutPasswords(t)

	need, err := KeepPasswords(context.Background(), proxy("two.test").seed(t), file, nil)

	require.NoError(t, err)
	assert.NotContains(t, texts(t, file)["tpl proxy"], "proxy-word")
	assert.Equal(t, []string{"Template proxy: proxy.auth.pass"}, need)
}

// Gen1 names the device's own login "login": it goes with the device as auth does, for the same user.
func TestKeepPasswords_TheLoginOfAGen1DeviceGoesWithIt(t *testing.T) {
	made := func(override, user string) *madeUp {
		return &madeUp{
			devices: []database.Device{{MAC: "AA0000000001", IP: "192.0.2.1", Name: "kitchen",
				TemplateIDs: "[1]", Overrides: override}},
			templates: []configuration.ConfigTemplate{{Name: "base", Scope: "global",
				Config: json.RawMessage(`{"login":{"username":"` + user + `","password":"gen1-word"}}`)}},
		}
	}
	for user, kept := range map[string]bool{"admin": true, "root": false} {
		file := made(`{"mqtt":{"server":"other.test"}}`, "admin").fileWithoutPasswords(t)

		need, err := KeepPasswords(context.Background(), made(`{}`, user).seed(t), file, nil)

		require.NoError(t, err)
		if kept {
			assert.Contains(t, texts(t, file)["tpl base"], "gen1-word")
			assert.Empty(t, need)
		} else {
			assert.NotContains(t, texts(t, file)["tpl base"], "gen1-word", "another user's password")
			assert.Equal(t, []string{"Template base: login.password"}, need)
		}
	}
}

// The saved passwords are read at one moment: what is saved while they are read is not mixed in.
func TestKeepPasswords_ReadsTheSavedRowsAtOneMoment(t *testing.T) {
	keepsOneMoment(t, provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "shelly.db")})
}

func TestExportStoreProviders_KeepPasswordsAtOneMoment(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) { keepsOneMoment(t, providerImportConfig(t, name)) })
	}
}

func keepsOneMoment(t *testing.T, config provider.DatabaseConfig) {
	t.Helper()
	live := openImportManager(t, config).GetDB()
	installation().seedInto(t, live)
	var writer *gorm.DB
	if config.Provider == "sqlite" {
		// Without a wait for a lock: a save that the reading holds off fails at once.
		var err error
		writer, err = gorm.Open(sqlite.Open(config.DSN), &gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		pool, err := writer.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = pool.Close() })
	} else {
		writer = openImportManager(t, config).GetDB()
	}
	file := installation().fileWithoutPasswords(t)
	saved := false
	require.NoError(t, live.Callback().Query().After("gorm:query").Register("test:save", func(db *gorm.DB) {
		if db.Statement.Table != "devices" || saved {
			return
		}
		saved = true
		// The templates are read after the devices.
		err := writer.Table("config_templates").Where("name = ?", "base").UpdateColumn("config",
			`{"mqtt":{"server":"broker.test:1883","pass":"later-word"}}`).Error
		if config.Provider != "sqlite" {
			assert.NoError(t, err)
		}
	}))

	_, err := KeepPasswords(context.Background(), live, file, nil)

	require.NoError(t, err)
	require.True(t, saved, "the save ran between two reads")
	assert.Contains(t, texts(t, file)["tpl base"], "template-word")
	assert.NotContains(t, texts(t, file)["tpl base"], "later-word")
}

// Only a restore counts a saved entry once: the devices file fills each entry that reads like it.
func TestResolver_TheDevicesFileFillsEveryEntryThatReadsAlike(t *testing.T) {
	saved := map[string]any{"password": "saved-word"}
	hidden := map[string]any{"password": RedactedValue}
	r := &resolver{marker: RedactedValue}

	got, _ := r.value("variables", []any{hidden, hidden}, []any{saved}, []any{hidden}, true, "")

	assert.Equal(t, []any{saved, saved}, got)
}

// A device added after the backup costs no password.
func TestKeepPasswords_ADeviceAddedSinceChangesNothing(t *testing.T) {
	saved := layered()
	saved.devices = append(saved.devices, database.Device{MAC: "AA0000000009", IP: "192.0.2.9", Name: "attic",
		DesiredConfig: `{"mqtt":{"server":"new.test:1883"}}`})
	file := layered().fileWithoutPasswords(t)

	need, err := KeepPasswords(context.Background(), saved.seed(t), file, nil)

	require.NoError(t, err)
	assert.Empty(t, need)
	var overrides string
	require.NoError(t, file.Raw("SELECT overrides FROM devices WHERE name = 'kitchen'").Scan(&overrides).Error)
	assert.Contains(t, overrides, "override-word")
	assert.Contains(t, texts(t, file)["tpl secretonly"], "orphan-word")
}

// A channel's address is where its headers are sent: a file with another one gets none.
func TestKeepPasswords_AChannelAtAnotherAddressGetsNoHeaders(t *testing.T) {
	file := installation().fileWithoutPasswords(t)
	var config map[string]any
	require.NoError(t, json.Unmarshal([]byte(texts(t, file)["channel ops"]), &config))
	config["url"] = "https://elsewhere.test/x"
	moved, err := json.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, file.Exec("UPDATE notification_channels SET config = ?", string(moved)).Error)

	need, err := KeepPasswords(context.Background(), installation().seed(t), file, nil)

	require.NoError(t, err)
	assert.Equal(t, []string{"Channel ops: headers, secret"}, need)
	got := texts(t, file)["channel ops"]
	assert.NotContains(t, got, "token-word")
	assert.NotContains(t, got, "sign-word")
}

// One saved recipient fills one place, not every one.
func TestKeepPasswords_ASavedRecipientCountsOnce(t *testing.T) {
	mail := func(recipients string) *madeUp {
		return &madeUp{channels: []notification.NotificationChannel{{Name: "mail", Type: "email",
			Config: json.RawMessage(`{"recipients":[` + recipients + `]}`)}},
			devices: []database.Device{{MAC: "AA0000000001", IP: "192.0.2.1", Name: "kitchen"}}}
	}
	file := mail(`"a@home.test","b@home.test"`).fileWithoutPasswords(t)

	need, err := KeepPasswords(context.Background(), mail(`"a@home.test"`).seed(t), file, nil)

	require.NoError(t, err)
	assert.Equal(t, []string{"Channel mail: recipients"}, need)
	assert.LessOrEqual(t, strings.Count(texts(t, file)["channel mail"], "a@home.test"), 1)
}

// A trigger of the file would see each password that is written into it.
func TestKeepPasswords_RefusesAFileThatCanRunSomething(t *testing.T) {
	const trigger = "CREATE TRIGGER extra AFTER UPDATE ON devices BEGIN SELECT 1; END"
	file := installation().fileWithoutPasswords(t)
	require.NoError(t, file.Exec(trigger).Error)

	_, err := KeepPasswords(context.Background(), installation().seed(t), file, nil)

	var refused *restore.CheckError
	require.ErrorAs(t, err, &refused)
	assert.NotContains(t, texts(t, file)["login kitchen"], "login-word")

	// A file with passwords is restored as before.
	full := installation().seed(t)
	require.NoError(t, full.Exec(trigger).Error)
	_, err = KeepPasswords(context.Background(), installation().seed(t), full, nil)
	require.NoError(t, err)
}

// A file with passwords is taken as it is, also where one of them was lost before it was made.
func TestKeepPasswords_LeavesAFileWithPasswords(t *testing.T) {
	then := installation()
	then.devices[1].Settings = `{"auth_pass":"enc:lost"}`
	file := then.seed(t)
	want := texts(t, file)

	need, err := KeepPasswords(context.Background(), installation().seed(t), file, nil)

	require.NoError(t, err)
	assert.Empty(t, need)
	assert.Equal(t, want, texts(t, file))
}
