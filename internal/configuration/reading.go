package configuration

import (
	"encoding/json"
	"strings"
)

// readingNoise is what a reading holds that is no setting, so a new value of it is no change. This is
// the one list of these. A dot joins keys, and "[]" after a key stands for every item of that list.
var readingNoise = []string{
	"_metadata",          // added by the manager: it holds the time of the read
	"time",               // Gen1: the device's clock
	"unixtime",           // Gen1: the device's clock
	"serial",             // Gen1: a number that moves by itself
	"cfg_changed_cnt",    // Gen1: counts changes of the settings
	"sys.cfg_rev",        // Gen2: counts changes of the settings
	"has_update",         // a newer firmware is offered; nothing was set
	"actions_stats",      // Gen1: counts of actions
	"cloud.connected",    // Gen1: state: connected to the cloud now
	"relays[].ison",      // state: on or off now
	"relays[].has_timer", // state: a timer runs now
	"relays[].power",     // state: the power drawn now
	"lights[].ison",      // state: on or off now
	"lights[].has_timer", // state: a timer runs now
	"rollers[].state",    // state: opening, closing or stopped now
	"rollers[].power",    // state: the power drawn now
	"rollers[].is_valid", // state: whether that power reading is usable
}

// WithoutReadingNoise returns a reading without readingNoise. A text that is no JSON object is
// returned as it is.
func WithoutReadingNoise(reading json.RawMessage) json.RawMessage {
	var document map[string]any
	if err := json.Unmarshal(reading, &document); err != nil || document == nil {
		return reading
	}
	for _, path := range readingNoise {
		dropPath(document, strings.Split(path, "."))
	}
	out, err := json.Marshal(document)
	if err != nil {
		return reading
	}
	return out
}

func dropPath(node map[string]any, keys []string) {
	key, isList := strings.CutSuffix(keys[0], "[]")
	switch {
	case len(keys) == 1:
		delete(node, key)
	case isList:
		items, _ := node[key].([]any)
		for _, item := range items {
			if object, ok := item.(map[string]any); ok {
				dropPath(object, keys[1:])
			}
		}
	default:
		if object, ok := node[key].(map[string]any); ok {
			dropPath(object, keys[1:])
		}
	}
}

// CompareDocuments returns every difference between two JSON objects.
func (s *Service) CompareDocuments(before, after json.RawMessage) []ConfigDifference {
	return s.compareConfigurations(before, after)
}
