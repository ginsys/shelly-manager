package database

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// unreadable is what a stored raw JSON value that is not valid JSON reads as.
const unreadable = `"unreadable stored value"`

// rawViews are the structs gorm reads raw JSON through that baseModels does not hold, because they
// own no table. DbDevice and configuration.Device are views too and have no raw field.
func rawViews() []any { return []any{&configuration.DbConfigTemplate{}} }

// rawFields are the stored json.RawMessage fields of a model, embedded structs included.
func rawFields(t *testing.T, model any) (*schema.Schema, []*schema.Field) {
	t.Helper()
	parsed, err := schema.Parse(model, &sync.Map{}, schema.NamingStrategy{})
	require.NoError(t, err)
	var fields []*schema.Field
	for _, field := range parsed.Fields {
		if field.DBName != "" && field.IndirectFieldType == reflect.TypeOf(json.RawMessage(nil)) {
			fields = append(fields, field)
		}
	}
	return parsed, fields
}

// Without a serializer, a raw JSON field fails to read where the driver gives text as a string.
func TestRawJSON_FieldsHaveASerializer(t *testing.T) {
	seen := 0
	for _, model := range append(baseModels(), rawViews()...) {
		parsed, fields := rawFields(t, model)
		for _, field := range fields {
			seen++
			assert.NotNil(t, field.Serializer, "%s.%s is raw JSON and needs `serializer:rawtext` in its gorm tag",
				parsed.Name, field.Name)
		}
	}
	require.Greater(t, seen, 25, "the walk found too few raw JSON fields to mean anything")
}

func TestRawJSON_SQLite(t *testing.T) { testRawJSON(t, sqliteUpgradeTargets()) }

func TestRawJSONProviders(t *testing.T) { testRawJSON(t, serverUpgradeTargets()) }

func testRawJSON(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			// Each part gets an empty database, built by the real upgrade.
			open := func(t *testing.T) *gorm.DB {
				t.Helper()
				cfg := target.open(t)
				require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
				return openTarget(t, cfg)
			}
			t.Run("round trip", func(t *testing.T) { testRawRoundTrip(t, open(t), target.name) })
			t.Run("stored values", func(t *testing.T) { testRawStoredValues(t, open(t)) })
			t.Run("template repository", func(t *testing.T) { testRawTemplateRepository(t, open(t)) })
			t.Run("notification delivery", func(t *testing.T) { testRawNotification(t, open(t)) })
			if target.name == "postgresql" {
				t.Run("exec modes", func(t *testing.T) { testRawExecModes(t, target.open(t)) })
			}
		})
	}
}

// pgx has five ways to send a statement. In two of them it takes a value's type from its Go type, and a
// bare []byte is bytea there, so the stored text is read back with SQL and not through the serializer.
func testRawExecModes(t *testing.T, cfg provider.DatabaseConfig) {
	require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
	for _, mode := range []string{"cache_statement", "cache_describe", "describe_exec", "exec", "simple_protocol"} {
		t.Run(mode, func(t *testing.T) {
			options := map[string]string{"default_query_exec_mode": mode}
			for key, value := range cfg.Options {
				options[key] = value
			}
			withMode := cfg
			withMode.Options = options
			db := openTarget(t, withMode)
			channel := func(name string) notification.NotificationChannel {
				return notification.NotificationChannel{Name: mode + name, Type: "webhook", Config: json.RawMessage(`{}`)}
			}
			check := func(name, want string) {
				t.Helper()
				var text string
				require.NoError(t, db.Raw("SELECT config FROM notification_channels WHERE name = ?", mode+name).Row().Scan(&text))
				assert.Equal(t, want, text, "stored by %s", name)
			}

			one := channel("create")
			require.NoError(t, db.Create(&one).Error)
			check("create", `{}`)
			bulk := []notification.NotificationChannel{channel("bulk-1"), channel("bulk-2")}
			require.NoError(t, db.Create(&bulk).Error)
			check("bulk-1", `{}`)
			check("bulk-2", `{}`)
			one.Config = json.RawMessage(`{"saved":true}`)
			require.NoError(t, db.Save(&one).Error)
			check("create", `{"saved":true}`)
			require.NoError(t, db.Model(&one).
				Updates(notification.NotificationChannel{Config: json.RawMessage(`{"updated":true}`)}).Error)
			check("create", `{"updated":true}`)
		})
	}
}

// testRawRoundTrip stores and reads one record of every table with a raw JSON field.
func testRawRoundTrip(t *testing.T, db *gorm.DB, provider string) {
	ctx := context.Background()
	const value = `{"a":1}`
	for _, model := range baseModels() {
		parsed, fields := rawFields(t, model)
		// The devices row is there for the references of the others.
		if len(fields) == 0 && parsed.Table != "devices" {
			continue
		}
		row := reflect.New(parsed.ModelType)
		for _, field := range parsed.Fields {
			if field.DBName == "" || field.PrimaryKey {
				continue
			}
			var set any
			switch {
			case field.IndirectFieldType == reflect.TypeOf(json.RawMessage(nil)):
				set = json.RawMessage(value)
			case field.FieldType == reflect.TypeOf(time.Time{}):
				set = time.Now()
			case field.FieldType.Kind() == reflect.String:
				set = "x"
			case field.FieldType.Kind() == reflect.Uint || field.FieldType.Kind() == reflect.Int:
				set = 1
			default:
				continue
			}
			require.NoError(t, field.Set(ctx, row.Elem(), set))
		}
		require.NoError(t, db.Omit(clause.Associations).Create(row.Interface()).Error, parsed.Table)
		id, _ := parsed.PrioritizedPrimaryField.ValueOf(ctx, row.Elem())

		read := reflect.New(parsed.ModelType)
		if !assert.NoError(t, db.First(read.Interface(), "id = ?", id).Error, "read of %s", parsed.Table) {
			continue
		}
		for _, field := range fields {
			got := field.ReflectValueOf(ctx, read.Elem()).Bytes()
			assert.Equal(t, value, string(got), "%s.%s", parsed.Table, field.DBName)
			// A server of an earlier release reads bytes, not text, from SQLite. Results goes through
			// gorm's JSON serializer, which writes text and reads either.
			if provider == "sqlite" && parsed.Table != "drift_detection_runs" {
				var kind string
				require.NoError(t, db.Raw("SELECT typeof("+field.DBName+") FROM "+parsed.Table+" WHERE id = ?", id).
					Row().Scan(&kind))
				assert.Equal(t, "blob", kind, "%s.%s", parsed.Table, field.DBName)
			}
		}
	}
}

