package sync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// ErrImportStoreUnavailable means the engine has no database to import into.
var ErrImportStoreUnavailable = errors.New("import store unavailable")

// ImportApplyResult reports what ApplyImport wrote.
type ImportApplyResult struct {
	Imported int
	Skipped  int
	// Redacted counts redacted values in the archive. An existing record keeps its stored value
	// for each of them; a new record is written without it.
	Redacted int
	Changes  []ImportChange
}

// RedactedValue is what an export writes in place of a sensitive value. It is never a credential,
// so an import must not store it.
const RedactedValue = "[REDACTED]"

// ImportStore persists decoded import data. The engine implements it and hands it to plugins
// that implement ImportStoreAware, so a plugin decodes and validates its format while the
// engine owns the database.
type ImportStore interface {
	// ApplyImport writes devices, templates and discovered devices in one transaction: either
	// every record is written or none is. A record that already exists is skipped unless
	// opts.ForceOverwrite is set, in which case it is updated.
	ApplyImport(ctx context.Context, data *ExportData, opts ImportOptions) (*ImportApplyResult, error)
}

// ImportStoreAware is implemented by plugins that persist imports through the engine.
type ImportStoreAware interface {
	SetImportStore(store ImportStore)
}

var _ ImportStore = (*SyncEngine)(nil)

// discoveredDeviceTTL is how long an imported discovered device stays listed. It matches the
// lifetime the provisioning handlers give a freshly discovered device.
const discoveredDeviceTTL = 24 * time.Hour

