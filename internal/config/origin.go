package config

import (
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/viper"
)

// OriginKind says where the value of a setting came from at the start.
type OriginKind string

const (
	FromDefault    OriginKind = "default"
	FromFile       OriginKind = "file"
	FromVariable   OriginKind = "variable"
	FromSecretFile OriginKind = "secret_file"
)

// Origin is where one setting's value came from. Variable names the environment variable for FromVariable,
// and the _FILE variable for FromSecretFile.
type Origin struct {
	Kind     OriginKind
	Variable string
}

// Fixed tells that the configuration gives the value: the settings file, a variable or a secret file.
func (o Origin) Fixed() bool { return o.Kind != "" && o.Kind != FromDefault }

// Origin is where the value of key, such as "discovery.timeout", came from.
func (c *Config) Origin(key string) Origin {
	if o, ok := c.origins[key]; ok {
		return o
	}
	return Origin{Kind: FromDefault}
}

// SetOrigin records where the value of key came from, for code that overrides a loaded value.
func (c *Config) SetOrigin(key string, o Origin) {
	if c.origins == nil {
		c.origins = map[string]Origin{}
	}
	c.origins[key] = o
}

// SettingsFile is the path of the settings file that was read.
func (c *Config) SettingsFile() string { return c.file }

// recordOrigins runs right after the load, while viper still holds what it read.
func (c *Config) recordOrigins() {
	c.file = viper.ConfigFileUsed()
	for _, key := range Keys() {
		loaded, _ := c.Value(key).(map[string]string)
		if name := setVariable(key, loaded); name != "" {
			c.SetOrigin(key, Origin{Kind: FromVariable, Variable: name})
		} else if viper.InConfig(key) {
			c.SetOrigin(key, Origin{Kind: FromFile})
		}
	}
}

// setVariable names the variables that give key, or entries of it, their value, and is "" for none. An empty
// variable counts as not set, as viper counts it. loaded is the map of a setting made of entries: an entry's variable
// can still lose to the file, as with a dotted key beside a null section, so it counts only where the entry holds its
// value.
func setVariable(key string, loaded map[string]string) string {
	var names []string
	for _, k := range append([]string{key}, viper.AllKeys()...) {
		if k != key && !strings.HasPrefix(k, key+".") {
			continue
		}
		name := "SHELLY_" + strings.ToUpper(strings.ReplaceAll(k, ".", "_"))
		value := os.Getenv(name)
		if value == "" || (k != key && loaded[strings.TrimPrefix(k, key+".")] != value) {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return strings.Join(slices.Compact(names), ", ")
}

// Keys is the name of every setting of Config, as the settings file writes it.
func Keys() []string {
	var keys []string
	walk(reflect.ValueOf(Config{}), "", func(key string, _ reflect.Value) { keys = append(keys, key) })
	return keys
}

// Value is what key holds, and nil for a name that is no setting.
func (c *Config) Value(key string) any {
	var found any
	walk(reflect.ValueOf(*c), "", func(k string, v reflect.Value) {
		if k == key {
			found = v.Interface()
		}
	})
	return found
}

func walk(v reflect.Value, prefix string, visit func(string, reflect.Value)) {
	for i := range v.NumField() {
		field := v.Type().Field(i)
		if !field.IsExported() {
			continue
		}
		key := prefix + field.Tag.Get("mapstructure")
		if field.Type.Kind() == reflect.Struct {
			walk(v.Field(i), key+".", visit)
			continue
		}
		visit(key, v.Field(i))
	}
}
