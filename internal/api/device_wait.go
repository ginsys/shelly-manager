package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/service"
)

// A device on a battery is awake only for a few seconds at a time. A wait (database.DeviceWait)
// asks such a device about once a second whether it is there, and reads it, or sends it its saved
// settings, at the first answer (ginsys/shelly-manager#1221).

const (
	deviceWaitLength = 3 * time.Hour
	// deviceWaitTry is how long one try may take: a device that is awake answers at once.
	deviceWaitTry = time.Second
	// deviceWaitShown is how long the page still says how a wait ended.
	deviceWaitShown = 24 * time.Hour
)

// deviceWaits is what one server knows of the waits it tries.
type deviceWaits struct {
	mu      sync.Mutex
	owner   string
	running map[uint]bool
	stopped bool
	// clock is the database's clock; nil but in tests.
	clock func(*gorm.DB) (time.Time, error)
}

func (h *Handler) waitNow() (time.Time, error) {
	if h.waits.clock != nil {
		return h.waits.clock(h.DB.GetDB())
	}
	return database.DatabaseTime(h.DB.GetDB())
}

// waitOwner is this server's name on the waits it holds.
func (h *Handler) waitOwner() string {
	h.waits.mu.Lock()
	defer h.waits.mu.Unlock()
	if h.waits.owner == "" {
		h.waits.owner = rand.Text()
	}
	return h.waits.owner
}

// LookForWaits starts a try for each open wait that none runs for. It asks no device itself, so a
// long send to one device keeps no other one waiting.
func (h *Handler) LookForWaits() {
	leave, ok := h.gate.Enter()
	if !ok {
		return
	}
	defer leave()
	waits, err := database.OpenDeviceWaits(h.DB.GetDB())
	if err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error(), "component": "wait"}).Warn("Could not look for waiting devices")
		return
	}
	h.waits.mu.Lock()
	defer h.waits.mu.Unlock()
	if h.waits.stopped {
		return
	}
	if h.waits.running == nil {
		h.waits.running = map[uint]bool{}
	}
	for _, wait := range waits {
		if h.waits.running[wait.DeviceID] {
			continue
		}
		h.waits.running[wait.DeviceID] = true
		h.background.Add(1)
		go func() {
			defer h.background.Done()
			defer func() {
				h.waits.mu.Lock()
				defer h.waits.mu.Unlock()
				delete(h.waits.running, wait.DeviceID)
			}()
			h.tryWait(wait.DeviceID)
		}()
	}
}

// StopWaits ends the tries of this server and gives up the waits that no job runs for, so that
// another server, or the next start, takes them at once. A running job keeps its claim.
func (h *Handler) StopWaits() {
	owner := h.waitOwner()
	h.waits.mu.Lock()
	defer h.waits.mu.Unlock()
	h.waits.stopped = true
	if err := database.ReleaseDeviceWaits(h.DB.GetDB(), owner); err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error(), "component": "wait"}).Warn("Could not release the waiting devices")
	}
}

// holdWait claims the wait, or holds it on where that is due, and reports whether this server holds
// it.
func (h *Handler) holdWait(wait *database.DeviceWait, now time.Time) bool {
	owner := h.waitOwner()
	h.waits.mu.Lock()
	defer h.waits.mu.Unlock()
	if h.waits.stopped {
		return false
	}
	// A try's claim that was written in the last 10 s needs no write.
	left := time.Duration(wait.HeldUntil-now.UnixMilli()) * time.Millisecond
	if wait.Owner == owner && left > database.DeviceWaitHold-10*time.Second && left <= database.DeviceWaitHold {
		return true
	}
	held, err := database.HoldDeviceWait(h.DB.GetDB(), wait, owner, now)
	h.logWaitError(wait, err)
	return held
}

func (h *Handler) logWaitError(wait *database.DeviceWait, err error) {
	if err != nil {
		h.logger.WithFields(map[string]any{"device_id": wait.DeviceID, "error": err.Error(), "component": "wait"}).
			Warn("Could not store the wait for a device")
	}
}

var errWaitGeneration = errors.New("the generation of this device is not known")

// askDevice asks the device at the stored address who it is: one request, no login, no retry.
func askDevice(ctx context.Context, device *database.Device) error {
	gen, err := service.ClientGeneration(device)
	if err != nil || gen < 1 || gen > 3 {
		return errWaitGeneration
	}
	return configuration.CheckAddressIdentity(ctx, gen, device.IP, device.MAC)
}

// noExchange reports that the HTTP exchange itself failed (timeout, refused, reset, cut off), so
// nothing says that a device is there.
func noExchange(err error) bool {
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, io.ErrUnexpectedEOF)
}

