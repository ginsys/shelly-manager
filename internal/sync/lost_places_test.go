package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// lostInstallation holds a password of each kind that a page can take again, and one place of each
// kind that none can.
func lostInstallation() *madeUp {
	return &madeUp{
		devices: []database.Device{
			{MAC: "AA0000000001", IP: "192.0.2.1", Name: "Kitchen plug",
				Settings: `{"auth_user":"admin","auth_pass":"login-word","wifi_sta":{"key":"read-word"}}`,
				Overrides: `{"wifi":{"password":"own-word","ap":{"pass":"ap-word","key":"ap-key"}},` +
					`"mqtt":{"user":"me@example.test","pass":"own-mqtt"},` +
					`"actions":[{"name":"out_on_url","index":0,"secret_urls":["http://hook.test/a"]}]}`,
				DesiredConfig: `{"wifi":{"password":"own-word"}}`},
			// The login as older versions wrote it.
			{IP: "192.0.2.2", Name: "hall", Settings: `{"gen":1,"auth":{"username":"admin","password":"old-word"}}`},
			// Saving a login does not replace this one, so no line: a person could not end it.
			{IP: "192.0.2.3", Name: "porch", Settings: `{"gen":1,"auth":{"pass":"other-word"}}`},
		},
		typed: map[string]string{"AA0000000001": `{"mqtt":{"pass":"read-mqtt"}}`},
		templates: []configuration.ConfigTemplate{
			{Name: "Plug default", Scope: "global",
				Config:    json.RawMessage(`{"wifi":{"ssid":"home","password":"wifi-word"},"auth":{"pass":"auth-word"}}`),
				Variables: json.RawMessage(`{"password":"variable-word"}`)},
		},
		channels: []notification.NotificationChannel{
			{Name: "Ops", Type: "webhook", Config: json.RawMessage(
				`{"url":"https://hooks.test/aaa","headers":{"X-Token":"token-word"},"secret":"sign-word"}`)},
			{Name: "Mail", Type: "email", Config: json.RawMessage(`{"recipients":["someone@example.test"]}`)},
		},
	}
}

func wantedPlaces() []LostPlace {
	return []LostPlace{
		{Kind: "device_login", ID: 2, Name: "hall (192.0.2.2)", Missing: []string{"login password"},
			Fields: []string{"auth.password"}},
		{Kind: "device_login", ID: 1, Name: "Kitchen plug (AA0000000001)", Missing: []string{"login password"},
			Fields: []string{"login password"}},
		{Kind: "device_settings", ID: 1, Name: "Kitchen plug (AA0000000001)", Missing: []string{
			"MQTT password", "MQTT user name", "Wi-Fi password", "access point password", "action address"},
			Fields: []string{"actions.0.secret_urls", "mqtt.pass", "mqtt.user", "wifi.ap.key", "wifi.ap.pass",
				"wifi.password"}},
		{Kind: "template", ID: 1, Name: "Plug default", Missing: []string{"Wi-Fi password", "login password"},
			Fields: []string{"auth.pass", "wifi.password"}},
		{Kind: "channel", ID: 2, Name: "Mail", Missing: []string{"address"}, Fields: []string{"recipients"}},
		{Kind: "channel", ID: 1, Name: "Ops", Missing: []string{"address", "request headers", "signing secret"},
			Fields: []string{"headers", "secret", "url"}},
	}
}

// testLostPlaces loses the passwords of config in both ways, and reads the list after each.
func testLostPlaces(t *testing.T, config func(t *testing.T) provider.DatabaseConfig) {
	ctx := context.Background()
	t.Run("nothing lost", func(t *testing.T) {
		db := openImportManager(t, config(t)).GetDB()
		lostInstallation().seedInto(t, db)
		// A column that is empty or no JSON holds no mark, so it is no place.
		require.NoError(t, db.Exec("UPDATE devices SET settings = 'not JSON', overrides = '' WHERE id = 2").Error)

		places, err := LostPlaces(ctx, db)

		require.NoError(t, err)
		assert.NotNil(t, places, "the answer holds a list")
		assert.Empty(t, places)
	})
	t.Run("restored without passwords", func(t *testing.T) {
		cfg := config(t)
		if cfg.Provider != "sqlite" {
			t.Skip("passwords are removed from a SQLite backup file only")
		}
		db := openImportManager(t, cfg).GetDB()
		lostInstallation().seedInto(t, db)
		require.NoError(t, database.RemovePasswords(ctx, db))

		places, err := LostPlaces(ctx, db)

		require.NoError(t, err)
		assert.Equal(t, wantedPlaces(), places)
	})
	t.Run("lost key", func(t *testing.T) {
		cfg := config(t)
		old, err := seal.NewKey(bytes.Repeat([]byte{1}, 32))
		require.NoError(t, err)
		now, err := seal.NewKey(bytes.Repeat([]byte{2}, 32))
		require.NoError(t, err)
		plain := openImportManager(t, cfg)
		lostInstallation().seedInto(t, plain.GetDB())
		// A database encrypts once it has the table of its key, which no start makes yet.
		require.NoError(t, plain.GetDB().AutoMigrate(&database.EncryptionKey{}))
		require.NoError(t, plain.Close())
		cfg.Key = old
		require.NoError(t, openImportManager(t, cfg).Close())
		cfg.Key, cfg.LostKeyID = now, old.ID()
		logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
		require.NoError(t, err)
		// The start that gives the lost key up ends itself: the next one is without that setting.
		_, err = database.NewManagerWithLogger(cfg, logger)
		require.ErrorContains(t, err, "are removed")
		cfg.LostKeyID = ""

		db := openImportManager(t, cfg).GetDB()
		places, err := LostPlaces(ctx, db)

		require.NoError(t, err)
		assert.Equal(t, wantedPlaces(), places)
		var stored string
		require.NoError(t, db.Table("devices").Where("id = ?", 1).Select("settings").Scan(&stored).Error)
		assert.Contains(t, stored, "enc:lost", "the key is gone, and the password with it")
	})
}

