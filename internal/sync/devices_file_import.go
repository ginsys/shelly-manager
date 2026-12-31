package sync

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// DevicesImportChoice names the records of a file that replace what is saved here: a device by its
// MAC address, or by its address where it has none, and a template by its name.
type DevicesImportChoice struct {
	ReplaceDevices   []string `json:"replace_devices"`
	ReplaceTemplates []string `json:"replace_templates"`
}

// DevicesImportDifference is a record of the file that is saved here with other content.
type DevicesImportDifference struct {
	Kind   string   `json:"kind"` // "device" or "template"
	Name   string   `json:"name"`
	Key    string   `json:"key"` // what a choice names
	Fields []string `json:"fields"`
	// LostPasswords are the saved passwords that go away when the record is replaced.
	LostPasswords []string `json:"lost_passwords,omitempty"`
	Replaced      bool     `json:"replaced"`
}

// DevicesImportReport says what an import did, or for a check what it would do.
type DevicesImportReport struct {
	NewDevices    []string                  `json:"new_devices"`
	NewTemplates  []string                  `json:"new_templates"`
	Different     []DevicesImportDifference `json:"different"`
	SameDevices   int                       `json:"same_devices"`
	SameTemplates int                       `json:"same_templates"`
	// Followers are the devices that follow a replaced template.
	Followers []string `json:"followers"`
	// SendAgain are the devices whose waiting Send ended because their settings changed.
	SendAgain []string `json:"send_again"`
	// NeedPassword are the places the file leaves a password out and none is saved here.
	NeedPassword []string `json:"need_password"`
	// UnreadableTemplates are the templates whose settings the devices computed here do not get,
	// because the settings cannot be read.
	UnreadableTemplates []string `json:"unreadable_templates"`
}

// errCheckOnly rolls the transaction of a check back.
var errCheckOnly = errors.New("check only")

// ImportDevicesFile reads a devices file and writes it, all of it or nothing. A check does the same
// and keeps nothing. Nothing is sent to a device.
func (e *SyncEngine) ImportDevicesFile(ctx context.Context, content []byte, choice DevicesImportChoice,
	checkOnly bool) (*DevicesImportReport, error) {
	file, err := readDevicesFile(content)
	if err != nil {
		return nil, err
	}
	db := e.dbManager.GetDB()
	if db == nil {
		return nil, ErrImportStoreUnavailable
	}
	var report *DevicesImportReport
	err = provider.RepeatTransaction(db.WithContext(ctx), func(tx *gorm.DB) error {
		run := &devicesImport{
			tx: tx, engine: e,
			report: &DevicesImportReport{
				NewDevices: []string{}, NewTemplates: []string{}, Different: []DevicesImportDifference{},
				Followers: []string{}, SendAgain: []string{}, NeedPassword: []string{},
				UnreadableTemplates: []string{},
			},
			replaced: map[uint]bool{}, written: map[uint]bool{},
			deviceChoice:   newReplaceList("replace_devices", choice.ReplaceDevices),
			templateChoice: newReplaceList("replace_templates", choice.ReplaceTemplates),
		}
		if failed := run.apply(file); failed != nil {
			return failed
		}
		report = run.report
		if checkOnly {
			return errCheckOnly
		}
		return nil
	})
	if err != nil && !errors.Is(err, errCheckOnly) {
		return nil, err
	}
	return report, nil
}

// devicesImport is one run of an import, inside its transaction.
type devicesImport struct {
	tx     *gorm.DB
	engine *SyncEngine
	report *DevicesImportReport

	templates map[string]*configuration.ConfigTemplate
	names     map[uint]string // the templates as they are saved, by id
	replaced  map[uint]bool   // templates this run replaced
	written   map[uint]bool   // devices whose templates or settings this run wrote

	deviceChoice, templateChoice *replaceList
}

// replaceList is one list of a choice, and the records of the file that each of its keys fits.
type replaceList struct {
	field string
	keys  []string
	fits  map[string]int
}

