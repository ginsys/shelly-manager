package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/ginsys/shelly-manager/internal/database"
)

// DiscoverHandler handles POST /api/v1/discover: it starts a search for devices in the background,
// unless one already runs. username and password are the login to try on devices that ask for one.
// The password is not logged, not answered and not stored with the search.
func (h *Handler) DiscoverHandler(w http.ResponseWriter, r *http.Request) {
	type request struct {
		Network  string `json:"network"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	var req request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		// Continue with defaults if decode fails
		req = request{}
	}
	network := req.Network
	if network == "" {
		network = "auto"
	}

	// The search goes on after the answer and writes what it finds, so it holds the gate itself. The
	// gate comes first: the networks to search can be in the database.
	leave, ok := h.gate.Enter()
	if !ok {
		h.writeBusyPutBack(w, r)
		return
	}
	if network == "auto" {
		if _, err := h.Service.Networks(); err != nil {
			leave()
			h.writeSettingsReadError(w, r, err)
			return
		}
	}
	// The discovery answers nobody, so what it would refuse is refused here.
	if _, err := h.Service.DiscoveryNetworks(network); err != nil {
		leave()
		h.responseWriter().WriteValidationError(w, r, err.Error())
		return
	}
	search, err := h.Service.StartDeviceSearch(network, req.Username, req.Password)
	if search == nil {
		leave()
	}
	if err != nil {
		h.writeSettingsReadError(w, r, err)
		return
	}
	message := "Device discovery has been initiated in background"
	if search == nil {
		message = "A search for devices is already running. This request started nothing."
		running, err := h.Service.LastDeviceSearch()
		if err != nil {
			h.responseWriter().WriteInternalError(w, r, err)
			return
		}
		if running.Phase == database.SearchChecking {
			message = "A check of the devices was running, so the search did not start."
		}
	} else {
		// It holds the gate until it ends, so a stop of the server waits for it.
		h.background.Add(1)
		go func() {
			defer h.background.Done()
			defer leave()
			h.logger.WithFields(map[string]any{"network": network, "component": "api"}).
				Info("Starting device discovery")
			last := search()
			h.logger.WithFields(map[string]any{
				"total_devices":    last.Found,
				"new_devices":      last.NewDevices,
				"configs_imported": last.ReadDone - len(last.Problems),
				"component":        "api",
			}).Info("Discovery processing completed")
		}()
	}

	h.responseWriter().WriteSuccess(w, r, map[string]interface{}{
		"status":          "discovery_started",
		"message":         message,
		"already_running": search == nil,
	})
}

// StartDueSearch starts the search that the server runs by itself, where one is due, in the
// background as DiscoverHandler does.
func (h *Handler) StartDueSearch() {
	leave, ok := h.gate.Enter()
	if !ok {
		return // a backup is being put back; the next look starts what is due
	}
	search, err := h.Service.StartDueSearch()
	if search == nil {
		leave()
	}
	if err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error(), "component": "api"}).
			Warn("The search by itself did not start")
		return
	}
	if search == nil {
		return
	}
	h.background.Add(1)
	go func() {
		defer h.background.Done()
		defer leave()
		search()
	}()
}

// CheckDevicesHandler handles POST /api/v1/devices/check: it starts a check of devices in the
// background, unless a check or a search already runs. A check reads each device and writes to none.
// checkedDevices says which devices the body asks for. GET /api/v1/discover says how far it is.
func (h *Handler) CheckDevicesHandler(w http.ResponseWriter, r *http.Request) {
	only, err := checkedDevices(http.MaxBytesReader(w, r.Body, maxBulkRequestBytes))
	if err != nil {
		h.responseWriter().WriteValidationError(w, r, err.Error())
		return
	}
	leave, ok := h.gate.Enter() // as DiscoverHandler holds it for its search
	if !ok {
		h.writeBusyPutBack(w, r)
		return
	}
	check, err := h.Service.StartDeviceCheck(only...)
	if check == nil {
		leave()
	}
	if err != nil {
		h.writeSettingsReadError(w, r, err)
		return
	}
	message := "The check of all devices has started"
	if only != nil {
		message = "The check of the named devices has started"
	}
	if check == nil {
		running, err := h.Service.LastDeviceSearch()
		if err != nil {
			h.responseWriter().WriteInternalError(w, r, err)
			return
		}
		message = "A search for devices was running, so the check did not start."
		if running.Phase == database.SearchChecking {
			message = "A check was already running."
		}
	} else {
		h.background.Add(1)
		go func() {
			defer h.background.Done()
			defer leave()
			last := check()
			h.logger.WithFields(map[string]any{
				"devices": last.Found, "not_read": len(last.Problems), "component": "api",
			}).Info("Check of devices completed")
		}()
	}

	h.responseWriter().WriteSuccess(w, r, map[string]interface{}{
		"message":         message,
		"already_running": check == nil,
	})
}

// checkedDevices reads which devices a check is asked for: nil, all of them, where there is no body
// or no device_ids. A list names them as the body of a bulk request does.
func checkedDevices(body io.Reader) ([]uint, error) {
	sent, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("invalid request body: %w", err)
	}
	if len(sent) == 0 {
		return nil, nil
	}
	// A body of "null" leaves req nil: it does not ask for all devices.
	var req *struct {
		DeviceIDs sentDeviceIDs `json:"device_ids"`
	}
	if err = decodeBulkJSON(bytes.NewReader(sent), &req); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errors.New("invalid request body: not an object")
	}
	if req.DeviceIDs == nil {
		return nil, nil
	}
	selection, err := bulkRequestBody{DeviceIDs: req.DeviceIDs}.selection()
	return selection.IDs, err
}

// sentDeviceIDs is a device_ids a request holds: nil where it holds none. The decoder calls
// UnmarshalJSON for every occurrence of the key, so no value is hidden by a later one.
type sentDeviceIDs []int64

func (ids *sentDeviceIDs) UnmarshalJSON(value []byte) error {
	if string(value) == "null" {
		return errors.New("device_ids must name at least one device")
	}
	return json.Unmarshal(value, (*[]int64)(ids))
}

// deviceSearchState is what GET /api/v1/discover answers.
type deviceSearchState struct {
	// Kind is "search" or "check", and absent before the first run.
	Kind               string                   `json:"kind,omitempty"`
	Status             string                   `json:"status"`
	Phase              string                   `json:"phase,omitempty"`
	StartedAt          *time.Time               `json:"started_at,omitempty"`
	AliveAt            *time.Time               `json:"alive_at,omitempty"`
	EndedAt            *time.Time               `json:"ended_at,omitempty"`
	Networks           []string                 `json:"networks"`
	ConfiguredNetworks []string                 `json:"configured_networks"`
	Found              int                      `json:"found"`
	New                int                      `json:"new"`
	Read               int                      `json:"read"`
	TimedOut           bool                     `json:"timed_out"`
	Problems           []database.SearchProblem `json:"problems"`
	// BaseLoginTemplate names the base template whose login a search tries, and is absent without one.
	BaseLoginTemplate string `json:"base_login_template,omitempty"`
	// BaseTemplateUnreadable says that the base template cannot be read, so that no search starts.
	BaseTemplateUnreadable bool `json:"base_template_unreadable,omitempty"`
	// Automatic is the switch of the search that the server starts by itself, and is absent where
	// discovery.automatic is false.
	Automatic *bool `json:"automatic,omitempty"`
	// LastSearchAt is the end of the last search that finished, LastChange what a search last added or
	// found at a new address, and LastCheck the last finished check of all devices, which a check of
	// some devices leaves as it was.
	LastSearchAt *time.Time  `json:"last_search_at,omitempty"`
	LastChange   *lastChange `json:"last_change,omitempty"`
	LastCheck    *lastCheck  `json:"last_check,omitempty"`
	// SomeDevices says that the run that is done checked some devices and not all of them.
	SomeDevices bool `json:"some_devices,omitempty"`
}

type lastChange struct {
	At    time.Time              `json:"at"`
	New   []string               `json:"new"`
	Moved []database.MovedDevice `json:"moved"`
}

type lastCheck struct {
	EndedAt  time.Time `json:"ended_at"`
	Found    int       `json:"found"`
	Problems int       `json:"problems"`
}

// SetSearchByItself handles PUT /api/v1/discover/automatic: the switch of the search that the server
// starts by itself, for every server on the database.
func (h *Handler) SetSearchByItself(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Enabled == nil {
		h.responseWriter().WriteValidationError(w, r, `Send {"enabled": true} or {"enabled": false}.`)
		return
	}
	if !h.Service.Config.Discovery.Automatic {
		h.responseWriter().WriteValidationError(w, r,
			"This server does not search by itself: the setting discovery.automatic is false.")
		return
	}
	if err := database.SetSearchByItself(h.Service.DB.GetDB(), *req.Enabled); err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, map[string]any{"enabled": *req.Enabled})
}

// GetDeviceSearch handles GET /api/v1/discover: the last search for devices, of any server on the
// database.
func (h *Handler) GetDeviceSearch(w http.ResponseWriter, r *http.Request) {
	search, check, err := database.LastRunAndCheck(h.Service.DB.GetDB())
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	now, err := database.DatabaseTime(h.Service.DB.GetDB())
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	at := func(millis int64) *time.Time {
		if millis == 0 {
			return nil
		}
		t := time.UnixMilli(millis).UTC()
		return &t
	}
	networks, err := h.Service.Networks()
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	state := deviceSearchState{
		Status:             search.Status(now),
		Networks:           append([]string{}, search.Networks...),
		ConfiguredNetworks: append([]string{}, networks...),
		Found:              search.Found,
		New:                search.NewDevices,
		Read:               search.ReadDone,
		TimedOut:           search.TimedOut,
		Problems:           append([]database.SearchProblem{}, search.Problems...),
	}
	if state.BaseLoginTemplate, err = h.Service.BaseLoginTemplate(); err != nil {
		state.BaseTemplateUnreadable = true
	}
	// When a check read each device is for the list, which says it per device.
	for i := range state.Problems {
		state.Problems[i].At = 0
	}
	if state.Status != database.SearchNever {
		state.Kind = "search"
		if search.Phase == database.SearchChecking {
			state.Kind = "check"
		}
		state.StartedAt, state.AliveAt, state.EndedAt = at(search.StartedAt), at(search.AliveAt), at(search.EndedAt)
	}
	if state.Status == database.SearchRunning {
		state.Phase = search.Phase
	}
	schedule, err := database.SearchScheduleState(h.Service.DB.GetDB())
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	if h.Service.Config.Discovery.Automatic {
		state.Automatic = &schedule.Enabled
	}
	state.LastSearchAt = at(schedule.LastSearchAt)
	if changed := at(schedule.ChangedAt); changed != nil {
		state.LastChange = &lastChange{
			At: *changed, New: append([]string{}, schedule.NewNames...),
			Moved: append([]database.MovedDevice{}, schedule.Moved...),
		}
	}
	if ended := at(check.EndedAt); ended != nil {
		state.LastCheck = &lastCheck{EndedAt: *ended, Found: check.Found, Problems: check.ProblemsOfAll()}
	}
	// A check of all devices is kept as a whole, so its run is the kept one.
	state.SomeDevices = state.Kind == "check" && state.Status == database.SearchDone && check.RunID != search.RunID
	h.responseWriter().WriteSuccess(w, r, state)
}