// ApplyImport implements ImportStore.
func (e *SyncEngine) ApplyImport(ctx context.Context, data *ExportData, opts ImportOptions) (*ImportApplyResult, error) {
	if data == nil {
		return nil, fmt.Errorf("%w: no data", ErrInvalidImportData)
	}
	db := e.dbManager.GetDB()
	if db == nil {
		return nil, ErrImportStoreUnavailable
	}

	// An import that lost against another connection's lock runs again from the start, so the result
	// is made in the transaction and data is not changed.
	var result *ImportApplyResult
	err := provider.RepeatTransaction(db.WithContext(ctx), func(tx *gorm.DB) error {
		result = &ImportApplyResult{Changes: []ImportChange{}}
		restored := map[uint]bool{}    // devices whose desired configuration the archive wrote
		overwritten := map[uint]bool{} // templates a forced import replaced
		hasConfigs, err := hasTable(tx, &configuration.DeviceConfig{})
		if err != nil {
			return err
		}
		if err := importDevices(tx, data, opts, result, restored, hasConfigs); err != nil {
			return err
		}
		if err := importTemplates(tx, data, opts, result, overwritten); err != nil {
			return err
		}
		if err := recomputeTemplateDevices(tx, e.logger, overwritten, restored, hasConfigs); err != nil {
			return err
		}
		return importDiscovered(tx, data, opts, result)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ValidateImportIdentities returns ErrInvalidImportData when a record has an empty or blank
// identity: a device or discovered device without a MAC address, or a template without a name.
// ApplyImport refuses the same records through the same checks, so a plugin that calls this
// during validation and preview reports exactly what an apply would refuse.
func ValidateImportIdentities(data *ExportData) error {
	if data == nil {
		return nil
	}
	for _, in := range data.Devices {
		if err := deviceIdentityError(in); err != nil {
			return err
		}
	}
	for _, in := range data.Templates {
		if err := templateIdentityError(in); err != nil {
			return err
		}
	}
	for _, in := range data.DiscoveredDevices {
		if err := discoveredIdentityError(in); err != nil {
			return err
		}
	}
	return nil
}

func deviceIdentityError(in DeviceData) error {
	if strings.TrimSpace(in.MAC) == "" {
		return fmt.Errorf("%w: device without a MAC address", ErrInvalidImportData)
	}
	return nil
}

func templateIdentityError(in TemplateData) error {
	if strings.TrimSpace(in.Name) == "" {
		return fmt.Errorf("%w: template without a name", ErrInvalidImportData)
	}
	if in.Scope != "" {
		if err := configuration.ValidateTemplateScope(in.Scope, in.DeviceType); err != nil {
			return fmt.Errorf("%w: template %s: %v", ErrInvalidImportData, in.Name, err)
		}
	}
	return nil
}

func discoveredIdentityError(in DiscoveredDeviceData) error {
	if strings.TrimSpace(in.MAC) == "" {
		return fmt.Errorf("%w: discovered device without a MAC address", ErrInvalidImportData)
	}
	return nil
}

// releaseOverwrittenAddresses is the first phase of a forced device import. Devices are updated
// one at a time, so two devices that swapped addresses since the export would clash on the unique
// IP index at the first update although the final state has no clash. This phase moves every
// matched device whose address changes to a placeholder address of its own, once per device,
// inside the same transaction, and the second phase then writes the archived values. A device the
// archive does not overwrite, or whose entry has no address, keeps its address, so an archived
// address that it holds still fails the import. A placeholder is random, so a stored or archived
// address matches it under no collation in practice, and it never survives: a later failure rolls
// the transaction back.
func releaseOverwrittenAddresses(tx *gorm.DB, data *ExportData) error {
	released := make(map[uint]bool, len(data.Devices))
	for _, in := range data.Devices {
		var existing database.Device
		err := database.FirstDeviceByMAC(tx, &existing, in.MAC)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("look up device %s: %w", in.MAC, err)
		}
		if in.IP == "" || existing.IP == in.IP || released[existing.ID] {
			continue
		}
		released[existing.ID] = true
		hold := releasePlaceholder(existing.ID)
		// The MAC is part of the condition: another server may have given the row another one since
		// the lookup, and then it is not the archived device (ginsys/shelly-manager#957).
		if err := tx.Model(&database.Device{}).Where("id = ? AND mac = ?", existing.ID, existing.MAC).UpdateColumn("ip", hold).Error; err != nil {
			return fmt.Errorf("release the address of device %s: %w", in.MAC, err)
		}
	}
	return nil
}

// releasePlaceholder returns an address for a device that is waiting for its archived address. The
// suffix is 128 random bits, so a stored or archived value equals it under no collation of the
// unique IP index (case, trailing spaces, accents) except by a 2^-128 chance, and it stays well
// under the column limit. crypto/rand.Read never returns an error: it ends the process if the
// system source fails, which nothing here could recover from.
func releasePlaceholder(id uint) string {
	token := make([]byte, 16)
	_, _ = rand.Read(token)
	return fmt.Sprintf("import-hold-%d-%s", id, hex.EncodeToString(token))
}

// checkImportAddress refuses an address the import may not write to the device stored as existing,
// which is the zero value for a new one. A new or changed address must pass the rule of the device
// routes; a released device holds a placeholder, so its address counts as changed. An empty one
// means that none is known, and any number of new devices may have it. An address that another
// device holds would fail on the unique IP index, with an error the API answers as an
// internal one, so it is refused here. The error never repeats the address.
func checkImportAddress(tx *gorm.DB, in DeviceData, existing database.Device) error {
	if in.IP == "" {
		return nil
	}
	if in.IP != existing.IP && !configuration.ValidDeviceAddress(in.IP) {
		return fmt.Errorf("%w: device %s: ip is not a valid device address (see docs/guides/sma-format.md)",
			ErrInvalidImportData, in.MAC)
	}

	var holder database.Device
	err := tx.Select("mac").Where("ip = ? AND id <> ?", in.IP, existing.ID).Take(&holder).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("look up the address of device %s: %w", in.MAC, err)
	default:
		return fmt.Errorf("%w: device %s: ip is already used by device %s", ErrInvalidImportData, in.MAC, holder.MAC)
	}
}

func importDevices(tx *gorm.DB, data *ExportData, opts ImportOptions, result *ImportApplyResult, restored map[uint]bool, hasConfigs bool) error {
	if opts.ForceOverwrite {
		if err := releaseOverwrittenAddresses(tx, data); err != nil {
			return err
		}
	}
	for _, in := range data.Devices {
		if err := deviceIdentityError(in); err != nil {
			return err
		}

		var existing database.Device
		lookupErr := database.FirstDeviceByMAC(tx, &existing, in.MAC)
		// A forced import writes over the record and fills its masked values from it. So it reads the
		// row again under a row lock, by primary key, and takes the stored values, the address and the
		// old desired_config from that read: a write of another server waits for this transaction
		// (ginsys/shelly-manager#957). A row that has another MAC by now is another device, so the
		// archived one is not found. SQLite drops the lock and serialises writers anyway.
		if lookupErr == nil && opts.ForceOverwrite {
			id, mac := existing.ID, existing.MAC
			existing = database.Device{}
			lookupErr = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("mac = ?", mac).Take(&existing, id).Error
		}
		// A record that does not exist yet has no stored values to keep in place of a redaction.
		var storedSettings, storedDesired string
		if lookupErr == nil {
			storedSettings = existing.Settings
			var err error
			if storedDesired, err = storedDesiredConfig(tx, existing, hasConfigs); err != nil {
				return fmt.Errorf("read the configuration of device %s: %w", in.MAC, err)
			}
		}
		archived, storedSettings := importLogin(in.Settings, storedSettings)
		settings, err := restoreObject(archived, storedSettings, result)
		if err != nil {
			return fmt.Errorf("device %s settings: %w", in.MAC, err)
		}
		desired := ""
		if in.Configuration != nil && in.Configuration.Config != nil {
			if desired, err = restoreConfiguration(in.Configuration.Config, storedDesired, result); err != nil {
				return fmt.Errorf("device %s configuration: %w", in.MAC, err)
			}
		}

		switch {
		case errors.Is(lookupErr, gorm.ErrRecordNotFound):
			// MySQL cannot store a zero time, so a device the archive never saw is dated by the import.
			lastSeen := in.LastSeen
			if lastSeen.IsZero() {
				lastSeen = time.Now().UTC()
			}
			device := database.Device{
				IP: in.IP, MAC: in.MAC, Type: in.Type, Name: in.Name, Firmware: in.Firmware,
				Status: in.Status, LastSeen: lastSeen, Settings: settings, DesiredConfig: desired,
				CreatedAt: in.CreatedAt, UpdatedAt: in.UpdatedAt,
			}
			if err := checkImportAddress(tx, in, database.Device{}); err != nil {
				return err
			}
			if err := tx.Create(&device).Error; err != nil {
				return fmt.Errorf("create device %s: %w", in.MAC, err)
			}
			if err := writeDeviceConfigRow(tx, device.ID, desired, hasConfigs); err != nil {
				return fmt.Errorf("device %s configuration row: %w", in.MAC, err)
			}
			if desired != "" {
				// A created device has no earlier desired configuration.
				if err := configuration.RecordDesiredChange(tx, device.ID, "import", "", desired); err != nil {
					return fmt.Errorf("device %s: %w", in.MAC, err)
				}
				restored[device.ID] = true
			}
			result.Imported++
			result.Changes = append(result.Changes, ImportChange{
				Type: "create", Resource: "device", ResourceID: in.MAC,
				NewValue: fmt.Sprintf("Device: %s (%s)", in.Name, in.Type),
			})
		case lookupErr != nil:
			return fmt.Errorf("look up device %s: %w", in.MAC, lookupErr)
		case !opts.ForceOverwrite:
			result.Skipped++
		default:
			updates := map[string]interface{}{
				"type": in.Type, "name": in.Name, "firmware": in.Firmware,
				"status": in.Status, "settings": settings,
				// Past the locked row's version, also where the clock has not moved: a writer that read
				// the row before this import must find it changed.
				"updated_at": database.NextDeviceVersion(existing.UpdatedAt),
			}
			// An empty archived address means that none is known: keep the stored value.
			if in.IP != "" {
				if err := checkImportAddress(tx, in, existing); err != nil {
					return err
				}
				updates["ip"] = in.IP
			}
			// A zero last_seen means the archive never saw the device: keep the stored value.
			if !in.LastSeen.IsZero() {
				updates["last_seen"] = in.LastSeen
			}
			// The old side of the history row is the desired_config this update replaces (never the older
			// device_configs row storedDesiredConfig may return), from the locked read above.
			oldDesired := existing.DesiredConfig
			if desired != "" {
				// A new desired configuration has not reached the device yet.
				updates["desired_config"] = desired
				updates["config_applied"] = false
			}
			// Updates writes the new values back into existing, so read the old ones first.
			oldValue := fmt.Sprintf("Device: %s (%s)", existing.Name, existing.Type)
			if err := tx.Model(&existing).Updates(updates).Error; err != nil {
				return fmt.Errorf("update device %s: %w", in.MAC, err)
			}
			if err := writeDeviceConfigRow(tx, existing.ID, desired, hasConfigs); err != nil {
				return fmt.Errorf("device %s configuration row: %w", in.MAC, err)
			}
			if desired != "" {
				if err := configuration.RecordDesiredChange(tx, existing.ID, "import", oldDesired, desired); err != nil {
					return fmt.Errorf("device %s: %w", in.MAC, err)
				}
				restored[existing.ID] = true
			}
			result.Imported++
			result.Changes = append(result.Changes, ImportChange{
				Type: "update", Resource: "device", ResourceID: in.MAC,
				OldValue: oldValue,
				NewValue: fmt.Sprintf("Device: %s (%s)", in.Name, in.Type),
			})
		}
	}
	return nil
}

func importTemplates(tx *gorm.DB, data *ExportData, opts ImportOptions, result *ImportApplyResult, overwritten map[uint]bool) error {
	for _, in := range data.Templates {
		if err := templateIdentityError(in); err != nil {
			return err
		}

		var existing configuration.ConfigTemplate
		lookup := tx.Where("name = ?", in.Name).First(&existing)
		var storedConfig, storedVariables string
		if lookup.Error == nil {
			storedConfig, storedVariables = string(existing.Config), string(existing.Variables)
		}
		config, err := restoreConfiguration(in.Config, storedConfig, result)
		if err != nil {
			return fmt.Errorf("template %s config: %w", in.Name, err)
		}
		variables, err := restoreObject(in.Variables, storedVariables, result)
		if err != nil {
			return fmt.Errorf("template %s variables: %w", in.Name, err)
		}
		switch {
		case errors.Is(lookup.Error, gorm.ErrRecordNotFound):
			scope := in.Scope
			if scope == "" {
				// An archive written before the scope travelled: derive it from the device type.
				scope = templateScope(in.DeviceType)
			}
			template := configuration.ConfigTemplate{
				Name: in.Name, Description: in.Description, Scope: scope,
				DeviceType: in.DeviceType, Generation: in.Generation, IsDefault: in.IsDefault,
				Config: json.RawMessage(config), Variables: json.RawMessage(variables),
				CreatedAt: in.CreatedAt, UpdatedAt: in.UpdatedAt,
			}
			if err := tx.Create(&template).Error; err != nil {
				return fmt.Errorf("create template %s: %w", in.Name, err)
			}
			result.Imported++
			result.Changes = append(result.Changes, ImportChange{
				Type: "create", Resource: "template", ResourceID: in.Name,
				NewValue: fmt.Sprintf("Template: %s for %s", in.Name, in.DeviceType),
			})
		case lookup.Error != nil:
			return fmt.Errorf("look up template %s: %w", in.Name, lookup.Error)
		case !opts.ForceOverwrite:
			result.Skipped++
		default:
			// The retained scope must still hold with the archived device type, or the stored
			// row would fail the startup check of template scopes.
			if err := configuration.ValidateTemplateScope(existing.Scope, in.DeviceType); err != nil {
				return fmt.Errorf("%w: template %s keeps scope %q: %v", ErrInvalidImportData, in.Name, existing.Scope, err)
			}
			updates := map[string]interface{}{
				// The scope stays as it is: a replacement never changes what the template applies to,
				// and a group template must not turn global because its device type is empty.
				"description": in.Description,
				"device_type": in.DeviceType, "generation": in.Generation, "is_default": in.IsDefault,
				"config": json.RawMessage(config), "variables": json.RawMessage(variables),
			}
			if err := tx.Model(&existing).Updates(updates).Error; err != nil {
				return fmt.Errorf("update template %s: %w", in.Name, err)
			}
			overwritten[existing.ID] = true
			result.Imported++
			result.Changes = append(result.Changes, ImportChange{
				Type: "update", Resource: "template", ResourceID: in.Name,
				NewValue: fmt.Sprintf("Template: %s for %s", in.Name, in.DeviceType),
			})
		}
	}
	return nil
}

// recomputeTemplateDevices refreshes the desired configuration of every device that uses a template
// a forced import replaced, and marks it pending, as saving a template through the API does. A
// device the archive restored with its own desired configuration is left as the archive wrote it.
// It runs in the import transaction, and unlike the API path it fails the import on any device
// error, so a half-recomputed state is never committed.
func recomputeTemplateDevices(tx *gorm.DB, logger *logging.Logger, overwritten, restored map[uint]bool, hasConfigs bool) error {
	if len(overwritten) == 0 {
		return nil
	}
	var devices []database.Device
	if err := tx.Select("id", "template_ids").Find(&devices).Error; err != nil {
		return fmt.Errorf("list devices to recompute: %w", err)
	}
	service := configuration.NewConfigurationService(configuration.NewGormConfigRepositoryOn(tx, logger), nil, logger)
	for _, device := range devices {
		if restored[device.ID] || !usesAnyTemplate(device.TemplateIDs, overwritten) {
			continue
		}
		if err := service.RecomputeDesiredConfig(device.ID); err != nil {
			return fmt.Errorf("recompute device %d after a template update: %w", device.ID, err)
		}
		// The configuration service reads device_configs, so the row follows the new value.
		var recomputed database.Device
		if err := tx.Select("id", "desired_config").First(&recomputed, device.ID).Error; err != nil {
			return fmt.Errorf("read device %d after recompute: %w", device.ID, err)
		}
		if err := writeDeviceConfigRow(tx, device.ID, recomputed.DesiredConfig, hasConfigs); err != nil {
			return fmt.Errorf("device %d configuration row: %w", device.ID, err)
		}
	}
	return nil
}

// usesAnyTemplate reports whether a device's template ID list names one of the templates. A list
// that does not parse names none, as in the API path.
func usesAnyTemplate(templateIDs string, templates map[uint]bool) bool {
	var ids []uint
	if err := json.Unmarshal([]byte(templateIDs), &ids); err != nil {
		return false
	}
	for _, id := range ids {
		if templates[id] {
			return true
		}
	}
	return false
}

func importDiscovered(tx *gorm.DB, data *ExportData, opts ImportOptions, result *ImportApplyResult) error {
	for _, in := range data.DiscoveredDevices {
		if err := discoveredIdentityError(in); err != nil {
			return err
		}
		now := time.Now()
		expires := now.Add(discoveredDeviceTTL)
		// MySQL cannot store a zero time, so a device the archive gives no time for is dated by the import.
		seen := in.Discovered
		if seen.IsZero() {
			seen = now.UTC()
		}

		var existing database.DiscoveredDevice
		lookup := tx.Where("mac = ? AND agent_id = ?", in.MAC, in.AgentID).First(&existing)
		switch {
		case errors.Is(lookup.Error, gorm.ErrRecordNotFound):
			discovered := database.DiscoveredDevice{
				MAC: in.MAC, SSID: in.SSID, Model: in.Model, Generation: in.Generation,
				IP: in.IP, Signal: in.Signal, AgentID: in.AgentID, Discovered: seen,
				ExpiresAt: expires,
			}
			if err := tx.Create(&discovered).Error; err != nil {
				return fmt.Errorf("create discovered device %s: %w", in.MAC, err)
			}
			result.Imported++
			result.Changes = append(result.Changes, ImportChange{
				Type: "create", Resource: "discovered_device", ResourceID: in.MAC,
				NewValue: fmt.Sprintf("Discovered: %s (%s)", in.Model, in.MAC),
			})
		case lookup.Error != nil:
			return fmt.Errorf("look up discovered device %s: %w", in.MAC, lookup.Error)
		case !opts.ForceOverwrite:
			result.Skipped++
		default:
			// Assign fields and save: GORM names the SSID column ss_id, which a map key
			// would get wrong.
			existing.SSID, existing.Model, existing.Generation, existing.IP = in.SSID, in.Model, in.Generation, in.IP
			existing.Signal, existing.Discovered, existing.ExpiresAt = in.Signal, seen, expires
			if err := tx.Save(&existing).Error; err != nil {
				return fmt.Errorf("update discovered device %s: %w", in.MAC, err)
			}
			result.Imported++
			result.Changes = append(result.Changes, ImportChange{
				Type: "update", Resource: "discovered_device", ResourceID: in.MAC,
				NewValue: fmt.Sprintf("Discovered: %s (%s)", in.Model, in.MAC),
			})
		}
	}
	return nil
}

// templateScope gives an imported template the scope its device type implies: the archive does
// not carry one.
func templateScope(deviceType string) string {
	if deviceType == "" || deviceType == "all" {
		return "global"
	}
	return "device_type"
}

// hasTable reports whether the database has model's table. Unlike the migrator's HasTable it fails
// where it cannot ask, so that no failure reads as "no table".
func hasTable(tx *gorm.DB, model any) (bool, error) {
	statement := &gorm.Statement{DB: tx}
	if err := statement.Parse(model); err != nil {
		return false, err
	}
	tables, err := tx.Migrator().GetTables()
	if err != nil {
		return false, fmt.Errorf("list the tables: %w", err)
	}
	return slices.Contains(tables, statement.Table), nil
}

// storedDesiredConfig returns the configuration an export of device would have written: the
// desired configuration, or the older device_configs row when that is empty. A row that cannot be
// read counts as none, except for a lock error, which the import has to be run again for.
func storedDesiredConfig(tx *gorm.DB, device database.Device, hasConfigs bool) (string, error) {
	raw := strings.TrimSpace(device.DesiredConfig)
	if raw != "" && raw != "{}" && raw != "null" {
		return device.DesiredConfig, nil
	}
	if !hasConfigs {
		return device.DesiredConfig, nil
	}
	var legacy configuration.DeviceConfig
	if err := tx.Where("device_id = ?", device.ID).First(&legacy).Error; err != nil {
		if provider.IsLockTimeout(err) {
			return "", err
		}
		return device.DesiredConfig, nil
	}
	return string(legacy.Config), nil
}

// writeDeviceConfigRow keeps the device_configs row in step with a desired configuration the
// import wrote to devices.desired_config. The configuration service (read, import status, drift
// detection) reads only that table, so a restored device without a row answered 500 and could not
// be drift-checked. The row is "pending", like config_applied=false: the device has not received
// it. An existing row keeps its template. Nothing happens for an empty configuration, or when the
// installation has no device_configs table.
func writeDeviceConfigRow(tx *gorm.DB, deviceID uint, desired string, hasConfigs bool) error {
	if strings.TrimSpace(desired) == "" || !hasConfigs {
		return nil
	}
	var row configuration.DeviceConfig
	err := tx.Where("device_id = ?", deviceID).First(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return tx.Create(&configuration.DeviceConfig{
			DeviceID: deviceID, Config: json.RawMessage(desired), SyncStatus: "pending",
		}).Error
	case err != nil:
		return err
	default:
		return tx.Model(&row).Updates(map[string]interface{}{
			"config": json.RawMessage(desired), "sync_status": "pending",
		}).Error
	}
}

// importLogin returns the archived and the stored settings of a device with each login in the newer
// form (ginsys/shelly-manager#1210). An archive can hide an older login, as its password or as the
// whole "auth" value, which is how the SMA export writes it. Where it then states no flat login and
// a login is stored, the stored one stays, user and password: its flat keys are marked as redacted,
// so that the restore fills them in.
func importLogin(archived map[string]interface{}, stored string) (map[string]interface{}, string) {
	var current map[string]interface{}
	// A stored value that is not an object holds no login.
	_ = json.Unmarshal([]byte(stored), &current)
	configuration.NormalizeDeviceLogin(current)

	// The values are replaced below, and the archived map is read again by a repeated import.
	out := maps.Clone(archived)
	pair, _ := out["auth"].(map[string]interface{})
	hidden := out["auth"] == RedactedValue || pair["password"] == RedactedValue
	unset := func(value interface{}) bool { return value == nil || value == "" }
	if hidden && unset(out["auth_user"]) && unset(out["auth_pass"]) && !unset(current["auth_pass"]) {
		for _, key := range []string{"auth_enabled", "auth_user", "auth_pass"} {
			if _, ok := current[key]; ok {
				out[key] = RedactedValue
			}
		}
	}
	configuration.NormalizeDeviceLogin(out)

	text, err := json.Marshal(current)
	if current == nil || err != nil {
		return out, stored
	}
	return out, string(text)
}

// restoreObject returns the JSON text of m with each redacted value replaced by the one in the
// stored JSON object at the same path, or removed when there is none. It adds the number of
// redacted values to result.
func restoreObject(m map[string]interface{}, stored string, result *ImportApplyResult) (string, error) {
	return restoreWith(resolveRedacted, m, stored, result)
}

// restoreConfiguration is restoreObject for the JSON of a DeviceConfiguration: a device's desired
// configuration and a template's config. Only there is the list under the top-level actions key a
// list of Gen1 actions.
func restoreConfiguration(m map[string]interface{}, stored string, result *ImportApplyResult) (string, error) {
	return restoreWith(resolveConfiguration, m, stored, result)
}

func restoreWith(resolve func(config, current map[string]interface{}) int, m map[string]interface{}, stored string,
	result *ImportApplyResult) (string, error) {
	var current map[string]interface{}
	if strings.TrimSpace(stored) != "" {
		// A stored value that is not an object has nothing to keep.
		_ = json.Unmarshal([]byte(stored), &current)
	}
	// resolve changes what it is given, and the archived value is read again by a repeated import.
	resolved, _ := copyJSON(m).(map[string]interface{})
	result.Redacted += resolve(resolved, current)
	return marshalObject(resolved)
}

// copyJSON copies a decoded JSON value down to its objects and lists.
func copyJSON(value interface{}) interface{} {
	switch v := value.(type) {
	case map[string]interface{}:
		if v == nil {
			return v
		}
		out := make(map[string]interface{}, len(v))
		for key, child := range v {
			out[key] = copyJSON(child)
		}
		return out
	case []interface{}:
		if v == nil {
			return v
		}
		out := make([]interface{}, len(v))
		for i, child := range v {
			out[i] = copyJSON(child)
		}
		return out
	}
	return value
}

// resolveRedacted replaces every RedactedValue in config with the value at the same path in
// current, or deletes the key when current has none. It returns how many it found. An array has
// no key to match its elements by, so an element takes the stored one at the same position.
func resolveRedacted(config, current map[string]interface{}) int {
	found := 0
	for key, value := range config {
		switch v := value.(type) {
		case string:
			if v != RedactedValue {
				continue
			}
			found++
			if kept, ok := current[key]; ok && !holdsPlaceholder(kept) {
				config[key] = kept
			} else {
				delete(config, key)
			}
		case map[string]interface{}:
			child, _ := current[key].(map[string]interface{})
			found += resolveRedacted(v, child)
		case []interface{}:
			stored, _ := current[key].([]interface{})
			resolved, n := resolveRedactedList(v, stored, false)
			config[key] = resolved
			found += n
		}
	}
	return found
}

// resolveConfiguration is resolveRedacted for the JSON of a DeviceConfiguration. The list under its
// top-level actions key (in any casing) is a list of Gen1 actions, so its elements are resolved by
// the action rule, whatever keys they hold: an entry is known by where it is, never by what it
// contains. The stored list is the one stored actions key, and two stored spellings are no list.
// Every other key, and every list below the top level, is resolved as resolveRedacted does.
func resolveConfiguration(config, current map[string]interface{}) int {
	lists := map[string][]interface{}{}
	for _, key := range keysFolded(config, actionsKey) {
		if list, ok := config[key].([]interface{}); ok {
			lists[key] = list
			delete(config, key)
		}
	}
	found := resolveRedacted(config, current)

	var stored []interface{}
	if keys := keysFolded(current, actionsKey); len(keys) == 1 {
		stored, _ = current[keys[0]].([]interface{})
	}
	for key, list := range lists {
		resolved, n := resolveRedactedList(list, stored, true)
		config[key] = resolved
		found += n
	}
	return found
}

// holdsPlaceholder reports whether a stored value is, or contains, the redaction placeholder. Such
// a value is not a credential, so it is never restored.
func holdsPlaceholder(value interface{}) bool {
	switch v := value.(type) {
	case string:
		return v == RedactedValue
	case map[string]interface{}:
		for _, child := range v {
			if holdsPlaceholder(child) {
				return true
			}
		}
	case []interface{}:
		for _, child := range v {
			if holdsPlaceholder(child) {
				return true
			}
		}
	}
	return false
}

// resolveRedactedList resolves the redacted values inside list and returns the resolved list with
// how many it found. Element i is resolved against stored element i. A bare RedactedValue element
// takes the stored element when that is a string or a number that is not a placeholder, and is left out
// otherwise. A stored list that was reordered since the export pairs the wrong elements, which is
// the limit of matching by position.
func resolveRedactedList(list, stored []interface{}, actions bool) ([]interface{}, int) {
	found := 0
	out := make([]interface{}, 0, len(list))
	for i, item := range list {
		var kept interface{}
		if i < len(stored) {
			kept = stored[i]
		}
		switch v := item.(type) {
		case string:
			if v != RedactedValue {
				out = append(out, item)
				continue
			}
			found++
			switch kept.(type) {
			case string, float64, json.Number:
				if !holdsPlaceholder(kept) {
					out = append(out, kept)
				}
			}
			continue
		case map[string]interface{}:
			child, _ := kept.(map[string]interface{})
			if actions {
				found += resolveActionURLs(v, child)
			} else {
				found += resolveRedacted(v, child)
			}
		case []interface{}:
			child, _ := kept.([]interface{})
			resolved, n := resolveRedactedList(v, child, false)
			found += n
			item = resolved
		}
		out = append(out, item)
	}
	return out, found
}

// actionsKey is the key of the list of Gen1 actions in a configuration, and actionURLsKey the key of
// an action's URL list.
const (
	actionsKey    = "actions"
	actionURLsKey = "secret_urls"
)

// keysFolded returns the keys of m that match name without regard to case. The configuration decoder
// matches keys that way, so an archive may spell a key another way and still state it.
func keysFolded(m map[string]interface{}, name string) []string {
	var keys []string
	for key := range m {
		if strings.EqualFold(key, name) {
			keys = append(keys, key)
		}
	}
	return keys
}

// countPlaceholders counts the placeholders in the value of a URL list, as a bare string (the SMA
// export) or as list elements (the other exports), and the other elements.
func countPlaceholders(urls interface{}) (placeholders, real int) {
	switch v := urls.(type) {
	case string:
		if v == RedactedValue {
			placeholders = 1
		}
	case []interface{}:
		for _, item := range v {
			if s, ok := item.(string); ok && s == RedactedValue {
				placeholders++
			} else {
				real++
			}
		}
	}
	return placeholders, real
}

// resolveActionURLs resolves the URL list of one action entry of an archive. The generic rule would
// restore by position and drop an element it cannot restore, so a list of placeholders with nothing
// stored becomes [], and for an action [] is the explicit clear that erases the device's URLs at the
// next apply. An action entry is therefore resolved by its own rule, and only where the value holds
// the placeholder, as a bare string (the SMA export) or as list elements (the other exports):
//
//   - a list with no placeholder is a value the archive's author wrote: it stays as it is, a clear
//     included;
//   - a list that mixes placeholders and URLs loses the key, because no element's position is to be
//     trusted;
//   - otherwise the entry takes the stored list whole, only when the stored entry at its position
//     agrees with it on everything but its secrets (and, for the list shape, holds as many URLs).
//     Any other entry loses the key, which apply reads as "leave alone".
//
// The key is read in any casing and kept as spelled, on the entry and on the stored entry alike. An
// entry that holds it in more than one casing loses all of them, and so does a stored entry (it holds
// no list): the decoder and this reading could not agree which one counts.
//
// It returns how many placeholders it found.
func resolveActionURLs(entry, stored map[string]interface{}) int {
	keys := keysFolded(entry, actionURLsKey)
	if len(keys) != 1 {
		found := 0
		for _, key := range keys {
			placeholders, _ := countPlaceholders(entry[key])
			found += placeholders
			delete(entry, key)
		}
		return found + resolveRedacted(entry, stored)
	}
	key := keys[0]
	urls := entry[key]
	paired := stored != nil && redact.SameWithoutSecrets(entry, stored)
	delete(entry, key)
	found := resolveRedacted(entry, stored)

	placeholders, real := countPlaceholders(urls)
	switch {
	case placeholders == 0:
		entry[key] = urls
	case real > 0:
		// mixed: the key is lost
	default:
		if storedKeys := keysFolded(stored, actionURLsKey); len(storedKeys) == 1 {
			if kept, ok := stored[storedKeys[0]].([]interface{}); ok && paired && !holdsPlaceholder(kept) {
				if list, isList := urls.([]interface{}); !isList || len(list) == len(kept) {
					entry[key] = kept
				}
			}
		}
	}
	return found + placeholders
}

// marshalObject returns the JSON text of m, with a nil map stored as an empty object.
func marshalObject(m map[string]interface{}) (string, error) {
	if m == nil {
		return "{}", nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
