package configuration

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"
)

// CompareResult holds the result of comparing two configurations
type CompareResult struct {
	Match       bool               `json:"match"`
	Differences []ConfigDifference `json:"differences"`

	// values and items are what the comparison looked at, for the table of the settings
	// (reading_compare.go). They are no part of the answer of verify or drift.
	values []comparedValue
	items  map[string]listItem
}

// comparedValue is one setting as the comparison saw it: a single value, a whole plain list, or a
// section or channel that the device does not have.
type comparedValue struct {
	path     string
	expected any  // nil: not set
	actual   any  // nil: the device has none
	compared bool // false: the value is only listed
	equal    bool
	// unset marks a plain zero, which stands for "not set" (see mergeInto).
	unset bool
}

// listItem names the channel behind one position of a list.
type listItem struct {
	id   int
	name string
}

// FieldCompareRule defines how a specific field should be compared
type FieldCompareRule struct {
	Path        string                        // Field path pattern (supports wildcards)
	SkipCompare bool                          // Don't compare this field
	Tolerance   float64                       // For numeric fields
	Normalize   func(interface{}) interface{} // Normalize before compare
	Severity    string                        // "critical", "warning", "info" (default: critical)
	Category    string                        // "security", "network", "device", "system", "metadata"
	ExactList   bool                          // A list must match whole: an extra actual element is a difference
}

// defaultCompareRules defines the default comparison rules
var defaultCompareRules = []FieldCompareRule{
	// Skip read-only fields
	{Path: "system.mac", SkipCompare: true},
	{Path: "system.firmware", SkipCompare: true},
	{Path: "system.fw_id", SkipCompare: true},

	// Write-only secret: Gen1 GET /settings never returns the MQTT password, so a read-back can
	// never equal what was written. Apply still writes it, so the device schema marks it
	// applicable (gen1ApplicablePaths); it is the one named write-only exception.
	{Path: "mqtt.pass", SkipCompare: true},
	// Same for the login: Gen1 GET /settings returns enabled and username, never the password.
	{Path: "auth.pass", SkipCompare: true},
	// And for the Wi-Fi keys: GET /settings never returns the station or the access point key.
	{Path: "wifi.password", SkipCompare: true},
	{Path: "wifi.ap.pass", SkipCompare: true},

	// A schedule is the whole list the device keeps: a rule left on the device is not the desired schedule.
	{Path: "relay.relays.*.schedule_rules", ExactList: true},
	{Path: "light.lights.*.schedule_rules", ExactList: true},
	{Path: "roller.schedule_rules", ExactList: true},
	// An action keeps the whole URL list that is desired: a URL left on the device, or a list that was
	// cleared and is not empty, is a difference. Without the rule a device-only URL reads as a match.
	{Path: "actions.*.secret_urls", ExactList: true},

	// A Gen1 word and the Gen2 word of the same meaning are one value (gen2_channels.go).
	{Path: "relay.relays.*.default_state", Normalize: gen2InitialStateWord},
	{Path: "light.lights.*.default_state", Normalize: gen2LightInitialStateWord},
	{Path: "input.inputs.*.mode", Normalize: gen2InModeWord},

	// Tolerance for coordinates (about 10 meters)
	{Path: "location.latitude", Tolerance: 0.0001, Category: "system"},
	{Path: "location.longitude", Tolerance: 0.0001, Category: "system"},
	{Path: "location.lat", Tolerance: 0.0001, Category: "system"},
	{Path: "location.lng", Tolerance: 0.0001, Category: "system"},

	// Warnings for non-critical fields
	{Path: "system.device.name", Severity: "warning", Category: "metadata"},
	{Path: "led.*", Severity: "warning", Category: "device"},
}

// ConfigComparator compares device configurations
type ConfigComparator struct {
	rules []FieldCompareRule

	// byID pairs the elements of a list that carry a unique id with the element of the same id,
	// not the one at the same position. Without it every list is compared by position, which is
	// what Gen1 needs: a Gen1 channel's id is its position.
	byID bool
}

// NewChannelIDConfigComparator creates a comparator that pairs channels by id. A Gen2 device
// reports the channels it has, so a desired channel 1 must meet channel 1 and not the first one.
func NewChannelIDConfigComparator() *ConfigComparator {
	return &ConfigComparator{rules: defaultCompareRules, byID: true}
}

