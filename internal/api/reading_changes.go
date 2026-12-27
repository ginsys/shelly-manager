package api

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// readingChanges is what the newest read of a device found against the read before it.
type readingChanges struct {
	Changed  bool   `json:"changed"`
	BeforeAt string `json:"before_at,omitempty"` // when the reading before was made
	// Settings are the differences under the names of the typed configuration, secrets masked. It is
	// empty where only values that the typed configuration has no field for changed.
	Settings json.RawMessage `json:"settings,omitempty"`
}

// nothingToCompare is the answer for a reading with no reading before it, and for a stored
// configuration that is no reading.
var nothingToCompare = json.RawMessage("null")

// sinceBefore gives the since_before member of the typed read, or nil, which leaves the member out,
// where the history cannot tell. A read that finds no change writes no history row, and a read that
// finds one writes a row with its changes after it sets the sync time of the stored configuration.
// So the newest row is about this reading where it is not older than that time and holds the same
// text. Any other newest row has to hold the same settings, or the history does not lead here: a row
// was not written, or another read ran since config was loaded.
func (h *Handler) sinceBefore(config *configuration.DeviceConfig, device *database.Device) json.RawMessage {
	if config.SyncStatus != "synced" || config.LastSynced == nil {
		return nothingToCompare
	}
	rows, err := h.Service.ConfigSvc.GetConfigHistory(config.DeviceID, 1)
	if err != nil {
		h.logger.WithFields(map[string]any{"device_id": config.DeviceID, "error": err.Error()}).
			Warn("Failed to read what the last read of the device changed")
		return nil
	}
	if len(rows) == 0 {
		return nil
	}
	row := rows[0]

	answer := readingChanges{}
	switch {
	case !row.CreatedAt.Before(*config.LastSynced) && bytes.Equal(row.NewConfig, config.Config):
		if row.Action != "import" {
			return nil
		}
		if len(row.Changes) == 0 || string(row.Changes) == "null" {
			return nothingToCompare
		}
		answer.Changed = true
		answer.BeforeAt = readAt(row.OldConfig)
		answer.Settings = h.changedSettings(row.OldConfig, config.Config, device, false)
	case len(h.Service.ConfigSvc.CompareDocuments(
		configuration.WithoutReadingNoise(row.NewConfig), configuration.WithoutReadingNoise(config.Config))) > 0:
		return nil
	}
	out, err := json.Marshal(answer)
	if err != nil {
		return nil
	}
	return out
}

// historyEntry is a row of the history route.
type historyEntry struct {
	configuration.ConfigHistory
	// Read says what a read of the device found. Only the rows of reads have it.
	Read *readFound `json:"read,omitempty"`
}

// readFound is what a read found against the reading before it.
type readFound struct {
	First bool `json:"first,omitempty"` // no row of the device is older
	// Compared is false where the row holds no reading before, so nothing is said to have changed.
	Compared bool `json:"compared"`
	// Settings are the changes under the names of the typed configuration, secrets masked.
	Settings json.RawMessage `json:"settings,omitempty"`
	// Own are changed paths, in the device's own names, that Settings does not hold.
	Own []string `json:"own,omitempty"`
}

// historyEntries masks the newest rows of one device, at most limit, and says what each read found.
// rows may hold one more, which only tells what was stored before the oldest row of the answer.
func (h *Handler) historyEntries(deviceID uint, rows []configuration.ConfigHistory, limit int) []historyEntry {
	device, err := h.Service.DB.GetDevice(deviceID)
	if err != nil {
		h.logger.WithFields(map[string]any{"device_id": deviceID, "error": err.Error()}).
			Warn("Failed to read the device, so its history names no setting of the form")
	}
	masked := maskConfigHistory(rows[:min(limit, len(rows))])
	entries := make([]historyEntry, len(masked))
	for i := range masked {
		entries[i].ConfigHistory = masked[i]
		if rows[i].Action != "import" {
			continue
		}
		var older *configuration.ConfigHistory
		if i+1 < len(rows) {
			older = &rows[i+1]
		}
		entries[i].Read = h.readFound(rows[i], older, device)
	}
	return entries
}