// tryWait asks the device of one wait once, and runs the job where it answers.
func (h *Handler) tryWait(id uint) {
	leave, ok := h.gate.Enter()
	if !ok {
		return
	}
	defer leave()
	// Read here, not taken from the list: an earlier try may have written it since.
	wait, err := database.GetDeviceWait(h.DB.GetDB(), id)
	if err != nil || wait == nil || wait.EndedAt > 0 {
		return
	}
	now, err := h.waitNow()
	if err != nil || !h.holdWait(wait, now) {
		return
	}
	if now.UnixMilli() >= wait.StopsAt {
		h.endWait(wait, database.WaitTimedOut, "", wait.Answer)
		return
	}
	device, err := h.DB.GetDevice(wait.DeviceID)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), deviceWaitTry)
	err = askDevice(ctx, device)
	cancel()
	switch {
	case err == nil:
		h.runWaitJob(wait)
	case noExchange(err):
	default:
		// Nothing is asked to do anything. A device's own words are not kept.
		message := "What answered at this address could not be checked"
		switch {
		case errors.Is(err, configuration.ErrDeviceIdentity): // ErrNoAddress too, in its own words
			message = err.Error()
		case errors.Is(err, errWaitGeneration):
			message = "The generation of this device is not known"
		}
		h.logger.WithFields(map[string]any{"device_id": wait.DeviceID, "reason": message, "component": "wait"}).
			Warn("Stopped waiting for a device: nothing was asked of it")
		h.endWait(wait, database.WaitNotAsked, message, "")
	}
}

// endWait ends an open wait that no job ran for.
func (h *Handler) endWait(wait *database.DeviceWait, reason, message, answer string) {
	now, err := h.waitNow()
	if err != nil {
		return
	}
	_, err = database.UpdateDeviceWait(h.DB.GetDB(), wait, h.waitOwner(),
		map[string]any{"ended_at": now.UnixMilli(), "reason": reason, "message": message, "answer": answer},
		"ended_at = 0")
	h.logWaitError(wait, err)
}

// runWaitJob sends and reads, or reads, with what the ordinary Send and Read use, and their locks
// and checks. A job that the device does not finish leaves the wait open.
func (h *Handler) runWaitJob(wait *database.DeviceWait) {
	owner := h.waitOwner()
	now, err := h.waitNow()
	if err != nil {
		return
	}
	// One write confirms that the wait is still this server's and open, says that a job runs, and
	// holds the wait for the job.
	started, err := database.UpdateDeviceWait(h.DB.GetDB(), wait, owner, map[string]any{
		"job_at": now.UnixMilli(), "woke_at": now.UnixMilli(),
		"held_until": now.Add(database.DeviceWaitJobHold).UnixMilli(),
	}, "ended_at = 0")
	h.logWaitError(wait, err)
	if !started {
		return
	}

	// A send pressed since the wait was read made it a new run, which that write does not find. An
	// ordinary send can have taken the send off meanwhile: the row read now says what this job does.
	row, err := database.GetDeviceWait(h.DB.GetDB(), wait.DeviceID)
	if err != nil {
		h.logWaitError(wait, err)
		// The job is over, and nothing else is written: a send pressed just now stays.
		_, err = database.UpdateDeviceWait(h.DB.GetDB(), wait, owner, map[string]any{"job_at": 0})
		h.logWaitError(wait, err)
		return
	}
	if row == nil || row.RunID != wait.RunID {
		return
	}
	wait.Send, wait.Answer = row.Send, row.Answer

	id := wait.DeviceID
	send, answer := wait.Send, wait.Answer
	// Where nothing is unsent there is no send, and no wait for the device's lock while it is awake.
	if send && h.giveUpSend(wait, owner) {
		send, answer = false, ""
	}
	if send {
		ctx, cancel := context.WithTimeout(context.Background(), configApplyBudget)
		result, err := h.Service.ApplyDesiredConfig(ctx, id, configuration.Refusing(h.stillToSend(*wait, owner)))
		cut := ctx.Err() != nil
		cancel()
		switch {
		case errors.Is(err, configuration.ErrApplyInProgress):
			h.waitGoesOn(wait, owner, "", false)
			return
		case errors.Is(err, errWaitTaken):
			return
		case errors.Is(err, errWaitStopped):
			h.waitGoesOn(wait, owner, "", false)
			return
		case errors.Is(err, errWaitChanged):
			h.jobDone(wait, owner, database.WaitNotAsked,
				"The device of this record changed since Send was pressed. Press Send again.", "")
			return
		case errors.Is(err, errWaitSent):
			// Sent while this job waited for the lock: the press is met, and what is left is a read.
			answer = ""
		default:
			answer = recordedAnswer(func(w http.ResponseWriter, r *http.Request) {
				h.answerApply(w, r, uint64(id), cut, result, err)
			})
			if err != nil || !result.ConfigApplied {
				// The device can hold what was sent although the record stays pending, as after a save
				// made during this send. That is stored before the device is asked anything more: a device
				// that sleeps now must not get the later save at its next wake.
				if err == nil && result.VerifyResult != nil && result.VerifyResult.Match {
					_, storeErr := database.UpdateDeviceWait(h.DB.GetDB(), wait, owner, map[string]any{"send": false})
					h.logWaitError(wait, storeErr)
				}
				if h.stillThere(id) {
					h.jobDone(wait, owner, outcomeReason(err), "", answer)
				} else {
					h.waitGoesOn(wait, owner, answer, true)
				}
				return
			}
		}
		// Stored at once: a server that dies during the read must not send what is saved later.
		_, err = database.UpdateDeviceWait(h.DB.GetDB(), wait, owner,
			map[string]any{"send": false, "answer": answer})
		h.logWaitError(wait, err)
	}
	if _, err := h.Service.ImportDeviceConfig(id); err != nil {
		switch {
		case !h.stillThere(id):
			h.waitGoesOn(wait, owner, "", true)
		case answer != "":
			h.jobDone(wait, owner, database.WaitDone, "Its settings were not read afterwards.", answer)
		default:
			h.jobDone(wait, owner, database.WaitFailed, "", recordedAnswer(func(w http.ResponseWriter, r *http.Request) {
				h.writeSettingsReadError(w, r, err)
			}))
		}
		return
	}
	h.jobDone(wait, owner, database.WaitDone, "", answer)
}