// NewConfigComparator creates a new comparator with default rules
func NewConfigComparator() *ConfigComparator {
	return &ConfigComparator{
		rules: defaultCompareRules,
	}
}

// NewConfigComparatorWithRules creates a comparator with custom rules
func NewConfigComparatorWithRules(rules []FieldCompareRule) *ConfigComparator {
	return &ConfigComparator{
		rules: rules,
	}
}

// Compare compares expected (desired) with actual (from device) configurations
func (c *ConfigComparator) Compare(expected, actual *DeviceConfiguration) *CompareResult {
	result := &CompareResult{
		Match:       true,
		Differences: []ConfigDifference{},
	}

	if expected == nil && actual == nil {
		return result
	}

	if expected == nil || actual == nil {
		result.Match = false
		result.Differences = append(result.Differences, ConfigDifference{
			Path:     "",
			Expected: scrubActionValue("", expected),
			Actual:   scrubActionValue("", actual),
			Type:     "modified",
			Severity: "critical",
			Category: "system",
		})
		return result
	}

	// Compare using reflection
	c.compareStruct(reflect.ValueOf(expected).Elem(), reflect.ValueOf(actual).Elem(), "", result)

	return result
}

func (c *ConfigComparator) compareStruct(expected, actual reflect.Value, prefix string, result *CompareResult) {
	if !expected.IsValid() || !actual.IsValid() {
		return
	}

	expectedType := expected.Type()

	for i := 0; i < expected.NumField(); i++ {
		field := expectedType.Field(i)
		if !field.IsExported() {
			continue
		}

		// Get JSON tag for field name
		fieldName := c.getFieldName(field)
		path := fieldName
		if prefix != "" {
			path = prefix + "." + fieldName
		}

		// Check if this field should be skipped
		rule := c.findRule(path)
		expectedField := expected.Field(i)
		actualField := actual.Field(i)
		if rule != nil && rule.SkipCompare {
			c.listSkipped(expectedField, actualField, path, result)
			continue
		}

		seen := len(result.values)
		c.compareFields(expectedField, actualField, path, rule, result)
		if isPlain(expectedField.Kind()) && expectedField.IsZero() {
			for j := seen; j < len(result.values); j++ {
				result.values[j].unset = true
			}
		}
	}
}

func isPlain(kind reflect.Kind) bool {
	return kind != reflect.Pointer && kind != reflect.Struct && kind != reflect.Slice
}

// listSkipped lists a setting that is not compared.
func (c *ConfigComparator) listSkipped(expected, actual reflect.Value, path string, result *CompareResult) {
	if expected.Kind() == reflect.Pointer && expected.IsNil() || isPlain(expected.Kind()) && expected.IsZero() {
		c.listDeviceOnly(actual, path, result)
		return
	}
	result.values = append(result.values, comparedValue{path: path, expected: valueOf(expected), actual: valueOf(actual)})
}

// listDeviceOnly lists what the device has where nothing is set.
func (c *ConfigComparator) listDeviceOnly(actual reflect.Value, path string, result *CompareResult) {
	switch {
	case actual.Kind() == reflect.Pointer:
		if actual.IsNil() {
			return
		}
		inner := actual.Elem()
		section := inner.Kind() == reflect.Struct && !isOpaqueStruct(inner.Type())
		channels := inner.Kind() == reflect.Slice && inner.Type().Elem().Kind() == reflect.Struct
		if !section && !channels {
			result.values = append(result.values, comparedValue{path: path, actual: valueOf(actual)})
			return
		}
		c.listDeviceOnly(inner, path, result)
	case actual.Kind() == reflect.Struct && !isOpaqueStruct(actual.Type()):
		for i := 0; i < actual.NumField(); i++ {
			field := actual.Type().Field(i)
			if field.IsExported() {
				c.listDeviceOnly(actual.Field(i), path+"."+c.getFieldName(field), result)
			}
		}
	case actual.Kind() == reflect.Slice && actual.Type().Elem().Kind() == reflect.Struct:
		for i := 0; i < actual.Len(); i++ {
			elemPath := fmt.Sprintf("%s.%d", path, i)
			result.addItem(elemPath, actual.Index(i))
			c.listDeviceOnly(actual.Index(i), elemPath, result)
		}
	case actual.Kind() == reflect.Slice && actual.IsNil(), isPlain(actual.Kind()) && actual.IsZero():
	default:
		result.values = append(result.values, comparedValue{path: path, actual: valueOf(actual)})
	}
}