// readFound says what the read of row found. older is the row stored before it, or nil. The stored
// texts are compared as they are and masked afterwards, so a changed secret is listed.
func (h *Handler) readFound(row configuration.ConfigHistory, older *configuration.ConfigHistory,
	device *database.Device) *readFound {
	noText := func(text json.RawMessage) bool { return len(text) == 0 || string(text) == "null" }
	found := &readFound{First: older == nil && noText(row.OldConfig)}
	// A row without changes compared nothing. Earlier versions also compared a read with a stored edit,
	// whose own row then holds the very text that the read gives as the value before.
	if noText(row.Changes) ||
		(older != nil && older.Action != "import" && bytes.Equal(older.NewConfig, row.OldConfig)) {
		return found
	}
	found.Compared = true
	// Earlier versions also recorded a new clock, or the time of the read, as a change.
	all := h.Service.ConfigSvc.CompareDocuments(
		configuration.WithoutReadingNoise(row.OldConfig), configuration.WithoutReadingNoise(row.NewConfig))
	if len(all) > 0 && device != nil {
		found.Settings = h.changedSettings(row.OldConfig, row.NewConfig, device, true)
	}
	if found.Settings != nil {
		// What the typed configuration has no section for is in its raw part.
		_, raw, err := h.typedReadings(row.OldConfig, row.NewConfig, device, true)
		if err != nil {
			return found
		}
		all = h.Service.ConfigSvc.CompareDocuments(raw[0], raw[1])
	}
	for _, difference := range all {
		found.Own = append(found.Own, difference.Path)
	}
	slices.Sort(found.Own)
	return found
}

// readAt is the time a stored reading was made, as the reading itself holds it.
func readAt(reading json.RawMessage) string {
	var document struct {
		Metadata struct {
			ImportedAt string `json:"imported_at"`
		} `json:"_metadata"`
	}
	if err := json.Unmarshal(reading, &document); err != nil {
		return ""
	}
	return document.Metadata.ImportedAt
}

// typedReadings puts two readings in their typed form: the settings, with lists as keyAsObjects writes
// them, and apart from them the raw part, which holds what the form has no section for.
func (h *Handler) typedReadings(before, after json.RawMessage, device *database.Device, byID bool) (
	settings, raw [2]json.RawMessage, err error) {
	for i, reading := range []json.RawMessage{before, after} {
		typed, _, err := h.convertToTypedConfig(configuration.WithoutReadingNoise(reading), device)
		if err != nil {
			return settings, raw, err
		}
		raw[i], typed.Raw = typed.Raw, nil
		if settings[i], err = listsAsObjects(typed, byID); err != nil {
			return settings, raw, err
		}
	}
	return settings, raw, nil
}

// changedSettings compares two readings in their typed form, without the raw part. It gives nil
// where one of them cannot be converted or nothing differs.
func (h *Handler) changedSettings(before, after json.RawMessage, device *database.Device, byID bool) json.RawMessage {
	documents, _, err := h.typedReadings(before, after, device, byID)
	if err != nil {
		h.logger.WithFields(map[string]any{"device_id": device.ID, "error": err.Error()}).
			Warn("Failed to convert a reading to compare it")
		return nil
	}
	differences := h.Service.ConfigSvc.CompareDocuments(documents[0], documents[1])
	if len(differences) == 0 {
		return nil
	}
	slices.SortFunc(differences, func(a, b configuration.ConfigDifference) int { return strings.Compare(a.Path, b.Path) })
	out, err := json.Marshal(differences)
	if err != nil {
		return nil
	}
	// The values are compared as they are and masked here, so a changed secret is listed.
	return maskChanges(out)
}

// listsAsObjects writes a configuration with every list as an object, so that a difference names the
// one value in a list that changed and not the whole list. An item is keyed by its position, or, where
// byID is set and it has one, by its id: a caller without the reading can then still name it.
func listsAsObjects(typed *configuration.TypedConfiguration, byID bool) (json.RawMessage, error) {
	encoded, err := typed.ToJSON()
	if err != nil {
		return nil, err
	}
	var document any
	if err := json.Unmarshal(encoded, &document); err != nil {
		return nil, err
	}
	var index func(any) any
	index = func(value any) any {
		switch v := value.(type) {
		case []any:
			object := make(map[string]any, len(v))
			for i, item := range v {
				key := strconv.Itoa(i)
				if fields, ok := item.(map[string]any); ok && byID {
					if id, ok := fields["id"].(float64); ok {
						key = strconv.Itoa(int(id))
					}
				}
				object[key] = index(item)
			}
			return object
		case map[string]any:
			for key, item := range v {
				v[key] = index(item)
			}
		}
		return value
	}
	return json.Marshal(index(document))
}