func newReplaceList(field string, keys []string) *replaceList {
	return &replaceList{field: field, keys: slices.Compact(slices.Sorted(slices.Values(keys))), fits: map[string]int{}}
}

// chooses notes a record of the file and reports whether a key names it: by its MAC address,
// compared in the form it is stored in, or by its exact name or address. An empty one names nothing.
func (l *replaceList) chooses(mac, text string) bool {
	chosen := false
	for _, named := range l.keys {
		if text != "" && named == text || mac != "" && configuration.StoredMAC(named) == configuration.StoredMAC(mac) {
			l.fits[named]++
			chosen = true
		}
	}
	return chosen
}

// check refuses a key that names two records of the file, or none. A record that is equal may be
// named: the same import is then accepted a second time.
func (l *replaceList) check() error {
	for _, named := range l.keys {
		switch {
		case l.fits[named] > 1:
			return mistake("%s: %s fits two records of the file", l.field, named)
		case l.fits[named] == 0:
			return mistake("%s: %s names no record of the file", l.field, named)
		}
	}
	return nil
}

func (i *devicesImport) apply(file *DevicesFile) error {
	// Under a row lock, so a template that a person saves meanwhile is not written over unseen.
	var templates []configuration.ConfigTemplate
	if err := i.tx.Clauses(clause.Locking{Strength: "UPDATE"}).Find(&templates).Error; err != nil {
		return fmt.Errorf("load templates: %w", err)
	}
	i.templates = make(map[string]*configuration.ConfigTemplate, len(templates))
	i.names = make(map[uint]string, len(templates))
	for t := range templates {
		i.templates[templates[t].Name] = &templates[t]
		i.names[templates[t].ID] = templates[t].Name
	}
	if err := i.checkNames(file); err != nil {
		return err
	}
	for t := range file.Templates {
		if err := i.template(file.Templates[t]); err != nil {
			return err
		}
	}
	if err := i.importDevices(file.Devices); err != nil {
		return err
	}
	for _, choice := range []*replaceList{i.templateChoice, i.deviceChoice} {
		if err := choice.check(); err != nil {
			return err
		}
	}
	return i.recompute()
}

// checkNames refuses a file that names one record twice, and on MySQL, which takes two names that
// differ only in case for one, such names.
func (i *devicesImport) checkNames(file *DevicesFile) error {
	folded := i.tx.Name() == "mysql"
	key := func(name string) string {
		if folded {
			return strings.ToLower(name)
		}
		return name
	}
	saved := map[string]string{}
	for name := range i.templates {
		saved[key(name)] = name
	}
	templates := map[string]bool{}
	for _, t := range file.Templates {
		if templates[key(t.Name)] {
			return mistake("template %s: the file holds two templates of this name", t.Name)
		}
		templates[key(t.Name)] = true
		if strings.Contains(t.Name, RedactedValue) {
			return mistake("template %s: a name cannot hold %s", t.Name, RedactedValue)
		}
		if name, ok := saved[key(t.Name)]; ok && name != t.Name {
			return mistake("template %s: a template here has this name in another case", t.Name)
		}
	}
	macs, addresses := map[string]bool{}, map[string]bool{}
	for n, d := range file.Devices {
		place := devicePlace(d.MAC, d.Address, n)
		if d.MAC == "" && d.Address == "" {
			return mistake("%s: a device needs a MAC address or an address", place)
		}
		if slices.ContainsFunc([]string{d.MAC, d.Address, d.Name}, func(text string) bool {
			return strings.Contains(text, RedactedValue)
		}) {
			return mistake("%s: a name, MAC address or address cannot hold %s", place, RedactedValue)
		}
		if mac := strings.ToUpper(configuration.StoredMAC(d.MAC)); mac != "" {
			if macs[mac] {
				return mistake("%s: the file holds two devices of this MAC address", place)
			}
			macs[mac] = true
		}
		if d.Address != "" {
			if addresses[d.Address] {
				return mistake("%s: the file holds two devices of this address", place)
			}
			addresses[d.Address] = true
		}
	}
	return nil
}

