package sync

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/rawtext"
	"github.com/ginsys/shelly-manager/internal/database/seal"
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
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	Scope       string `json:"scope" yaml:"scope"`
	DeviceType  string `json:"device_type,omitempty" yaml:"device_type,omitempty"`
	Generation  int    `json:"generation,omitempty" yaml:"generation,omitempty"`
	IsDefault   bool   `json:"is_default,omitempty" yaml:"is_default,omitempty"`
	// Variables are stored as an object or as a list of variables.
	Variables any            `json:"variables,omitempty" yaml:"variables,omitempty"`
	Settings  map[string]any `json:"settings,omitempty" yaml:"settings,omitempty"`
}

// ErrImportStoreUnavailable means the engine has no database.
var ErrImportStoreUnavailable = errors.New("import store unavailable")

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
	if err := provider.RepeatTransaction(db.WithContext(ctx), func(tx *gorm.DB) error {
		devices, templates = nil, nil
		if err := tx.Find(&devices).Error; err != nil {
			return fmt.Errorf("load devices: %w", err)
		}
		if err := tx.Find(&templates).Error; err != nil {
			return fmt.Errorf("load templates: %w", err)
		}
		return nil
	}, options...); err != nil {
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
	template.Variables, err = storedVariables(string(stored.Variables))
	// A stored text that is no JSON arrives here as a stand-in text.
	if err != nil || rawtext.IsUnreadable(stored.Variables) {
		return FileTemplate{}, fmt.Errorf("%w: the variables of template %q", ErrDevicesFileUnreadable, stored.Name)
	}
	markGone(template.Settings)
	template.Variables = markGone(template.Variables) // the variables can be one text
	return template, nil
}

// markGone puts RedactedValue where a value is lost or still encrypted: a password belongs there and
// the file does not hold it. Maps and lists are changed in place.
func markGone(value any) any {
	switch v := value.(type) {
	case string:
		if seal.Gone(v) {
			return RedactedValue
		}
	case map[string]any:
		for name, child := range v {
			v[name] = markGone(child)
		}
	case []any:
		for i, child := range v {
			v[i] = markGone(child)
		}
	}
	return value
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
	// The client reads a few names of these settings, so two other names that differ in case stay.
	if _, err := storedMap(stored.Settings); err != nil {
		return unreadable("settings")
	}
	readClientSettings(stored.Settings, &device)
	if login := device.Login; login != nil {
		for _, value := range []*string{&login.User, &login.Password} {
			if seal.Gone(*value) {
				*value = RedactedValue
			}
		}
	}

	var ids []uint
	var err error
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
	markGone(device.Settings)
	return device, nil
}

// readClientSettings fills in the model, the generation and the login as the server's client reads
// them from the settings of a device: a name counts in any case, and so does the older login pair.
func readClientSettings(text string, device *FileDevice) {
	var stored struct {
		Model       string `json:"model"`
		Gen         int    `json:"gen"`
		AuthEnabled bool   `json:"auth_enabled"`
		AuthUser    string `json:"auth_user"`
		AuthPass    string `json:"auth_pass"`
	}
	// A value of another type leaves its own field empty and the others as they are.
	_ = json.Unmarshal([]byte(text), &stored)
	if stored.AuthUser == "" && stored.AuthPass == "" {
		if user, password, ok := configuration.LegacyDeviceAuth(text); ok {
			stored.AuthEnabled, stored.AuthUser, stored.AuthPass = true, user, password
		}
	}
	device.Model, device.Generation = stored.Model, stored.Gen
	login := FileLogin{Enabled: stored.AuthEnabled, User: stored.AuthUser, Password: stored.AuthPass}
	if login != (FileLogin{}) {
		device.Login = &login
	}
}

// spellNumbers writes every number of value as both forms of the file write it, so that the saved
// record an import compares with reads like the file.
func spellNumbers(value any) any {
	switch v := value.(type) {
	case json.Number:
		return json.Number(yamlNumber(v.String()))
	case map[string]any:
		for name, child := range v {
			v[name] = spellNumbers(child)
		}
	case []any:
		for n, child := range v {
			v[n] = spellNumbers(child)
		}
	}
	return value
}