// valueOf is the value behind a field, or nil for a nil pointer.
func valueOf(v reflect.Value) any {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	return v.Interface()
}

// addItem notes which channel stands at path: its id and, for an action, its name.
func (r *CompareResult) addItem(path string, element reflect.Value) {
	var item listItem
	if id := element.FieldByName("ID"); id.IsValid() && id.Kind() == reflect.Int {
		item.id = int(id.Int())
	} else if index := element.FieldByName("Index"); index.IsValid() && index.Kind() == reflect.Int {
		item.id = int(index.Int())
		item.name = element.FieldByName("Name").String()
	} else {
		return
	}
	if r.items == nil {
		r.items = map[string]listItem{}
	}
	r.items[path] = item
}

func (c *ConfigComparator) compareFields(expected, actual reflect.Value, path string, rule *FieldCompareRule, result *CompareResult) {
	// Handle nil pointers
	if expected.Kind() == reflect.Pointer {
		if expected.IsNil() {
			// Expected is nil (inherit), don't compare
			c.listDeviceOnly(actual, path, result)
			return
		}
		if actual.IsNil() {
			// Expected has value but actual is nil
			c.addDifference(result, path, expected.Elem().Interface(), nil, "removed", rule)
			result.values = append(result.values, comparedValue{path: path, expected: expected.Elem().Interface(), compared: true})
			return
		}
		// Both non-nil, compare pointed values
		c.compareFields(expected.Elem(), actual.Elem(), path, rule, result)
		return
	}

	// Handle struct fields. A struct with no exported field, such as time.Time, has nothing to walk
	// into: it is compared as one value below.
	if expected.Kind() == reflect.Struct && !isOpaqueStruct(expected.Type()) {
		c.compareStruct(expected, actual, path, result)
		return
	}

	// Handle slices
	if expected.Kind() == reflect.Slice {
		c.compareSlices(expected, actual, path, rule, result)
		return
	}

	// Compare primitive values
	equal := c.valuesEqual(expected.Interface(), actual.Interface(), rule)
	if !equal {
		c.addDifference(result, path, expected.Interface(), actual.Interface(), "modified", rule)
	}
	result.values = append(result.values,
		comparedValue{path: path, expected: expected.Interface(), actual: actual.Interface(), compared: true, equal: equal})
}

// elementIDs returns the ID field of each element of a slice of channels (relays, inputs), and
// whether every element has one and no two share it. A slice that fails that test is compared by
// position, as before.
func elementIDs(slice reflect.Value) ([]int, bool) {
	if slice.Type().Elem().Kind() != reflect.Struct {
		return nil, false
	}
	if field, ok := slice.Type().Elem().FieldByName("ID"); !ok || field.Type.Kind() != reflect.Int {
		return nil, false
	}
	ids := make([]int, slice.Len())
	seen := map[int]bool{}
	for i := range ids {
		ids[i] = int(slice.Index(i).FieldByName("ID").Int())
		if seen[ids[i]] {
			return nil, false
		}
		seen[ids[i]] = true
	}
	return ids, true
}

// compareSlicesByID pairs each expected channel with the actual channel of the same id, so a device
// that holds channels 0 and 1 is not read as desired channel 1 against actual channel 0.
func (c *ConfigComparator) compareSlicesByID(expected, actual reflect.Value, expectedIDs, actualIDs []int, path string, rule *FieldCompareRule, result *CompareResult) {
	actualByID := map[int]int{}
	for j, id := range actualIDs {
		actualByID[id] = j
	}
	matched := map[int]bool{}
	for i, id := range expectedIDs {
		elemPath := fmt.Sprintf("%s.%d", path, i)
		result.addItem(elemPath, expected.Index(i))
		j, ok := actualByID[id]
		if !ok {
			c.addDifference(result, elemPath, expected.Index(i).Interface(), nil, "removed", rule)
			result.values = append(result.values, comparedValue{path: elemPath, expected: expected.Index(i).Interface(), compared: true})
			continue
		}
		matched[j] = true
		elemRule := c.findRule(elemPath)
		if elemRule == nil {
			elemRule = rule
		}
		c.compareFields(expected.Index(i), actual.Index(j), elemPath, elemRule, result)
	}
	if rule != nil && rule.ExactList {
		for j := 0; j < actual.Len(); j++ {
			if !matched[j] {
				c.addDifference(result, fmt.Sprintf("%s.%d", path, j), nil, actual.Index(j).Interface(), "added", rule)
			}
		}
	}

	// The channels only the device has follow the desired ones.
	next := len(expectedIDs)
	for j := 0; j < actual.Len(); j++ {
		if !matched[j] {
			elemPath := fmt.Sprintf("%s.%d", path, next)
			result.addItem(elemPath, actual.Index(j))
			c.listDeviceOnly(actual.Index(j), elemPath, result)
			next++
		}
	}
}