func (i *devicesImport) template(incoming FileTemplate) error {
	place := "template " + incoming.Name
	if strings.TrimSpace(incoming.Name) == "" {
		return mistake("a template has no name")
	}
	stored := i.templates[incoming.Name]
	var view, masked *FileTemplate
	if stored != nil {
		current, err := fileTemplate(stored)
		if err != nil {
			return mistake("%s: the template saved here cannot be read", place)
		}
		view = &current
		if masked, err = maskedCopy(&current, func(t *FileTemplate) {
			(&DevicesFile{Templates: []FileTemplate{*t}}).removePasswords()
		}); err != nil {
			return err
		}
	}
	resolved, different, lost, need, err := resolveRecord(&incoming, view, masked)
	if err != nil {
		return err
	}
	chosen := i.templateChoice.chooses("", incoming.Name)
	switch {
	case stored == nil:
		i.report.NewTemplates = append(i.report.NewTemplates, incoming.Name)
	case len(different) == 0:
		i.report.SameTemplates++
		i.needPassword(place, need)
		return nil
	default:
		i.report.Different = append(i.report.Different, DevicesImportDifference{
			Kind: "template", Name: incoming.Name, Key: incoming.Name,
			Fields: different, LostPasswords: lost, Replaced: chosen,
		})
		if !chosen {
			return nil
		}
		if incoming.Scope != stored.Scope {
			return mistake("%s, field scope: an import does not change the scope of a template", place)
		}
	}
	i.needPassword(place, need)
	// Of the template as it is written: a marker can leave a field empty.
	if configuration.ValidateTemplateScope(resolved.Scope, resolved.DeviceType) != nil {
		return mistake("%s, field scope: not a scope that goes with this device type", place)
	}
	schemaType := ""
	if resolved.Scope == configuration.ScopeDeviceType {
		schemaType = resolved.DeviceType
	}
	config, err := checkedSettings(place, schemaType, resolved.Settings)
	if err != nil {
		return err
	}
	var variables json.RawMessage
	if resolved.Variables != nil {
		if variables, err = json.Marshal(resolved.Variables); err != nil {
			return err
		}
	}
	if stored == nil {
		created := configuration.ConfigTemplate{
			Name: resolved.Name, Description: resolved.Description, Scope: resolved.Scope,
			DeviceType: resolved.DeviceType, Generation: resolved.Generation, IsDefault: resolved.IsDefault,
			Config: config, Variables: variables,
		}
		result := i.tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&created)
		if result.Error != nil {
			return fmt.Errorf("create a template: %w", result.Error)
		}
		if result.RowsAffected == 0 || created.ID == 0 {
			return mistake("%s: a template here has a name that the database takes for the same: "+
				"one saved while the import ran, or one that differs in case or accents", place)
		}
		i.templates[created.Name] = &created
		return nil
	}
	i.replaced[stored.ID] = true
	return i.tx.Model(&configuration.ConfigTemplate{}).Where("id = ?", stored.ID).Updates(map[string]any{
		"description": resolved.Description, "device_type": resolved.DeviceType,
		"generation": resolved.Generation, "is_default": resolved.IsDefault,
		"config": config, "variables": variables,
	}).Error
}

