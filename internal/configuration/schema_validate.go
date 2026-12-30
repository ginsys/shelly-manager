package configuration

import (
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"sort"
	"strings"
)

// FieldError is one field of a configuration body that does not match its schema. Path is the
// dotted path of the field, as in the desired-configuration sources map (for example
// "relay.relays.0.auto_off").
type FieldError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
	// noSuchName marks a key that no setting has: the decoder drops it.
	noSuchName bool
}

// ValidateConfigBody checks a stored configuration body (a template or a device override)
// against the device schema of deviceType (GetDeviceConfigurationSchema). An empty deviceType
// uses the schema of every section, as GetTemplateConfigurationSchema does for global and group
// templates.
//
// It checks the type, minimum, maximum, maxLength, pattern and enum of each value, as the UI form
// does (ui/src/utils/config-form.ts validateValue). A top-level section that the model does not
// have is an error. Other keys that the schema does not describe are not checked, because
// DeviceConfiguration stores some fields that the schema leaves out. The errors are sorted by
// path.
func ValidateConfigBody(deviceType string, body map[string]interface{}) []FieldError {
	schema := GetDeviceConfigurationSchema(deviceType)
	sections, _ := schema["properties"].(map[string]interface{})
	every, _ := GetDeviceConfigurationSchema("")["properties"].(map[string]interface{})

	var errs []FieldError
	for name, value := range body {
		section, ok := sections[name].(map[string]interface{})
		if !ok {
			if _, known := every[name]; known {
				errs = append(errs, FieldError{Path: name, Message: fmt.Sprintf("%s has no %s settings", deviceType, name)})
			}
			continue
		}
		errs = append(errs, validateNode(section, value, name)...)
	}
	sort.Slice(errs, func(i, j int) bool { return errs[i].Path < errs[j].Path })
	return errs
}

func validateNode(schema map[string]interface{}, value interface{}, path string) []FieldError {
	if value == nil {
		return nil
	}
	fail := func(msg string) []FieldError { return []FieldError{{Path: path, Message: msg}} }

	switch schema["type"] {
	case "object":
		obj, ok := value.(map[string]interface{})
		if !ok {
			return fail("Must be an object")
		}
		props, _ := schema["properties"].(map[string]interface{})
		var errs []FieldError
		for key, child := range obj {
			if childSchema, ok := props[key].(map[string]interface{}); ok {
				errs = append(errs, validateNode(childSchema, child, path+"."+key)...)
			}
		}
		return errs
	case "array":
		list, ok := value.([]interface{})
		if !ok {
			return fail("Must be a JSON list")
		}
		items, ok := schema["items"].(map[string]interface{})
		if !ok {
			return nil
		}
		var errs []FieldError
		for i, item := range list {
			errs = append(errs, validateNode(items, item, fmt.Sprintf("%s.%d", path, i))...)
		}
		return errs
	case "integer":
		n, ok := value.(float64)
		if !ok || n != math.Trunc(n) {
			return fail("Must be a whole number")
		}
	case "number":
		if _, ok := value.(float64); !ok {
			return fail("Must be a number")
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fail("Must be true or false")
		}
	case "string":
		if _, ok := value.(string); !ok {
			return fail("Must be text")
		}
	}

	if n, ok := value.(float64); ok {
		if min, ok := schemaNumber(schema["minimum"]); ok && n < min {
			return fail(fmt.Sprintf("Must be at least %v", schema["minimum"]))
		}
		if max, ok := schemaNumber(schema["maximum"]); ok && n > max {
			return fail(fmt.Sprintf("Must be at most %v", schema["maximum"]))
		}
	}
	if s, ok := value.(string); ok {
		if maxLen, ok := schemaNumber(schema["maxLength"]); ok && float64(len([]rune(s))) > maxLen {
			return fail(fmt.Sprintf("Must be at most %v characters", schema["maxLength"]))
		}
		if pattern, ok := schema["pattern"].(string); ok && pattern != "" {
			re, err := regexp.Compile("^(?:" + pattern + ")$")
			if err == nil && !re.MatchString(s) {
				return fail("Does not match the required format")
			}
		}
		// An empty string reads as "not set": apply, not the schema, refuses a static address mode
		// that has no address, and an empty peer means multicast.
		if s != "" {
			switch schema["format"] {
			case "ipv4":
				if !isIPv4(s) {
					return fail("Must be an IPv4 address")
				}
			case "hostname":
				if !validTimeServer(s) {
					return fail("Must be a host name or an IPv4 address")
				}
			case "endpoint":
				// A Gen1 device stores the MQTT broker as host:port, and apply accepts that form. A Gen2
				// apply takes an IPv6 broker as a bare address with the port in its own field, and
				// refuses the bracketed one-string form, so the bare address passes and [addr]:port does not.
				if !validTimeServer(s) && !isHostPort(s) && !isIPv6Literal(s) {
					// No message repeats the address: it can hold a password.
					if strings.Contains(s, "@") {
						return fail("Must not hold a login: use the fields for the user and the password")
					}
					return fail("Must be a host name or an IP address, optionally followed by :port (an IPv6 address takes its port in the Port field)")
				}
			case "hostport":
				if !isHostPort(s) {
					return fail("Must be host:port, with a host name or IPv4 address and a port from 1 to 65535")
				}
			}
		}
	}
	if options := schemaEnum(schema["enum"]); options != nil {
		for _, option := range options {
			if option == value {
				return nil
			}
		}
		parts := make([]string, len(options))
		for i, option := range options {
			parts[i] = fmt.Sprint(option)
		}
		return fail("Must be one of: " + strings.Join(parts, ", "))
	}
	return nil
}