func outcomeReason(err error) string {
	if err != nil {
		return database.WaitFailed
	}
	return database.WaitDone
}

// giveUpSend takes the send off a wait where nothing saved is unsent (database.GiveUpSend), and
// reports whether it did.
func (h *Handler) giveUpSend(wait *database.DeviceWait, owner string) bool {
	done, err := database.GiveUpSend(h.DB.GetDB(), wait, owner)
	h.logWaitError(wait, err)
	if done {
		wait.Send = false
	}
	return done
}

// Why a job that waited for the apply lock sends nothing.
var (
	errWaitTaken   = errors.New("another server holds this wait")
	errWaitStopped = errors.New("the wait was stopped before anything was written")
	errWaitSent    = errors.New("nothing saved is unsent")
	errWaitChanged = errors.New("the record means another device than the send was pressed for")
)

// stillToSend is asked under the apply lock: while a job waited for it, another server may have
// taken the wait, a person may have stopped it, or the settings may have been sent. And the send goes
// only to the device that it was pressed for: the MAC of the record the send takes, which the device
// has to answer with before anything is written.
func (h *Handler) stillToSend(wait database.DeviceWait, owner string) func(*configuration.ServiceDevice) error {
	return func(stored *configuration.ServiceDevice) error {
		row, err := database.GetDeviceWait(h.DB.GetDB(), wait.DeviceID)
		switch {
		case err != nil:
			return err
		case row == nil || row.RunID != wait.RunID || row.Owner != owner:
			return errWaitTaken
		case row.EndedAt > 0:
			return errWaitStopped
		// The job's own send is done, or nothing saved is unsent.
		case !row.Send || stored.ConfigApplied:
			return errWaitSent
		case !row.SendGoesTo(stored.MAC):
			return errWaitChanged
		}
		return nil
	}
}

// stillThere asks a device whose job did not finish once more: one that says nothing is asleep
// again.
func (h *Handler) stillThere(id uint) bool {
	device, err := h.DB.GetDevice(id)
	if err != nil {
		return false
	}
	return !noExchange(askDevice(context.Background(), device))
}

// jobDone ends the wait with what came of its job, also one that was stopped while the job ran. A
// send pressed while the job ran made a new wait, which this does not touch.
func (h *Handler) jobDone(wait *database.DeviceWait, owner, reason, message, answer string) {
	now, err := h.waitNow()
	if err != nil {
		return
	}
	_, err = database.UpdateDeviceWait(h.DB.GetDB(), wait, owner,
		map[string]any{"job_at": 0, "ended_at": now.UnixMilli(), "reason": reason, "message": message, "answer": answer})
	h.logWaitError(wait, err)
}

// waitGoesOn leaves the wait open after a job that the device did not finish. cut says that the
// device stopped answering; answer is what this job has to say, "" for nothing new. It never writes
// the send: only a press sets it, and a send that the device confirmed takes it off.
func (h *Handler) waitGoesOn(wait *database.DeviceWait, owner, answer string, cut bool) {
	values := map[string]any{"job_at": 0}
	if answer != "" {
		values["answer"] = answer
	}
	if now, err := h.waitNow(); err == nil && cut {
		values["cut_at"] = now.UnixMilli()
	}
	_, err := database.UpdateDeviceWait(h.DB.GetDB(), wait, owner, values)
	h.logWaitError(wait, err)
}