// checkedSettings is the JSON of settings, refused where the save routes would refuse them. The
// message names the settings and never their values.
func checkedSettings(place, deviceType string, settings map[string]any) (json.RawMessage, error) {
	if settings == nil {
		settings = map[string]any{}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	// The schema check reads numbers as a request body gives them, not as the file's spelling.
	var plain map[string]any
	if err := json.Unmarshal(raw, &plain); err != nil {
		return nil, mistake("%s: a number is too large", place)
	}
	// A section left empty sets nothing and a save takes it, also for a model that lacks it.
	maps.DeleteFunc(plain, func(_ string, section any) bool {
		object, ok := section.(map[string]any)
		return ok && len(object) == 0
	})
	errs := append(configuration.CheckConfigKeys(raw), configuration.ValidateConfigBody(deviceType, plain)...)
	if len(errs) > 0 {
		paths := make([]string, 0, len(errs))
		for _, e := range errs {
			paths = append(paths, e.Path)
		}
		slices.Sort(paths)
		return nil, mistake("%s: these settings cannot be saved: %s", place, strings.Join(slices.Compact(paths), ", "))
	}
	// The recompute reads settings into this type and leaves out a whole layer that it cannot read.
	var mistyped *json.UnmarshalTypeError
	if err := json.Unmarshal(raw, new(configuration.DeviceConfiguration)); errors.As(err, &mistyped) {
		return nil, mistake("%s: these settings cannot be saved: %s", place, mistyped.Field)
	} else if err != nil {
		return nil, mistake("%s: these settings cannot be read", place)
	}
	return raw, nil
}

// deviceRecord is a device of the file beside the device saved here, if any.
type deviceRecord struct {
	place    string
	stored   *database.Device
	resolved *FileDevice
	ids      []uint
}

func (i *devicesImport) importDevices(devices []FileDevice) error {
	var writes []deviceRecord
	matched := map[uint]bool{}
	for n, incoming := range devices {
		place := devicePlace(incoming.MAC, incoming.Address, n)
		// A record that the file names by its address only can be chosen by that address, also
		// where what is saved gives it a MAC address below.
		byAddress := ""
		if incoming.MAC == "" {
			byAddress = incoming.Address
		}
		stored, err := i.savedDevice(incoming)
		if err != nil {
			return err
		}
		var view, masked *FileDevice
		if stored != nil {
			if matched[stored.ID] {
				return mistake("%s: the file holds this device twice", place)
			}
			matched[stored.ID] = true
			current, unreadable := fileDevice(stored, i.names)
			if unreadable != nil {
				return mistake("%s: the device saved here cannot be read", place)
			}
			view = &current
			if masked, err = maskedCopy(&current, func(d *FileDevice) {
				(&DevicesFile{Devices: []FileDevice{*d}}).removePasswords()
			}); err != nil {
				return err
			}
			// The host name is what the device said last, and an absent address, MAC or generation is
			// none known.
			incoming.Hostname, incoming.MAC = current.Hostname, current.MAC
			if incoming.Address == "" {
				incoming.Address = current.Address
			}
			if incoming.Generation == 0 {
				incoming.Generation = current.Generation
			}
		}
		resolved, different, lost, need, err := resolveRecord(&incoming, view, masked)
		if err != nil {
			return err
		}
		// A login that is on and has no password is named, where no marker named it already.
		if login := resolved.Login; login != nil && login.Enabled && login.Password == "" &&
			!slices.ContainsFunc(need, func(at string) bool { return strings.HasPrefix(at, "login.password") }) {
			need = append(need, "login.password")
		}
		key := cmp.Or(incoming.MAC, incoming.Address)
		chosen := i.deviceChoice.chooses(incoming.MAC, byAddress)
		known := knownAs(resolved.Name, key)
		switch {
		case stored == nil:
			i.report.NewDevices = append(i.report.NewDevices, known)
		case len(different) == 0:
			i.report.SameDevices++
			i.needPassword("device "+known, need)
			continue
		default:
			i.report.Different = append(i.report.Different, DevicesImportDifference{
				Kind: "device", Name: stored.Name, Key: key, Fields: different, LostPasswords: lost, Replaced: chosen,
			})
			if !chosen {
				continue
			}
		}
		i.needPassword("device "+known, need)
		if err := checkTexts(place, stored, resolved); err != nil {
			return err
		}
		// The client refuses settings that hold a login and no generation.
		if resolved.Login != nil && resolved.Generation == 0 {
			return mistake("%s, field generation: a device with a login needs one", place)
		}
		record := deviceRecord{place: place, stored: stored, resolved: resolved, ids: []uint{}}
		for _, name := range resolved.Templates {
			template := i.templates[name]
			if template == nil {
				return mistake("%s: it names a template that is neither in the file nor here", place)
			}
			record.ids = append(record.ids, template.ID)
		}
		// The type stands for an absent model, as configuration.DeviceModel reads a saved device.
		if _, err := checkedSettings(place, cmp.Or(resolved.Model, resolved.Type), resolved.Settings); err != nil {
			return err
		}
		writes = append(writes, record)
	}
	return i.writeDevices(writes)
}

// knownAs is a device as a person knows it: its name, then the key that chooses it.
func knownAs(name, key string) string {
	if name == "" || name == key {
		return key
	}
	return name + " (" + key + ")"
}

// needPassword names the places of a record that have no password.
func (i *devicesImport) needPassword(place string, need []string) {
	for _, at := range need {
		i.report.NeedPassword = append(i.report.NeedPassword, place+": "+at)
	}
}

// checkTexts holds a name and a description that change to the limits of the device routes.
func checkTexts(place string, stored *database.Device, in *FileDevice) error {
	if stored == nil {
		stored = &database.Device{}
	}
	if in.Description != stored.Description && (utf8.RuneCountInString(in.Description) > database.DescriptionLimit ||
		strings.ContainsRune(in.Description, 0)) {
		return mistake("%s, field description: at most %d characters and no NUL character",
			place, database.DescriptionLimit)
	}
	if in.Name != stored.Name && strings.ContainsRune(in.Name, 0) {
		return mistake("%s, field name: no NUL character", place)
	}
	return nil
}

// savedDevice is the device saved here that the file names, by its MAC address or without one by
// its address. It is read under a row lock.
func (i *devicesImport) savedDevice(incoming FileDevice) (*database.Device, error) {
	// A session, because the lookup by MAC asks twice and must not keep its first condition.
	locked := i.tx.Clauses(clause.Locking{Strength: "UPDATE"}).Session(&gorm.Session{})
	var device database.Device
	var err error
	if incoming.MAC != "" {
		err = database.FirstDeviceByMAC(locked, &device, incoming.MAC)
	} else {
		err = locked.Where("ip = ?", incoming.Address).Take(&device).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up a device: %w", err)
	}
	return &device, nil
}

func (i *devicesImport) writeDevices(writes []deviceRecord) error {
	// Two devices can have swapped their addresses, so every address that changes is freed first.
	for _, w := range writes {
		if w.stored != nil && w.stored.IP != w.resolved.Address {
			if err := i.tx.Model(&database.Device{}).Where("id = ?", w.stored.ID).
				UpdateColumn("ip", releasePlaceholder(w.stored.ID)).Error; err != nil {
				return fmt.Errorf("release an address: %w", err)
			}
		}
	}
	for _, w := range writes {
		if err := i.checkAddress(w); err != nil {
			return err
		}
		if err := i.writeDevice(w); err != nil {
			return err
		}
	}
	return nil
}

// checkAddress refuses an address the device routes refuse, and one that another device has.
func (i *devicesImport) checkAddress(w deviceRecord) error {
	address := w.resolved.Address
	if address == "" {
		return nil
	}
	var id uint
	if w.stored != nil {
		id = w.stored.ID
	}
	if (w.stored == nil || w.stored.IP != address) && !configuration.ValidDeviceAddress(address) {
		return mistake("%s, field address: not a device address", w.place)
	}
	var holder database.Device
	err := i.tx.Where("ip = ? AND id <> ?", address, id).Take(&holder).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look up an address: %w", err)
	}
	// Named by its MAC address only where it is one, so a password written there stays out.
	named := strconv.FormatUint(uint64(holder.ID), 10)
	if macShape.MatchString(holder.MAC) {
		named = holder.MAC
	}
	return mistake("%s, field address: the device %s here has this address", w.place, named)
}

