package configuration

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	secrets "github.com/ginsys/shelly-manager/internal/redact"
)

// OwnSettings gives the text an import stores as a device's own settings, so that a template does not replace
// what the import brought (ginsys/shelly-manager#1171): the saved settings without what the device's templates
// already give, with a password and the fields that say where it is sent kept together. Empty saved settings
// give "{}".
// It reports false where the device has no saved settings, or has ones the typed model does not hold whole:
// as own settings such a text would lose names or could not be read.
func (s *ConfigurationService) OwnSettings(deviceID uint) (string, bool, error) {
	device, err := s.repo.GetDevice(deviceID)
	if err != nil {
		return "", false, fmt.Errorf("failed to get device: %w", err)
	}
	if _, parseErr := StoredDesiredConfig(device.DesiredConfig); parseErr != nil {
		if errors.Is(parseErr, ErrNoDesiredConfig) && device.DesiredConfig != "" {
			return "{}", true, nil
		}
		return "", false, nil
	}

	inherited, _, err := s.GetInheritedConfig(deviceID)
	if err != nil {
		return "", false, err
	}
	encoded, err := json.Marshal(inherited)
	if err != nil {
		return "", false, fmt.Errorf("failed to marshal the template settings: %w", err)
	}
	given, ok := decodeObject(encoded)
	if !ok {
		return "", false, errors.New("failed to read the template settings")
	}
	if len(given) == 0 {
		return device.DesiredConfig, true, nil
	}

	saved, savedOK := decodeObject([]byte(device.DesiredConfig))
	own, ownOK := decodeObject([]byte(device.DesiredConfig))
	if !savedOK || !ownOK {
		return "", false, errors.New("failed to read the saved settings")
	}
	takeOut(own, given)
	keepPasswordGroups(own, saved)
	encoded, err = secrets.EncodeJSON(own)
	if err != nil {
		return "", false, fmt.Errorf("failed to encode the own settings: %w", err)
	}
	return string(encoded), true, nil
}

func decodeObject(raw []byte) (map[string]any, bool) {
	doc, ok := secrets.DecodeJSON(raw)
	object, isObject := doc.(map[string]any)
	return object, ok && isObject
}

// keepPasswordGroups keeps a saved password and the fields that say where it is sent (secretBindings)
// together: where own still holds one of them, own gets all of them as saved. So a later change of a template
// cannot send the device's password somewhere else, or the template's password to the device's destination.
func keepPasswordGroups(own, saved map[string]any) {
	for slot, bound := range secretBindings {
		if _, ok := valueAt(saved, strings.Split(slot, ".")); !ok {
			continue
		}
		group := append([]string{slot}, bound...)
		if !slices.ContainsFunc(group, func(field string) bool {
			_, held := valueAt(own, strings.Split(field, "."))
			return held
		}) {
			continue
		}
		for _, field := range group {
			path := strings.Split(field, ".")
			if value, ok := valueAt(saved, path); ok {
				putAt(own, path, value)
			}
		}
	}
}

// putAt stores value at path, and makes the objects on the way that tree does not have.
func putAt(tree map[string]any, path []string, value any) {
	for _, step := range path[:len(path)-1] {
		child, ok := tree[step].(map[string]any)
		if !ok {
			child = map[string]any{}
			tree[step] = child
		}
		tree = child
	}
	tree[path[len(path)-1]] = value
}

// takeOut removes from own every value that given holds equally: objects key by key, a list as a whole.
func takeOut(own, given map[string]any) {
	for key, value := range own {
		other, held := given[key]
		if !held {
			continue
		}
		child, isObject := value.(map[string]any)
		otherChild, otherIsObject := other.(map[string]any)
		switch {
		case isObject && otherIsObject:
			takeOut(child, otherChild)
			if len(child) == 0 {
				delete(own, key)
			}
		case reflect.DeepEqual(value, other):
			delete(own, key)
		}
	}
}