// storedValue decodes a stored JSON value. No text is no value. A number keeps every digit.
func storedValue(text string) (any, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	value, ok := redact.DecodeJSON([]byte(text))
	if !ok {
		return nil, errors.New("not one JSON value")
	}
	return spellNumbers(value), nil
}

// storedMap decodes a stored JSON object. No text and null are no object.
func storedMap(text string) (map[string]any, error) {
	value, err := storedValue(text)
	if err != nil || value == nil {
		return nil, err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("not an object")
	}
	return object, nil
}

// storedObject decodes stored configuration. A name that stands twice, in any case, is refused: the
// server reads both as one setting and the file would keep only one of the values.
func storedObject(text string) (map[string]any, error) {
	object, err := storedMap(text)
	if object != nil && redact.HasRepeatedMember([]byte(text)) {
		return nil, errors.New("a name stands twice")
	}
	return object, err
}

// storedVariables decodes the variables of a template.
func storedVariables(text string) (any, error) {
	value, err := storedValue(text)
	return noneIfEmpty(value), err
}

// noneIfEmpty reads an empty object or list of variables as no variables, saved or in a file.
func noneIfEmpty(variables any) any {
	switch v := variables.(type) {
	case map[string]any:
		if len(v) == 0 {
			return nil
		}
	case []any:
		if len(v) == 0 {
			return nil
		}
	}
	return variables
}

// removePasswords replaces every saved password of the file with RedactedValue.
func (f *DevicesFile) removePasswords() {
	for i := range f.Devices {
		if login := f.Devices[i].Login; login != nil && login.Password != "" {
			login.Password = RedactedValue
		}
		withoutPasswords("", f.Devices[i].Settings, false)
	}
	for i := range f.Templates {
		withoutPasswords("", f.Templates[i].Settings, false)
		// A variable can hold the address that a setting takes, under any name.
		withoutPasswords("", f.Templates[i].Variables, true)
	}
}

// withoutPasswords returns value, held under name, without the secrets in it; maps and lists are
// changed in place. A secret name is the one the server masks on every read, which holds the action
// addresses too. An object under one is left out as a whole, because its own names can be secrets; a
// list keeps its length. A variable in a list carries its name beside its value.
func withoutPasswords(name string, value any, anyAddress bool) any {
	secret := redact.SecretKey(name)
	switch v := value.(type) {
	case map[string]any:
		if secret && len(v) > 0 {
			return RedactedValue
		}
		// The server reads the names of a variable in any case.
		// Where two of them stand, a secret one decides.
		variable := ""
		for key, child := range v {
			if text, ok := child.(string); ok && strings.EqualFold(key, "name") && redact.SecretKey(text) {
				variable = text
			}
		}
		for key, child := range v {
			held := key
			if strings.EqualFold(key, "default_value") && redact.SecretKey(variable) {
				held = variable
			}
			v[key] = withoutPasswords(held, child, anyAddress)
		}
	case []any:
		for i, child := range v {
			v[i] = withoutPasswords(name, child, anyAddress)
		}
	case string:
		if secret && v != "" {
			return RedactedValue
		}
		return withoutAddressLogin(name, v, anyAddress)
	case json.Number:
		if secret {
			return RedactedValue
		}
	}
	return value
}

// ipv6Host is an IPv6 address in brackets, with or without a zone.
const ipv6Host = `\[[0-9A-Fa-f:.]+(?:%[A-Za-z0-9._~-]+)?\]`

// knownAddress is the only text with a login of which parts are kept: [scheme:]//login@host[:port]
// with or without a path, or login@host[:port].
var knownAddress = regexp.MustCompile(`^((?:[A-Za-z][A-Za-z0-9+.-]*:)?//)?([^\s/?#@()\[\]{}]*)` +
	`@((?:[A-Za-z0-9_.-]+|` + ipv6Host + `)(?::[0-9]*)?)(/[^\s@]*)?$`)

