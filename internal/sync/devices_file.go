package sync

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// The first two fields of every devices file. A published format stays.
const (
	DevicesFileFormat  = "shelly-manager-devices"
	DevicesFileVersion = 1
)

// ErrDevicesFileUnreadable means that a stored record cannot be written into a devices file.
var ErrDevicesFileUnreadable = errors.New("a stored record cannot be read")

// DevicesFile is the file that holds the devices and the templates.
type DevicesFile struct {
	Format    string         `json:"format" yaml:"format"`
	Version   int            `json:"version" yaml:"version"`
	Devices   []FileDevice   `json:"devices" yaml:"devices"`
	Templates []FileTemplate `json:"templates" yaml:"templates"`
}

// FileDevice is one device of a devices file. An empty field is left out.
type FileDevice struct {
	MAC         string     `json:"mac,omitempty" yaml:"mac,omitempty"`
	Name        string     `json:"name,omitempty" yaml:"name,omitempty"`
	Description string     `json:"description,omitempty" yaml:"description,omitempty"`
	Address     string     `json:"address,omitempty" yaml:"address,omitempty"`
	Hostname    string     `json:"hostname,omitempty" yaml:"hostname,omitempty"`
	Type        string     `json:"type,omitempty" yaml:"type,omitempty"`
	Model       string     `json:"model,omitempty" yaml:"model,omitempty"`
	Generation  int        `json:"generation,omitempty" yaml:"generation,omitempty"`
	Login       *FileLogin `json:"login,omitempty" yaml:"login,omitempty"`
	// Templates are the names of the device's templates, in the order they apply.
	Templates []string `json:"templates,omitempty" yaml:"templates,omitempty"`
	// Settings are what the device sets itself, on top of its templates.
	Settings map[string]any `json:"settings,omitempty" yaml:"settings,omitempty"`
}

// FileLogin is the login of a device.
type FileLogin struct {
	Enabled  bool   `json:"enabled" yaml:"enabled"`
	User     string `json:"user,omitempty" yaml:"user,omitempty"`
	Password string `json:"password,omitempty" yaml:"password,omitempty"`
}

// FileTemplate is one template of a devices file. An empty field is left out.
type FileTemplate struct {
	Name        string         `json:"name" yaml:"name"`
	Description string         `json:"description,omitempty" yaml:"description,omitempty"`
	Scope       string         `json:"scope" yaml:"scope"`
	DeviceType  string         `json:"device_type,omitempty" yaml:"device_type,omitempty"`
	Generation  int            `json:"generation,omitempty" yaml:"generation,omitempty"`
	IsDefault   bool           `json:"is_default,omitempty" yaml:"is_default,omitempty"`
	Variables   map[string]any `json:"variables,omitempty" yaml:"variables,omitempty"`
	Settings    map[string]any `json:"settings,omitempty" yaml:"settings,omitempty"`
}

// DevicesFile reads the devices and the templates as the file holds them. Without passwords, every
// saved password is RedactedValue.
func (e *SyncEngine) DevicesFile(ctx context.Context, includePasswords bool) (*DevicesFile, error) {
	db := e.dbManager.GetDB()
	if db == nil {
		return nil, ErrImportStoreUnavailable
	}
	var devices []database.Device
	var templates []configuration.ConfigTemplate
	// One snapshot, so a device and its templates are of the same moment. PostgreSQL's default level
	// would give the second read a later one.
	var options []*sql.TxOptions
	if db.Name() != "sqlite" {
		options = append(options, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	}
	if err := provider.Repeat(ctx, func() error {
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			devices, templates = nil, nil
			if err := tx.Find(&devices).Error; err != nil {
				return fmt.Errorf("load devices: %w", err)
			}
			if err := tx.Find(&templates).Error; err != nil {
				return fmt.Errorf("load templates: %w", err)
			}
			return nil
		}, options...)
	}); err != nil {
		return nil, err
	}
	// Sorted here, because the three databases order text differently.
	slices.SortFunc(devices, func(a, b database.Device) int {
		return cmp.Or(strings.Compare(a.MAC, b.MAC), cmp.Compare(a.ID, b.ID))
	})
	slices.SortFunc(templates, func(a, b configuration.ConfigTemplate) int { return strings.Compare(a.Name, b.Name) })

	file := &DevicesFile{
		Format: DevicesFileFormat, Version: DevicesFileVersion,
		Devices: make([]FileDevice, 0, len(devices)), Templates: make([]FileTemplate, 0, len(templates)),
	}
	names := make(map[uint]string, len(templates))
	for i := range templates {
		names[templates[i].ID] = templates[i].Name
		template, err := fileTemplate(&templates[i])
		if err != nil {
			return nil, err
		}
		file.Templates = append(file.Templates, template)
	}
	for i := range devices {
		device, err := fileDevice(&devices[i], names)
		if err != nil {
			return nil, err
		}
		file.Devices = append(file.Devices, device)
	}
	if !includePasswords {
		file.removePasswords()
	}
	return file, nil
}

