package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/service"
)

// GetDeviceFirmware handles GET /api/v1/devices/{id}/firmware. With check=true the device is asked
// to look for newer firmware.
func (h *Handler) GetDeviceFirmware(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}
	firmware, err := h.Service.ReadFirmware(r.Context(), uint(id), r.URL.Query().Get("check") == "true")
	if err != nil {
		h.writeFirmwareError(w, r, id, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, firmware)
}

// StartFirmwareUpdate handles POST /api/v1/devices/{id}/firmware/update. The body names the device by
// its MAC, the installed version and the offered one, as the caller agreed to them.
func (h *Handler) StartFirmwareUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}
	var req struct {
		MAC     string `json:"mac"`
		From    string `json:"from"`
		Version string `json:"version"`
		// FromList says that the version is the one of Shelly's list.
		FromList bool `json:"from_list"`
	}
	err = json.NewDecoder(r.Body).Decode(&req)
	if err != nil || req.MAC == "" || req.From == "" || req.Version == "" {
		h.responseWriter().WriteValidationError(w, r, "MAC, from and version are required")
		return
	}
	start := h.Service.StartFirmwareUpdate
	if req.FromList {
		start = h.Service.StartListFirmwareUpdate
	}
	if err := start(r.Context(), uint(id), req.MAC, req.From, req.Version); err != nil {
		h.writeFirmwareError(w, r, id, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, map[string]interface{}{"status": "sent", "device_id": id})
}

func (h *Handler) writeFirmwareError(w http.ResponseWriter, r *http.Request, id uint64, err error) {
	h.logger.WithFields(map[string]any{"device_id": id, "error": err.Error()}).Warn("Firmware request failed")
	var refusal string
	var changed *service.FirmwareChangedError
	switch {
	case errors.As(err, &changed):
		h.responseWriter().WriteError(w, r, http.StatusConflict, "FIRMWARE_CHANGED",
			"The device now has "+changed.Now.Version, changed.Now)
		return
	case errors.Is(err, service.ErrFirmwareLockLost), errors.Is(err, service.ErrFirmwareMoved):
		refusal = "Try again in a moment"
	case errors.Is(err, gorm.ErrRecordNotFound):
		h.responseWriter().WriteError(w, r, http.StatusNotFound, apiresp.ErrCodeNotFound, "Device not found", nil)
		return
	case errors.Is(err, service.ErrFirmwareOtherDevice):
		refusal = "This entry now belongs to another device. Press Check for update again."
	case errors.Is(err, service.ErrFirmwareOfferGone):
		refusal = "The device no longer offers that version"
	case errors.Is(err, service.ErrFirmwareListGone):
		refusal = "Shelly's list no longer has that version for this device. Press Check for update again."
	case errors.Is(err, service.ErrFirmwareListUnread):
		refusal = "Shelly's list could not be read."
	case errors.Is(err, service.ErrFirmwareNoList):
		refusal = "Shelly's list is only for first-generation devices."
	case errors.Is(err, service.ErrFirmwareUpdating):
		refusal = "The device is already updating"
	case errors.Is(err, configuration.ErrApplyInProgress):
		refusal = "Another send to this device is running"
	default:
		h.writeDeviceReadError(w, r, err)
		return
	}
	h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, refusal, nil)
}