func (i *devicesImport) writeDevice(w deviceRecord) error {
	in := w.resolved
	ids, err := json.Marshal(w.ids)
	if err != nil {
		return err
	}
	overrides := []byte("{}")
	if len(in.Settings) > 0 {
		if overrides, err = json.Marshal(in.Settings); err != nil {
			return err
		}
	}
	if w.stored == nil {
		settings, failed := clientSettings("", in)
		if failed != nil {
			return failed
		}
		device := database.Device{
			MAC: in.MAC, IP: in.Address, Type: in.Type, Name: in.Name, Description: in.Description,
			Settings: settings, TemplateIDs: string(ids), Overrides: string(overrides),
			// As a device that is added by hand: it has no status, and it is dated by the add, because
			// MySQL cannot store a zero time.
			LastSeen: time.Now().UTC(),
		}
		if err = i.tx.Create(&device).Error; err != nil {
			return fmt.Errorf("create a device: %w", err)
		}
		if in.Hostname != "" {
			err = i.tx.Table("devices").Where("id = ?", device.ID).
				UpdateColumns(map[string]any{"hostname": in.Hostname, "first_hostname": in.Hostname}).Error
			if err != nil {
				return fmt.Errorf("store a host name: %w", err)
			}
		}
		i.written[device.ID] = len(w.ids) > 0 || len(in.Settings) > 0
		return nil
	}
	current, err := fileDevice(w.stored, i.names)
	if err != nil {
		return err
	}
	updates := map[string]any{
		"name": in.Name, "description": in.Description, "type": in.Type, "ip": in.Address,
		// Past the locked row's version: a writer that read the row before this import must find it changed.
		"updated_at": database.NextDeviceVersion(w.stored.UpdatedAt),
	}
	if in.Address == "" {
		updates["ip"] = nil
	}
	if in.Model != current.Model || in.Generation != current.Generation || !sameJSON(in.Login, current.Login) {
		if updates["settings"], err = clientSettings(w.stored.Settings, in); err != nil {
			return err
		}
	}
	if !slices.Equal(in.Templates, current.Templates) || !sameJSON(in.Settings, current.Settings) {
		updates["template_ids"], updates["overrides"] = string(ids), string(overrides)
		i.written[w.stored.ID] = true
	}
	if err := i.tx.Model(&database.Device{}).Where("id = ?", w.stored.ID).Updates(updates).Error; err != nil {
		return fmt.Errorf("update a device: %w", err)
	}
	return nil
}