// fileTemplate is a stored template as the file holds it.
func fileTemplate(stored *configuration.ConfigTemplate) (FileTemplate, error) {
	template := FileTemplate{
		Name: stored.Name, Description: stored.Description, Scope: stored.Scope,
		DeviceType: stored.DeviceType, Generation: stored.Generation, IsDefault: stored.IsDefault,
	}
	var err error
	if template.Settings, err = storedObject(string(stored.Config)); err != nil {
		return FileTemplate{}, fmt.Errorf("%w: the settings of template %q", ErrDevicesFileUnreadable, stored.Name)
	}
	if template.Variables, err = storedObject(string(stored.Variables)); err != nil {
		return FileTemplate{}, fmt.Errorf("%w: the variables of template %q", ErrDevicesFileUnreadable, stored.Name)
	}
	return template, nil
}

// fileDevice is a stored device as the file holds it. names holds the templates by their id; an id
// of a template that is gone is left out.
func fileDevice(stored *database.Device, names map[uint]string) (FileDevice, error) {
	unreadable := func(what string) (FileDevice, error) {
		return FileDevice{}, fmt.Errorf("%w: the %s of device %q (%s)", ErrDevicesFileUnreadable, what, stored.Name, stored.MAC)
	}
	device := FileDevice{
		MAC: stored.MAC, Name: stored.Name, Description: stored.Description,
		Address: stored.IP, Hostname: stored.Hostname, Type: stored.Type,
	}
	settings, err := storedObject(stored.Settings)
	if err != nil {
		return unreadable("settings")
	}
	device.Model, _ = settings["model"].(string)
	if generation, ok := settings["gen"].(int64); ok {
		device.Generation = int(generation)
	}
	device.Login = fileLogin(stored.Settings, settings)

	var ids []uint
	if stored.TemplateIDs != "" && json.Unmarshal([]byte(stored.TemplateIDs), &ids) != nil {
		return unreadable("template list")
	}
	for _, id := range ids {
		if name, ok := names[id]; ok {
			device.Templates = append(device.Templates, name)
		}
	}
	if device.Settings, err = storedObject(stored.Overrides); err != nil {
		return unreadable("differences")
	}
	// Without templates and differences, the desired configuration is the only record of what was
	// saved. With either, an import computes it from them, as the next save here would.
	if len(device.Templates) == 0 && len(device.Settings) == 0 {
		if device.Settings, err = storedObject(stored.DesiredConfig); err != nil {
			return unreadable("saved settings")
		}
	}
	return device, nil
}

// fileLogin is the login the server uses for the device, or nil when it has none.
func fileLogin(text string, settings map[string]any) *FileLogin {
	var login FileLogin
	login.Enabled, _ = settings["auth_enabled"].(bool)
	login.User, _ = settings["auth_user"].(string)
	login.Password, _ = settings["auth_pass"].(string)
	if user, password, ok := configuration.LegacyDeviceAuth(text); ok {
		login.User, login.Password = user, password
	}
	if login == (FileLogin{}) {
		return nil
	}
	return &login
}