// testRawStoredValues fixes what NULL, empty and invalid values read as and what a write of them does.
func testRawStoredValues(t *testing.T, db *gorm.DB) {
	stored := func(id uint) *string {
		var text *string
		require.NoError(t, db.Raw("SELECT config FROM notification_channels WHERE id = ?", id).Row().Scan(&text))
		return text
	}
	channel := notification.NotificationChannel{Name: "stored", Type: "webhook", Config: json.RawMessage(`{}`)}
	require.NoError(t, db.Create(&channel).Error)

	// A literal in SQL is text to every database, which is how another writer leaves a value.
	cases := []struct{ literal, want string }{
		{"NULL", ""}, {"''", ""}, {`'{"d":4}'`, `{"d":4}`},
		{"'oops'", unreadable}, // last: the save below starts from this value
	}
	for _, c := range cases {
		literal, want := c.literal, c.want
		require.NoError(t, db.Exec("UPDATE notification_channels SET config = "+literal+" WHERE id = ?", channel.ID).Error)
		var read notification.NotificationChannel
		if assert.NoError(t, db.First(&read, channel.ID).Error, "read of %s", literal) {
			assert.Equal(t, want, string(read.Config), "read of %s", literal)
			_, err := json.Marshal(read)
			assert.NoError(t, err, "a row that holds %s must not break an answer", literal)
		}
	}

	// Saving the row that holds 'oops' must not replace it unseen.
	var corrupt notification.NotificationChannel
	require.NoError(t, db.First(&corrupt, channel.ID).Error)
	require.Error(t, db.Save(&corrupt).Error)
	require.NotNil(t, stored(channel.ID))
	assert.Equal(t, "oops", *stored(channel.ID))
	corrupt.Config = json.RawMessage(`{"fixed":true}`)
	require.NoError(t, db.Save(&corrupt).Error)
	assert.Equal(t, `{"fixed":true}`, *stored(channel.ID))

	for name, value := range map[string]string{"invalid": "oops", "marker": unreadable} {
		row := notification.NotificationChannel{Name: name, Type: "webhook", Config: json.RawMessage(value)}
		assert.Error(t, db.Create(&row).Error, "write of the %s value", name)
	}
	empty := notification.NotificationChannel{Name: "empty", Type: "webhook", Config: json.RawMessage{}}
	require.NoError(t, db.Create(&empty).Error)
	assert.Nil(t, stored(empty.ID))

	// config_templates.config is not null: an empty value is refused.
	assert.Error(t, db.Create(&ConfigTemplate{Name: "no config", Scope: "global"}).Error)
}

// testRawTemplateRepository goes through the second view of config_templates.
func testRawTemplateRepository(t *testing.T, db *gorm.DB) {
	repo := configuration.NewGormConfigRepository(db, testLogger(t))
	template := &configuration.ServiceConfigTemplate{Name: "view", Scope: "global", Config: json.RawMessage(`{"a":1}`)}
	require.NoError(t, repo.CreateTemplate(template))

	got, err := repo.GetTemplate(template.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1}`, string(got.Config))
	list, err := repo.ListTemplates()
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.JSONEq(t, `{"a":1}`, string(list[0].Config))

	got.Config = json.RawMessage(`{"a":2}`)
	require.NoError(t, repo.UpdateTemplate(got))
	got, err = repo.GetTemplate(template.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":2}`, string(got.Config))
}

// testRawNotification creates, lists and uses a channel and a rule through the service.
func testRawNotification(t *testing.T, db *gorm.DB) {
	var received []string
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received = append(received, string(body))
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	service := notification.NewService(db, testLogger(t), notification.EmailSMTPConfig{})
	config, err := json.Marshal(notification.WebhookConfig{URL: receiver.URL})
	require.NoError(t, err)
	channel := &notification.NotificationChannel{Name: "hook", Type: "webhook", Enabled: true, Config: config}
	require.NoError(t, service.CreateChannel(channel))
	require.NoError(t, service.CreateRule(&notification.NotificationRule{
		Name: "all", Enabled: true, ChannelID: channel.ID, AlertLevel: "all",
		Categories: []string{"device"}, ScheduleDays: []string{"monday"},
	}))

	channels, err := service.GetChannels()
	require.NoError(t, err)
	require.Len(t, channels, 1)
	assert.JSONEq(t, string(config), string(channels[0].Config))
	rules, err := service.GetRules()
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, []string{"device"}, rules[0].Categories)
	assert.Equal(t, []string{"monday"}, rules[0].ScheduleDays)

	require.NoError(t, service.SendNotification(context.Background(), &notification.NotificationEvent{
		Type: "test", AlertLevel: notification.AlertLevelCritical, Categories: []string{"device"},
		Title: "delivered", Message: "raw JSON", Timestamp: time.Now(),
	}))
	require.Len(t, received, 1)
	assert.Contains(t, received[0], "delivered")
}
