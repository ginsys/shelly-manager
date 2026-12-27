package api

import (
	"bytes"
	"encoding/json"
	"strconv"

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
		answer.Settings = h.changedSettings(row.OldConfig, config.Config, device)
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
	// ChangedSettings is what a read found changed, as changedSettings gives it. It is left out on the
	// rows of other actions and where there is no setting to name.
	ChangedSettings json.RawMessage `json:"changed_settings,omitempty"`
}

// historyEntries masks the rows of one device and names what each read found changed. The stored rows
// are compared as they are, so a changed secret is listed.
func (h *Handler) historyEntries(deviceID uint, rows []configuration.ConfigHistory) []historyEntry {
	device, err := h.Service.DB.GetDevice(deviceID)
	if err != nil {
		h.logger.WithFields(map[string]any{"device_id": deviceID, "error": err.Error()}).
			Warn("Failed to read the device, so its history names no changed settings")
	}
	masked := maskConfigHistory(rows)
	entries := make([]historyEntry, len(rows))
	for i, row := range rows {
		entries[i].ConfigHistory = masked[i]
		// Only a read that was compared with the read before it has recorded changes.
		if device != nil && row.Action == "import" && len(row.Changes) > 0 && string(row.Changes) != "null" {
			entries[i].ChangedSettings = h.changedSettings(row.OldConfig, row.NewConfig, device)
		}
	}
	return entries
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

// changedSettings compares two readings in their typed form, without the raw part. It gives nil
// where one of them cannot be converted or nothing differs.
func (h *Handler) changedSettings(before, after json.RawMessage, device *database.Device) json.RawMessage {
	var documents [2]json.RawMessage
	for i, reading := range []json.RawMessage{before, after} {
		typed, _, err := h.convertToTypedConfig(configuration.WithoutReadingNoise(reading), device)
		if err != nil {
			h.logger.WithFields(map[string]any{"device_id": device.ID, "error": err.Error()}).
				Warn("Failed to convert a reading to compare it")
			return nil
		}
		typed.Raw = nil
		if documents[i], err = listsByIndex(typed); err != nil {
			return nil
		}
	}
	differences := h.Service.ConfigSvc.CompareDocuments(documents[0], documents[1])
	if len(differences) == 0 {
		return nil
	}
	out, err := json.Marshal(differences)
	if err != nil {
		return nil
	}
	// The values are compared as they are and masked here, so a changed secret is listed.
	return maskChanges(out)
}

// listsByIndex writes a configuration with every list as an object keyed by position, so that a
// difference names the one value in a list that changed and not the whole list.
func listsByIndex(typed *configuration.TypedConfiguration) (json.RawMessage, error) {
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
				object[strconv.Itoa(i)] = index(item)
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