// storedObject decodes a stored JSON object. No text and null are no object. Whole numbers keep
// every digit.
func storedObject(text string) (map[string]any, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	if !json.Valid([]byte(text)) {
		return nil, errors.New("not one JSON value")
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		return nil, err
	}
	exactNumbers(object)
	return object, nil
}

// exactNumbers replaces, in place, every json.Number with a number that both encoders write as a
// number.
func exactNumbers(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			v[key] = exactNumbers(child)
		}
	case []any:
		for i, child := range v {
			v[i] = exactNumbers(child)
		}
	case json.Number:
		if whole, err := v.Int64(); err == nil {
			return whole
		}
		if whole, err := strconv.ParseUint(v.String(), 10, 64); err == nil {
			return whole
		}
		if fraction, err := v.Float64(); err == nil {
			return fraction
		}
	}
	return value
}

// removePasswords replaces every saved password of the file with RedactedValue.
func (f *DevicesFile) removePasswords() {
	for i := range f.Devices {
		if login := f.Devices[i].Login; login != nil && login.Password != "" {
			login.Password = RedactedValue
		}
		removePasswords(f.Devices[i].Settings)
	}
	for i := range f.Templates {
		removePasswords(f.Templates[i].Settings)
		removePasswords(f.Templates[i].Variables)
	}
}

// removePasswords masks the values under secret names, which holds the action addresses too, and the
// login that an MQTT server address can carry.
func removePasswords(settings map[string]any) {
	redact.Mask(settings, RedactedValue)
	for _, section := range keysFolded(settings, "mqtt") {
		mqtt, ok := settings[section].(map[string]any)
		if !ok {
			continue
		}
		for _, key := range keysFolded(mqtt, "server") {
			server, _ := mqtt[key].(string)
			if at := strings.LastIndex(server, "@"); at >= 0 {
				mqtt[key] = RedactedValue + server[at:]
			}
		}
	}
}

// Encode writes the file as "json" or "yaml".
func (f *DevicesFile) Encode(format string) ([]byte, error) {
	if format != "json" && format != "yaml" {
		return nil, fmt.Errorf("unknown format %q", format)
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(f); err != nil {
		return nil, fmt.Errorf("encode the devices file: %w", err)
	}
	if format == "json" {
		return out.Bytes(), nil
	}
	content, err := asYAML(out.Bytes())
	if err != nil {
		return nil, fmt.Errorf("encode the devices file: %w", err)
	}
	return content, nil
}

// asYAML writes a JSON document as YAML. A text with a line break is quoted: the block form that
// yaml.v3 chooses by itself cannot be read back when the text starts with a tab.
func asYAML(document []byte) ([]byte, error) {
	var node yaml.Node
	if err := yaml.Unmarshal(escapeControls(document), &node); err != nil {
		return nil, err
	}
	blockStyle(&node)
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := errors.Join(encoder.Encode(&node), encoder.Close()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// escapeControls writes as \uXXXX the characters that JSON leaves as they are and the YAML reader
// refuses. They stand only inside texts.
func escapeControls(document []byte) []byte {
	var out bytes.Buffer
	for _, r := range string(document) {
		if (r >= 0x7f && r <= 0x9f) || r == 0xfeff || r == 0xfffe || r == 0xffff {
			fmt.Fprintf(&out, `\u%04x`, r)
			continue
		}
		out.WriteRune(r)
	}
	return out.Bytes()
}

// blockStyle drops the JSON look of a parsed document. The encoder still quotes a text that would
// read as something else.
func blockStyle(node *yaml.Node) {
	node.Style = 0
	if node.Kind == yaml.ScalarNode && strings.Contains(node.Value, "\n") {
		node.Style = yaml.DoubleQuotedStyle
	}
	for _, child := range node.Content {
		blockStyle(child)
	}
}