// clientSettings writes the model, the generation and the login of in into the stored settings of a
// device and leaves every other name. The older login pair goes, because it would be read again. A
// device without settings of its own keeps none: the client reads none as a Gen1 device.
func clientSettings(stored string, in *FileDevice) (string, error) {
	settings, err := storedMap(stored)
	if err != nil {
		return "", err
	}
	if settings == nil {
		settings = map[string]any{}
	}
	for name := range settings {
		if slices.ContainsFunc([]string{"model", "gen", "auth_enabled", "auth_user", "auth_pass"},
			func(own string) bool { return strings.EqualFold(name, own) }) {
			delete(settings, name)
		}
	}
	configuration.RemoveOlderPair(settings)
	if in.Model != "" {
		settings["model"] = in.Model
	}
	if in.Generation != 0 {
		settings["gen"] = in.Generation
	}
	if in.Login != nil {
		settings["auth_enabled"], settings["auth_user"], settings["auth_pass"] = in.Login.Enabled, in.Login.User, in.Login.Password
	}
	if len(settings) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(settings)
	return string(raw), err
}

// noteUnreadable names the templates of a device whose settings the recompute cannot read, and so
// leaves out. A template that this run wrote was checked before.
func (i *devicesImport) noteUnreadable(templateIDs string) {
	var ids []uint
	if json.Unmarshal([]byte(templateIDs), &ids) != nil {
		return
	}
	for _, id := range ids {
		name := i.names[id]
		template := i.templates[name]
		if template == nil || i.replaced[id] || slices.Contains(i.report.UnreadableTemplates, name) {
			continue
		}
		if json.Unmarshal(template.Config, new(configuration.DeviceConfiguration)) != nil {
			i.report.UnreadableTemplates = append(i.report.UnreadableTemplates, name)
			slices.Sort(i.report.UnreadableTemplates)
		}
	}
}