// isIPv4 reports whether s is a dotted IPv4 address: four decimal parts, no sign, no leading
// zero, no space, no IPv6 form. The form's check (ui/src/utils/config-form.ts) holds the same rule.
func isIPv4(s string) bool {
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.Is4()
}

// isIPv6Literal reports whether s is an IPv6 address in colon-hex form: no brackets, no zone, no
// embedded IPv4 part and no port. The form's check (ui/src/utils/config-form.ts) holds the same
// rule; both read testdata/config/hosts.json.
func isIPv6Literal(s string) bool {
	if strings.ContainsAny(s, ".%[]") {
		return false
	}
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.Is6()
}

// isHostPort reports whether s is host:port: a host that validTimeServer accepts, one colon, and a
// decimal port from 1 to 65535 with no sign and no leading zero. The form's check
// (ui/src/utils/config-form.ts) holds the same rule; both read testdata/config/hosts.json.
func isHostPort(s string) bool {
	host, port, found := strings.Cut(s, ":")
	if !found || !validTimeServer(host) || port == "" || port[0] == '0' || len(port) > 5 {
		return false
	}
	n := 0
	for _, r := range port {
		if r < '0' || r > '9' {
			return false
		}
		n = n*10 + int(r-'0')
	}
	return n >= 1 && n <= 65535
}

// ValidDeviceAddress reports whether s can stand as the host of a URL that asks a device: a host
// name or IPv4 address, or an IPv6 address in brackets, each with an optional :port. It takes no
// path, query, user part or scheme.
func ValidDeviceAddress(s string) bool {
	rest, bracketed := strings.CutPrefix(s, "[")
	if !bracketed {
		return validTimeServer(s) || isHostPort(s)
	}
	host, port, found := strings.Cut(rest, "]")
	// isHostPort checks the ":port" that follows the bracket, against a stand-in host.
	return found && isIPv6Literal(host) && (port == "" || strings.HasPrefix(port, ":") && isHostPort("a"+port))
}

// schemaNumber reads a schema bound, which the schema builders write as an int or a float64.
func schemaNumber(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case float64:
		return n, true
	default:
		return 0, false
	}
}

// schemaEnum reads an enum list as JSON values, so a decoded body value compares equal to it.
func schemaEnum(v interface{}) []interface{} {
	switch list := v.(type) {
	case []interface{}:
		return list
	case []string:
		out := make([]interface{}, len(list))
		for i, s := range list {
			out[i] = s
		}
		return out
	default:
		return nil
	}
}
