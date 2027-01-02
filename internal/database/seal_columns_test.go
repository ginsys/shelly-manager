package database

import (
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

const (
	noSecret  = "names, kinds, states and identifiers"
	address   = "an address or a network name, which stays readable"
	freeText  = "free text, which stays readable"
	hashValue = "a hash or a public value"
)

// notSealed are the text and byte columns that are stored readable, each with why. A JSON column cannot
// be listed: every one of them is sealed.
var notSealed = map[string]string{
	// A value that is a secret needs a column of its own, sealed.
	"page_settings.name": noSecret, "page_settings.value": address,

	"devices.ip": address, "devices.mac": address, "devices.type": noSecret, "devices.name": noSecret,
	"devices.firmware": noSecret, "devices.status": noSecret, "devices.template_ids": noSecret,
	"devices.hostname": address, "devices.first_hostname": address, "devices.search_name": noSecret,
	"devices.description": freeText,

	"discovered_devices.mac": address, "discovered_devices.ss_id": address, "discovered_devices.model": noSecret,
	"discovered_devices.ip": address, "discovered_devices.agent_id": noSecret, "discovered_devices.task_id": noSecret,

	"export_histories.export_id": noSecret, "export_histories.plugin_name": noSecret, "export_histories.format": noSecret,
	"export_histories.name": freeText, "export_histories.description": freeText, "export_histories.requested_by": noSecret,
	"export_histories.file_path": noSecret, "export_histories.error_message": freeText,
	"export_contents.export_id": noSecret, "export_contents.filename": noSecret,
	"export_contents.content":    "encrypted whole under a first line that says so; a backup of the server is encrypted inside instead",
	"import_histories.import_id": noSecret, "import_histories.plugin_name": noSecret, "import_histories.format": noSecret,
	"import_histories.requested_by": noSecret, "import_histories.error_message": freeText,

	"notification_channels.name": noSecret, "notification_channels.type": noSecret,
	"notification_channels.description": freeText,
	"notification_rules.name":           noSecret, "notification_rules.description": freeText,
	"notification_rules.alert_level": noSecret, "notification_rules.min_severity": noSecret,
	"notification_rules.schedule_start": noSecret, "notification_rules.schedule_end": noSecret,
	"notification_histories.trigger_type": noSecret, "notification_histories.subject": freeText,
	"notification_histories.message": freeText, "notification_histories.alert_level": noSecret,
	"notification_histories.status": noSecret,
	"notification_histories.error":  "old rows quote an address, which the pass of a later step removes",
	"notification_templates.name":   noSecret, "notification_templates.type": noSecret,
	"notification_templates.subject": freeText, "notification_templates.body": freeText,
	"notification_templates.description": freeText,

	"resolution_policies.name": noSecret, "resolution_policies.description": freeText,
	"resolution_requests.device_name": noSecret, "resolution_requests.request_type": noSecret,
	"resolution_requests.priority": noSecret, "resolution_requests.category": noSecret,
	"resolution_requests.severity": noSecret, "resolution_requests.path": noSecret,
	"resolution_requests.description": freeText, "resolution_requests.impact": freeText,
	"resolution_requests.strategy": noSecret, "resolution_requests.justification": freeText,
	"resolution_requests.status": noSecret, "resolution_requests.assigned_to": noSecret,
	"resolution_requests.reviewed_by": noSecret, "resolution_requests.review_notes": freeText,
	"resolution_requests.error":        freeText,
	"resolution_histories.device_name": noSecret, "resolution_histories.type": noSecret,
	"resolution_histories.category": noSecret, "resolution_histories.severity": noSecret,
	"resolution_histories.path": noSecret, "resolution_histories.change_type": noSecret,
	"resolution_histories.method": noSecret, "resolution_histories.error": freeText,
	"resolution_histories.triggered_by": noSecret, "resolution_histories.justification": freeText,
	"resolution_schedules.name": noSecret, "resolution_schedules.description": freeText,
	"resolution_schedules.cron_spec": noSecret, "resolution_schedules.time_zone": noSecret,

	"drift_detection_schedules.name": noSecret, "drift_detection_schedules.description": freeText,
	"drift_detection_schedules.cron_spec": noSecret,
	"drift_detection_runs.status":         noSecret, "drift_detection_runs.error": freeText,
	"device_waits.run_id": noSecret, "device_waits.owner": noSecret, "device_waits.reason": noSecret,
	"device_waits.send_to": address, "device_waits.message": freeText,
	// The body the ordinary send or read answers a client with: a password is masked in it already.
	"device_waits.answer":   freeText,
	"config_templates.name": noSecret, "config_templates.description": freeText, "config_templates.scope": noSecret,
	"config_templates.device_type": noSecret, "device_tags.tag": noSecret,
	"desired_config_history.action": noSecret, "desired_config_history.previous_template_ids": noSecret,
	"desired_config_history.changed_by": noSecret,

	"provisioner_agents.agent_id": noSecret, "provisioner_agents.token_hash": hashValue,
	"provisioner_agents.hostname": address, "provisioner_agents.ip": address, "provisioner_agents.version": noSecret,
	"provisioner_agents.status": noSecret, "provisioner_agents.public_key": hashValue,
	"provisioner_agents.fingerprint": hashValue, "provisioner_agents.enrolment_state": noSecret,
	"provisioner_agents.challenge": hashValue,
	"provisioning_tasks.task_id":   noSecret, "provisioning_tasks.type": noSecret,
	"provisioning_tasks.device_mac": address, "provisioning_tasks.target_ss_id": address,
	"provisioning_tasks.status": noSecret, "provisioning_tasks.agent_id": noSecret,
	"websocket_keys.hash":    hashValue,
	"device_searches.run_id": noSecret, "device_searches.phase": noSecret,
	"provisioning_sessions.template_name": noSecret, "provisioning_sessions.wi_fi_name": address,
	"provisioning_sessions.agent_id": noSecret, "provisioning_sessions.end_reason": noSecret,
	"provisioning_sessions.scan_problem":   freeText,
	"provisioning_session_devices.network": address, "provisioning_session_devices.model": noSecret,
	"provisioning_session_devices.mac": address, "provisioning_session_devices.state": noSecret,
	"provisioning_session_devices.reason": freeText, "provisioning_session_devices.task_id": noSecret,
	"provisioning_session_devices.claim":   "a short-lived token of the server itself, which the database compares",
	"provisioning_session_devices.reserve": noSecret, "provisioning_session_devices.reserve_address": address,
	// The server's own reasons, and a refusal of the router that is cleared of key, secret and address.
	"provisioning_session_devices.reserve_why": freeText,

	"device_configs.sync_status":  noSecret,
	"config_histories.action":     noSecret,
	"config_histories.changed_by": noSecret,
	"drift_reports.report_type":   noSecret,
	"drift_trends.path":           noSecret,
	"drift_trends.category":       noSecret,
	"drift_trends.severity":       noSecret,
}

// columnsOf sorts the columns of the models that can hold a text: those that are sealed, and those that
// are stored readable, with whether such a column holds JSON by its type.
func columnsOf(t *testing.T, models []any) (sealed map[string]bool, readable map[string]bool) {
	t.Helper()
	sealed, readable = map[string]bool{}, map[string]bool{}
	for _, model := range models {
		parsed, err := schema.Parse(model, &sync.Map{}, schema.NamingStrategy{})
		require.NoError(t, err)
		for _, field := range parsed.Fields {
			if field.DBName == "" || field.IndirectFieldType == reflect.TypeOf(time.Time{}) {
				continue
			}
			json := false
			switch field.IndirectFieldType.Kind() {
			case reflect.String:
			case reflect.Slice:
				json = field.IndirectFieldType != reflect.TypeOf([]byte(nil))
			case reflect.Map, reflect.Struct, reflect.Interface, reflect.Array:
				json = true
			default:
				continue
			}
			name := parsed.Table + "." + field.DBName
			if seal.Sealed(field) {
				sealed[name] = true
			} else {
				readable[name] = json
			}
		}
	}
	return sealed, readable
}

// wrongColumns says what is wrong with the columns of the models and the list of the readable ones.
func wrongColumns(t *testing.T, models []any, listed map[string]string) []string {
	t.Helper()
	_, readable := columnsOf(t, models)
	var wrong []string
	for name, json := range readable {
		switch {
		case json:
			wrong = append(wrong, name+" holds JSON and needs a sealing serializer: `serializer:rawtext` or `serializer:json`")
		case listed[name] == "":
			wrong = append(wrong, name+" is stored readable: give it `serializer:text`, or list it in notSealed with why")
		}
	}
	for name := range listed {
		if _, ok := readable[name]; !ok {
			wrong = append(wrong, name+" is in notSealed, and is no readable column")
		}
	}
	return wrong
}

// Each column that can hold a text is sealed, or listed with why it is not.
func TestSeal_EveryColumnIsSealedOrListed(t *testing.T) {
	assert.Empty(t, wrongColumns(t, baseModels(), notSealed))

	sealed, _ := columnsOf(t, baseModels())
	for _, name := range []string{
		"devices.settings", "devices.overrides", "devices.desired_config", "config_templates.config",
		"config_templates.variables", "device_configs.config", "config_histories.old_config",
		"config_histories.new_config", "config_histories.changes", "desired_config_history.old_desired",
		"desired_config_history.new_desired", "drift_detection_runs.results", "drift_reports.devices",
		"drift_reports.recommendations", "provisioning_tasks.config", "provisioning_session_devices.choice",
		"provisioner_agents.metadata", "notification_channels.config", "notification_rules.device_filter",
	} {
		assert.True(t, sealed[name], "%s can hold a secret", name)
	}
}

// madeBySQL are the text columns of the tables that the upgrade makes beside the models. The key row holds
// the short id of the key and a known word that is encrypted already.
var madeBySQL = map[string]bool{
	"running_servers.id": true, "running_servers.version": true, "running_servers.host": true, "schema_steps.name": true,
	"encryption_key.key_id": true, "encryption_key.word": true,
}

// textColumns are the columns of an SQLite database that hold text or bytes, as "table.column".
func textColumns(t *testing.T, db *gorm.DB) []string {
	t.Helper()
	var columns []string
	require.NoError(t, db.Raw("SELECT t.name||'.'||c.name FROM sqlite_master t JOIN pragma_table_info(t.name) c "+
		"WHERE t.type = 'table' AND t.name NOT LIKE 'sqlite~_%' ESCAPE '~' AND (c.type LIKE '%char%' OR c.type LIKE '%clob%' OR c.type LIKE '%text%' "+
		"OR c.type LIKE '%blob%' OR c.type LIKE '%json%' OR c.type = '')").
		Scan(&columns).Error)
	return columns
}

// The models are not all the tables: each text or byte column of the upgraded database is known.
func TestSeal_EveryColumnOfTheDatabaseIsKnown(t *testing.T) {
	cfg := sqliteUpgradeTargets()[0].open(t)
	require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
	db := openTarget(t, cfg)
	columns := textColumns(t, db)
	require.Greater(t, len(columns), 100, "the database has too few columns to mean anything")

	// Every type that SQLite keeps as text or bytes is seen.
	require.NoError(t, db.Exec("CREATE TABLE made_up (a CLOB, b VARCHAR(9), c TEXT, d BLOB, e JSON, f INTEGER, g)").Error)
	assert.Subset(t, textColumns(t, db), []string{"made_up.a", "made_up.b", "made_up.c", "made_up.d", "made_up.e", "made_up.g"})
	assert.NotContains(t, textColumns(t, db), "made_up.f")

	sealed, readable := columnsOf(t, baseModels())
	for _, name := range columns {
		_, listed := readable[name]
		assert.True(t, sealed[name] || listed || madeBySQL[name], "%s is in no model: seal it, or add it to madeBySQL", name)
	}
}

func TestSeal_AColumnInNeitherFails(t *testing.T) {
	type madeUp struct {
		ID       uint
		Password string
		Extras   map[string]string `gorm:"type:text;serializer:emptyasnull"`
		Sealed   string            `gorm:"serializer:text"`
	}
	wrong := strings.Join(wrongColumns(t, []any{&madeUp{}}, map[string]string{"made_ups.gone": noSecret}), "\n")
	assert.Contains(t, wrong, "made_ups.password is stored readable")
	assert.Contains(t, wrong, "made_ups.extras holds JSON")
	assert.Contains(t, wrong, "made_ups.gone is in notSealed")
	assert.NotContains(t, wrong, "made_ups.sealed")
}