func (c *ConfigComparator) compareSlices(expected, actual reflect.Value, path string, rule *FieldCompareRule, result *CompareResult) {
	if expected.Type().Elem().Kind() != reflect.Struct {
		if expected.IsNil() {
			c.listDeviceOnly(actual, path, result)
		}
		// A plain list is one setting, whatever number of its elements differ.
		seen, differences := len(result.values), len(result.Differences)
		defer func() {
			if expected.IsNil() {
				return
			}
			result.values = append(result.values[:seen], comparedValue{path: path, expected: expected.Interface(),
				actual: actual.Interface(), compared: true, equal: len(result.Differences) == differences})
		}()
	}
	if c.byID {
		if expectedIDs, ok := elementIDs(expected); ok {
			if actualIDs, ok := elementIDs(actual); ok {
				c.compareSlicesByID(expected, actual, expectedIDs, actualIDs, path, rule, result)
				return
			}
		}
	}

	expectedLen := expected.Len()
	actualLen := actual.Len()

	// Compare elements up to the shorter length
	maxLen := expectedLen
	if actualLen < maxLen {
		maxLen = actualLen
	}

	for i := 0; i < maxLen; i++ {
		elemPath := fmt.Sprintf("%s.%d", path, i)
		elemRule := c.findRule(elemPath)
		if elemRule == nil {
			elemRule = rule
		}
		if expected.Index(i).Kind() == reflect.Struct {
			result.addItem(elemPath, expected.Index(i))
		}
		c.compareFields(expected.Index(i), actual.Index(i), elemPath, elemRule, result)
	}

	// Report extra elements in expected (missing from actual)
	for i := actualLen; i < expectedLen; i++ {
		elemPath := fmt.Sprintf("%s.%d", path, i)
		c.addDifference(result, elemPath, expected.Index(i).Interface(), nil, "removed", rule)
		if expected.Index(i).Kind() == reflect.Struct {
			result.addItem(elemPath, expected.Index(i))
		}
		result.values = append(result.values, comparedValue{path: elemPath, expected: expected.Index(i).Interface(), compared: true})
	}
	if actual.Type().Elem().Kind() == reflect.Struct {
		for i := expectedLen; i < actualLen; i++ {
			elemPath := fmt.Sprintf("%s.%d", path, i)
			result.addItem(elemPath, actual.Index(i))
			c.listDeviceOnly(actual.Index(i), elemPath, result)
		}
	}

	// An exact list also reports the elements the device holds beyond the desired ones
	if rule != nil && rule.ExactList {
		for i := expectedLen; i < actualLen; i++ {
			elemPath := fmt.Sprintf("%s.%d", path, i)
			c.addDifference(result, elemPath, nil, actual.Index(i).Interface(), "added", rule)
		}
	}
}

func (c *ConfigComparator) valuesEqual(expected, actual interface{}, rule *FieldCompareRule) bool {
	// Apply normalization if specified
	if rule != nil && rule.Normalize != nil {
		expected = rule.Normalize(expected)
		actual = rule.Normalize(actual)
	}

	// Handle numeric tolerance
	if rule != nil && rule.Tolerance > 0 {
		expectedFloat, ok1 := toFloat64(expected)
		actualFloat, ok2 := toFloat64(actual)
		if ok1 && ok2 {
			return math.Abs(expectedFloat-actualFloat) <= rule.Tolerance
		}
	}

	// A time is the same instant whatever location or monotonic reading it carries.
	if expectedTime, ok := expected.(time.Time); ok {
		actualTime, ok := actual.(time.Time)
		return ok && expectedTime.Equal(actualTime)
	}

	// String comparison
	if expectedStr, ok := expected.(string); ok {
		actualStr, ok := actual.(string)
		if !ok {
			return false
		}
		return expectedStr == actualStr
	}

	// Default deep equality
	return reflect.DeepEqual(expected, actual)
}