// answerRecorder keeps an answer that no client waits for.
type answerRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (a *answerRecorder) Header() http.Header         { return a.header }
func (a *answerRecorder) WriteHeader(status int)      { a.status = status }
func (a *answerRecorder) Write(b []byte) (int, error) { return a.body.Write(b) }

// recordedAnswer is what the ordinary route would have answered, as JSON with its status and body,
// so that the page says it in the words it has for that route.
func recordedAnswer(write func(http.ResponseWriter, *http.Request)) string {
	recorder := &answerRecorder{header: http.Header{}, status: http.StatusOK}
	request, err := http.NewRequest(http.MethodPost, "/", nil)
	if err != nil {
		return ""
	}
	write(recorder, request)
	answer, err := json.Marshal(waitAnswer{Status: recorder.status, Body: bytes.TrimSpace(recorder.body.Bytes())})
	if err != nil {
		return ""
	}
	return string(answer)
}

type waitAnswer struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// DeviceWaitView is a wait as the API answers it. The times are Unix milliseconds.
type DeviceWaitView struct {
	Send    bool            `json:"send"`
	Since   int64           `json:"since"`
	Until   int64           `json:"until"`
	Running bool            `json:"running"`
	WokeAt  int64           `json:"woke_at,omitempty"`
	CutAt   int64           `json:"cut_at,omitempty"`
	EndedAt int64           `json:"ended_at,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	Message string          `json:"message,omitempty"`
	Answer  json.RawMessage `json:"answer,omitempty"`
}

// deviceWaitView is nil where there is no wait to tell of.
func deviceWaitView(wait *database.DeviceWait, now time.Time) *DeviceWaitView {
	if wait == nil || (wait.EndedAt > 0 && now.UnixMilli()-wait.EndedAt > deviceWaitShown.Milliseconds()) {
		return nil
	}
	held := now.UnixMilli() <= wait.HeldUntil
	view := &DeviceWaitView{
		Send: wait.Send, Since: wait.StartedAt, Until: wait.StopsAt,
		Running: wait.JobAt > 0 && held,
		WokeAt:  wait.WokeAt, CutAt: wait.CutAt,
		EndedAt: wait.EndedAt, Reason: wait.Reason, Message: wait.Message,
	}
	// A server that died in its job: said before another one takes the wait.
	if wait.JobAt > 0 && !held {
		view.CutAt = wait.JobAt
	}
	if wait.Answer != "" {
		view.Answer = json.RawMessage(wait.Answer)
	}
	return view
}

// waitDevice gives the device that a wait route names, and answers where there is none.
func (h *Handler) waitDevice(w http.ResponseWriter, r *http.Request) (uint, bool) {
	rw := h.responseWriter()
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return 0, false
	}
	if _, err = h.DB.GetDevice(uint(id)); err != nil {
		rw.WriteNotFoundError(w, r, "Device")
		return 0, false
	}
	return uint(id), true
}

func (h *Handler) writeDeviceWait(w http.ResponseWriter, r *http.Request, id uint) {
	now, err := h.waitNow()
	var wait *database.DeviceWait
	if err == nil {
		wait, err = database.GetDeviceWait(h.DB.GetDB(), id)
	}
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, map[string]any{"wait": deviceWaitView(wait, now)})
}

// GetDeviceWait handles GET /api/v1/devices/{id}/wait
func (h *Handler) GetDeviceWait(w http.ResponseWriter, r *http.Request) {
	if id, ok := h.waitDevice(w, r); ok {
		h.writeDeviceWait(w, r, id)
	}
}

// StartDeviceWait handles POST /api/v1/devices/{id}/wait with {"send": bool}
func (h *Handler) StartDeviceWait(w http.ResponseWriter, r *http.Request) {
	id, ok := h.waitDevice(w, r)
	if !ok {
		return
	}
	var body struct {
		Send bool `json:"send"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid request body", nil)
		return
	}
	now, err := h.waitNow()
	if err == nil {
		err = database.PressDeviceWait(h.DB.GetDB(), id, rand.Text(), body.Send, now, deviceWaitLength)
	}
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound): // deleted just now
		h.responseWriter().WriteNotFoundError(w, r, "Device")
		return
	case err != nil:
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	h.writeDeviceWait(w, r, id)
}

// StopDeviceWait handles DELETE /api/v1/devices/{id}/wait
func (h *Handler) StopDeviceWait(w http.ResponseWriter, r *http.Request) {
	id, ok := h.waitDevice(w, r)
	if !ok {
		return
	}
	now, err := h.waitNow()
	if err == nil {
		err = database.StopDeviceWait(h.DB.GetDB(), id, now)
	}
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	h.writeDeviceWait(w, r, id)
}
