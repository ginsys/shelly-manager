package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// differingDevice is one device of the answer of GetDeviceDifferences.
type differingDevice struct {
	ID         uint                           `json:"id"`
	Name       string                         `json:"name"`
	Kind       string                         `json:"kind"`
	ReadAt     *time.Time                     `json:"read_at"`
	BeforeSend bool                           `json:"before_send,omitempty"`
	Reason     string                         `json:"reason,omitempty"`
	Differs    int                            `json:"differs"`
	Lines      []configuration.ComparisonLine `json:"lines"`
	// NotSent names what a send to the device leaves out.
	NotSent *configuration.NotSent `json:"not_sent,omitempty"`
	// Schema is the key of the settings schema of this device in the schemas of the answer.
	Schema string `json:"schema"`
	// Gone says, of a device of a drift run, that no record stands for it now.
	Gone bool `json:"gone,omitempty"`
}

// GetDeviceDifferences handles GET /api/v1/devices/differences: the settings that differ, for the
// drifted devices and those that wait for a send, from the stored readings. It contacts no device.
func (h *Handler) GetDeviceDifferences(w http.ResponseWriter, r *http.Request) {
	devices, err := h.DB.GetDevices()
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	found, notCompared, err := h.ConfigService.KeptDifferences(listedForComparison(devices))
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	byID := make(map[uint]*database.Device, len(devices))
	for i := range devices {
		byID[devices[i].ID] = &devices[i]
	}
	// One schema per model and generation: the page names the settings with no request per device.
	schemas := map[string]map[string]interface{}{}
	answer := make([]differingDevice, len(found))
	for i, d := range found {
		device := byID[d.ID]
		model, generation := schemaModel(device)
		key := fmt.Sprintf("%s/%d", model, generation)
		if _, ok := schemas[key]; !ok {
			schemas[key] = configuration.GetDeviceConfigurationSchemaFor(model, generation)
		}
		answer[i] = differingDevice{
			ID: d.ID, Name: device.Name, Kind: d.Kind, ReadAt: d.ReadAt, BeforeSend: d.BeforeSend,
			Reason: d.Reason, Differs: d.Differs, Lines: d.Lines, NotSent: d.NotSent, Schema: key,
		}
	}
	h.responseWriter().WriteSuccess(w, r, map[string]any{
		"devices": answer, "schemas": schemas, "not_compared": notCompared,
	})
}