// recompute makes the desired configuration of every device this run wrote and of every device that
// follows a replaced template, as a save does. A device whose configuration changes waits to be sent.
func (i *devicesImport) recompute() error {
	// Every row is locked, so no other server edits a follower, or gives a device a replaced template,
	// between this list and the commit.
	var devices []database.Device
	if err := i.tx.Clauses(clause.Locking{Strength: "UPDATE"}).Find(&devices).Error; err != nil {
		return fmt.Errorf("list devices: %w", err)
	}
	service := configuration.NewConfigurationService(configuration.NewGormConfigRepositoryOn(i.tx, i.engine.logger),
		nil, i.engine.logger)
	hasConfigs, err := hasTable(i.tx, &configuration.DeviceConfig{})
	if err != nil {
		return err
	}
	for _, device := range devices {
		follows := usesAnyTemplate(device.TemplateIDs, i.replaced)
		// A device without a MAC address and an address is named by its number, as in a mistake.
		key := cmp.Or(device.MAC, device.IP, fmt.Sprintf("device %d", device.ID))
		if follows {
			i.report.Followers = append(i.report.Followers, knownAs(device.Name, key))
		}
		if !follows && !i.written[device.ID] {
			continue
		}
		i.noteUnreadable(device.TemplateIDs)
		// The recompute would leave out all of them, and the device would lose them.
		if device.Overrides != "" &&
			json.Unmarshal([]byte(device.Overrides), new(configuration.DeviceConfiguration)) != nil {
			// A device without a MAC address and an address is named by its number here.
			return mistake("%s, field settings: the settings saved here cannot be read",
				devicePlace(device.MAC, device.IP, int(device.ID)-1))
		}
		var last uint
		if err := i.tx.Model(&configuration.DesiredConfigHistory{}).Select("COALESCE(MAX(id), 0)").Scan(&last).Error; err != nil {
			return fmt.Errorf("read the history: %w", err)
		}
		if err := service.RecomputeDesiredConfig(device.ID); err != nil {
			return fmt.Errorf("recompute device %d: %w", device.ID, err)
		}
		if err := i.tx.Model(&configuration.DesiredConfigHistory{}).Where("device_id = ? AND id > ?", device.ID, last).
			Update("action", "import").Error; err != nil {
			return fmt.Errorf("name the history: %w", err)
		}
		var after database.Device
		if err := i.tx.Select("desired_config").Take(&after, device.ID).Error; err != nil {
			return fmt.Errorf("read device %d after recompute: %w", device.ID, err)
		}
		if after.DesiredConfig != device.DesiredConfig {
			if err := writeDeviceConfigRow(i.tx, device.ID, after.DesiredConfig, hasConfigs); err != nil {
				return fmt.Errorf("device %d configuration row: %w", device.ID, err)
			}
			// A waiting Send sends what is saved when the device wakes: the person presses it again.
			ended, err := database.EndWaitingSend(i.tx, device.ID)
			if err != nil {
				return fmt.Errorf("end the waiting send of device %d: %w", device.ID, err)
			}
			if ended {
				i.report.SendAgain = append(i.report.SendAgain, knownAs(device.Name, key))
			}
		}
	}
	return nil
}

// releasePlaceholder returns an address for a device that is waiting for its address from the file.
// The suffix is 128 random bits, so a stored or given value equals it under no collation of the
// unique IP index (case, trailing spaces, accents) except by a 2^-128 chance, and it stays well
// under the column limit. crypto/rand.Read never returns an error: it ends the process if the
// system source fails, which nothing here could recover from.
func releasePlaceholder(id uint) string {
	token := make([]byte, 16)
	_, _ = rand.Read(token)
	return fmt.Sprintf("import-hold-%d-%s", id, hex.EncodeToString(token))
}

// usesAnyTemplate reports whether a stored template list names one of templates. A list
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

// writeDeviceConfigRow keeps the device_configs row in step with a desired configuration the
// import wrote to devices.desired_config. The reads of a device's configuration and of its import
// status use only that table, and answered 500 for a device without a row. The row is "pending",
// like config_applied=false: the device has not received it. An existing row keeps its template.
// Nothing happens for an empty configuration, or when the installation has no device_configs table.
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