func TestLostPlaces(t *testing.T) {
	testLostPlaces(t, func(t *testing.T) provider.DatabaseConfig {
		return provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "shelly.db")}
	})
}

// An action is named by its position, so that typing one address again does not leave it named for another.
func TestLostPlaces_ActionByPosition(t *testing.T) {
	db := openImportManager(t, provider.DatabaseConfig{
		Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "shelly.db")}).GetDB()
	(&madeUp{devices: []database.Device{{MAC: "AA0000000001", IP: "192.0.2.1", Name: "plug"}}}).seedInto(t, db)
	fields := func(first string) []string {
		require.NoError(t, db.Exec("UPDATE devices SET overrides = ?", `{"actions":[`+
			`{"name":"out_on_url","index":0,"secret_urls":`+first+`},`+
			`{"name":"out_off_url","index":0,"secret_urls":["enc:lost"]}]}`).Error)
		places, err := LostPlaces(context.Background(), db)
		require.NoError(t, err)
		require.Len(t, places, 1)
		assert.Equal(t, []string{"action address"}, places[0].Missing)
		return places[0].Fields
	}

	assert.Equal(t, []string{"actions.0.secret_urls", "actions.1.secret_urls"}, fields(`["enc:lost"]`))
	assert.Equal(t, []string{"actions.1.secret_urls"}, fields(`["http://hook.test/new"]`))
}

// A channel is named as the settings table addresses it: by its id, and by its position where the ids
// do not tell the channels apart. The words for the place hold neither.
func TestLostPlaces_ChannelByID(t *testing.T) {
	db := openImportManager(t, provider.DatabaseConfig{
		Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "shelly.db")}).GetDB()
	(&madeUp{devices: []database.Device{{MAC: "AA0000000001", IP: "192.0.2.1", Name: "plug"}}}).seedInto(t, db)
	for channels, want := range map[string]string{
		`[{"id":1,"name":"enc:lost"},{"id":0,"name":"lamp"}]`: "relay.relays.1.name",
		`[{"id":1,"name":"lamp"},{"id":0,"name":"enc:lost"}]`: "relay.relays.0.name",
		`[{"name":"lamp"},{"name":"enc:lost"}]`:               "relay.relays.1.name",
		`[{"id":2,"name":"lamp"},{"id":2,"name":"enc:lost"}]`: "relay.relays.1.name",
	} {
		require.NoError(t, db.Exec("UPDATE devices SET overrides = ?", `{"relay":{"relays":`+channels+`}}`).Error)

		places, err := LostPlaces(context.Background(), db)

		require.NoError(t, err)
		require.Len(t, places, 1)
		assert.Equal(t, []string{want}, places[0].Fields, channels)
		assert.Equal(t, []string{"relay.relays.name"}, places[0].Missing, channels)
	}
}

// The order is the same on every database: by the name a person reads, without regard to capitals.
func TestLostPlaces_Order(t *testing.T) {
	db := openImportManager(t, provider.DatabaseConfig{
		Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "shelly.db")}).GetDB()
	(&madeUp{
		devices: []database.Device{
			{MAC: "AA0000000001", IP: "192.0.2.1", Name: "beta"},
			{MAC: "AA0000000002", IP: "192.0.2.2", Name: "Gamma"},
			{IP: "192.0.2.3"},
			{MAC: "AA0000000004", IP: "192.0.2.4", Name: "alpha"},
		},
		templates: []configuration.ConfigTemplate{
			{Name: "plugs", Scope: "global", Config: json.RawMessage(`{}`)},
			{Name: "Lamps", Scope: "global", Config: json.RawMessage(`{}`)},
		},
		// Two names that differ in capitals only stand by id.
		channels: []notification.NotificationChannel{
			{Name: "ops", Type: "webhook", Config: json.RawMessage(`{}`)},
			{Name: "Ops", Type: "webhook", Config: json.RawMessage(`{}`)},
			{Name: "alerts", Type: "webhook", Config: json.RawMessage(`{}`)},
		},
	}).seedInto(t, db)
	require.NoError(t, db.Exec(`UPDATE devices SET settings = '{"auth_pass":"enc:lost"}'`).Error)
	require.NoError(t, db.Exec(`UPDATE notification_channels SET config = '{"url":"enc:lost"}'`).Error)
	require.NoError(t, db.Exec(`UPDATE config_templates SET config = '{"auth":{"pass":"enc:lost"}}'`).Error)

	places, err := LostPlaces(context.Background(), db)

	require.NoError(t, err)
	var names []string
	for _, place := range places {
		names = append(names, place.Name)
	}
	assert.Equal(t, []string{"192.0.2.3", "alpha (AA0000000004)", "beta (AA0000000001)", "Gamma (AA0000000002)",
		"Lamps", "plugs", "alerts", "ops", "Ops"}, names)
}

func TestLostPlacesProviders(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			testLostPlaces(t, func(t *testing.T) provider.DatabaseConfig { return providerImportConfig(t, name) })
		})
	}
}