// plainHostURL is a URL with no login: its host is a name without a port, or a name with a dot or an
// IPv6 address with or without one. An "@" after it stands in the path or the query.
var plainHostURL = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9+.-]*:)?//(?:[A-Za-z0-9_.-]+|` +
	`(?:[A-Za-z0-9_-]+\.[A-Za-z0-9_.-]*|` + ipv6Host + `)(?::[0-9]+)?)[/?#]\S*$`)

// withoutAddressLogin leaves the login in front of an address out of a text. Every text with an "@"
// that is not a known address is left out whole. Outside "server" a text without "//" stays, unless
// it can be a variable's address (anyAddress) with a ":" in front of the "@".
func withoutAddressLogin(name, text string, anyAddress bool) string {
	at := strings.LastIndex(text, "@")
	if at < 0 {
		return text
	}
	if !strings.EqualFold(name, "server") {
		switch urls := strings.Count(text, "//"); {
		case urls == 0 && (!anyAddress || !strings.Contains(text[:at], ":")):
			return text
		case urls == 1 && plainHostURL.MatchString(text):
			return text
		}
	}
	parts := knownAddress.FindStringSubmatch(text)
	if parts == nil {
		return RedactedValue
	}
	scheme, login, host, path := parts[1], parts[2], parts[3], parts[4]
	switch {
	case (scheme == "" && path != "") || strings.Contains(path, "//"):
		return RedactedValue
	case login == "":
		return text
	}
	return scheme + RedactedValue + "@" + host + path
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

// asYAML writes a JSON document as YAML, value by value: a number keeps its spelling, and a name of
// any length can be written. Reading the JSON as YAML refuses a long one.
func asYAML(document []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.UseNumber()
	node, err := yamlNode(decoder)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := errors.Join(encoder.Encode(node), encoder.Close()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// yamlNode reads the next JSON value of decoder.
func yamlNode(decoder *json.Decoder) (*yaml.Node, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch v := token.(type) {
	case json.Delim:
		node := &yaml.Node{Kind: yaml.SequenceNode}
		if v == '{' {
			node.Kind = yaml.MappingNode
		}
		for decoder.More() {
			// The names and the values of an object come one after the other, as yaml.v3 holds them.
			child, childErr := yamlNode(decoder)
			if childErr != nil {
				return nil, childErr
			}
			node.Content = append(node.Content, child)
		}
		_, err = decoder.Token()
		return node, err
	case string:
		node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
		// The block form of a text with a line break cannot be read back when it starts with a tab.
		if strings.Contains(v, "\n") || olderYAMLValue.MatchString(v) || beyondFloat(v) {
			node.Style = yaml.DoubleQuotedStyle
		}
		return node, nil
	case nil:
		return &yaml.Node{Kind: yaml.ScalarNode, Value: "null"}, nil
	case json.Number:
		return &yaml.Node{Kind: yaml.ScalarNode, Value: yamlNumber(v.String())}, nil
	default:
		return &yaml.Node{Kind: yaml.ScalarNode, Value: fmt.Sprint(v)}, nil
	}
}

// yamlNumber spells a JSON number so that a YAML 1.1 reader takes it for one: with an exponent it
// needs a point and a signed exponent. The value stays.
func yamlNumber(number string) string {
	mantissa, exponent, found := strings.Cut(strings.ToLower(number), "e")
	if !found {
		return number
	}
	if !strings.Contains(mantissa, ".") {
		mantissa += ".0"
	}
	if !strings.HasPrefix(exponent, "+") && !strings.HasPrefix(exponent, "-") {
		exponent = "+" + exponent
	}
	return mantissa + "e" + exponent
}

// olderYAMLValue matches the texts that a YAML 1.1 reader takes for a truth value or for a number in
// base 60. yaml.v3 quotes every other text that would read as something else.
var olderYAMLValue = regexp.MustCompile(`^(y|Y|n|N|yes|Yes|YES|no|No|NO|on|On|ON|off|Off|OFF|[-+]?[0-9][0-9_]*(:[0-5]?[0-9])+(\.[0-9_]*)?)$`)