func (c *ConfigComparator) addDifference(result *CompareResult, path string, expected, actual interface{}, diffType string, rule *FieldCompareRule) {
	severity := "critical"
	category := "device"

	if rule != nil {
		if rule.Severity != "" {
			severity = rule.Severity
		}
		if rule.Category != "" {
			category = rule.Category
		}
	}

	// Infer category from path if not specified
	if category == "device" {
		category = c.inferCategory(path)
	}

	result.Match = false
	// No difference ever holds an action URL: it can carry a password or a token, and a difference
	// reaches the drift and verify responses and the stored drift report as it is built here.
	result.Differences = append(result.Differences, ConfigDifference{
		Path:        path,
		Expected:    scrubActionValue(path, expected),
		Actual:      scrubActionValue(path, actual),
		Type:        diffType,
		Severity:    severity,
		Category:    category,
		Description: fmt.Sprintf("Value mismatch at %s", path),
	})
}

func (c *ConfigComparator) inferCategory(path string) string {
	lowerPath := strings.ToLower(path)

	switch {
	case strings.HasPrefix(lowerPath, "wifi"):
		return "network"
	case strings.HasPrefix(lowerPath, "mqtt"):
		return "network"
	case strings.HasPrefix(lowerPath, "auth"):
		return "security"
	case strings.HasPrefix(lowerPath, "cloud"):
		return "network"
	case strings.HasPrefix(lowerPath, "coiot"):
		return "network"
	case strings.HasPrefix(lowerPath, "system"):
		return "system"
	case strings.HasPrefix(lowerPath, "location"):
		return "system"
	case strings.HasPrefix(lowerPath, "relay"):
		return "device"
	case strings.HasPrefix(lowerPath, "input"):
		return "device"
	case strings.HasPrefix(lowerPath, "led"):
		return "device"
	case strings.HasPrefix(lowerPath, "power"):
		return "device"
	default:
		return "device"
	}
}

func (c *ConfigComparator) findRule(path string) *FieldCompareRule {
	for i := range c.rules {
		if c.pathMatches(path, c.rules[i].Path) {
			return &c.rules[i]
		}
	}
	return nil
}

func (c *ConfigComparator) pathMatches(path, pattern string) bool {
	// Exact match
	if path == pattern {
		return true
	}

	// Wildcard matching
	patternParts := strings.Split(pattern, ".")
	pathParts := strings.Split(path, ".")

	if len(patternParts) != len(pathParts) {
		return false
	}

	for i, pp := range patternParts {
		if pp == "*" {
			continue
		}
		if pp != pathParts[i] {
			return false
		}
	}

	return true
}

func (c *ConfigComparator) getFieldName(field reflect.StructField) string {
	// Try JSON tag first
	jsonTag := field.Tag.Get("json")
	if jsonTag != "" && jsonTag != "-" {
		// Handle "fieldname,omitempty" format
		parts := strings.Split(jsonTag, ",")
		if parts[0] != "" {
			return parts[0]
		}
	}

	// Fall back to field name in lowercase
	return strings.ToLower(field.Name)
}

func toFloat64(v interface{}) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case float32:
		return float64(val), true
	case int:
		return float64(val), true
	case int64:
		return float64(val), true
	case int32:
		return float64(val), true
	case *float64:
		if val != nil {
			return *val, true
		}
		return 0, false
	case *int:
		if val != nil {
			return float64(*val), true
		}
		return 0, false
	default:
		return 0, false
	}
}

// HasErrors returns true if there are any critical-level differences
func (r *CompareResult) HasErrors() bool {
	for _, diff := range r.Differences {
		if diff.Severity == "critical" {
			return true
		}
	}
	return false
}

// ErrorCount returns the number of critical-level differences
func (r *CompareResult) ErrorCount() int {
	count := 0
	for _, diff := range r.Differences {
		if diff.Severity == "critical" {
			count++
		}
	}
	return count
}

// WarningCount returns the number of warning-level differences
func (r *CompareResult) WarningCount() int {
	count := 0
	for _, diff := range r.Differences {
		if diff.Severity == "warning" {
			count++
		}
	}
	return count
}
