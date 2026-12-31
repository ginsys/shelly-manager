package database

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
)

// A session sets up every new device an agent sees, one at a time (ginsys/shelly-manager#1121). Its rows are
// what both servers and a restarted one share. A row holds no password.
//
// Locking: the agent row first, then the task rows, then the session row (ProvisionerStore).

// The states of a device of a session.
const (
	SessionWaiting   = "waiting"
	SessionSettingUp = "setting_up"
	SessionDone      = "done"
	SessionFailed    = "failed"
	SessionNotKnown  = "not_known"
	SessionInList    = "in_list"
	// Of a session that asks before each device: asking waits for a person's press.
	SessionAsking  = "asking"
	SessionSkipped = "skipped"
	// SessionAllowed is a pressed device of such a session, and reads as waiting. A server from before the option
	// files what it scans as waiting, also in a session that asks, and never writes this one.
	SessionAllowed = "allowed"
)

const (
	// sessionIdleLimit ends a session in which nothing happened for this long: no new device, no setup that
	// ended, no press of a person on a device. A device that only waits does not keep it alive.
	sessionIdleLimit = 30 * time.Minute
	// How soon the agent of a session asks again, after a device and after a scan. A scan is two requests, and
	// an agent that may share its address with the web page stays well under the server's limit of an hour.
	sessionPollSeconds     = 5
	sessionScanPollSeconds = 15
	// maxScannedDevices bounds what one scan may add.
	maxScannedDevices = 64
	// maxTriedNames bounds the names one scan tries to add, refused ones included.
	maxTriedNames = 4 * maxScannedDevices
	alreadyInList = "Already in your list"
)

var (
	ErrSessionRunning = errors.New("a session is running already")
	ErrNoSession      = errors.New("no session is running")
	ErrSessionDevice  = errors.New("the device cannot be set up again from its state")
	// ErrSessionTask: pending, a task would run outside its session.
	ErrSessionTask      = errors.New("a task of a session is not set back to pending")
	ErrSessionNotAsking = errors.New("the device does not wait for a press")
)

// Template is the template of the session, whether it asks before each device or not.
func (s *ProvisioningSession) Template() uint { return max(s.TemplateID, s.AskTemplateID) }

// queued is the state of a device that the next poll may set up.
func (s *ProvisioningSession) queued() string {
	if s.AskTemplateID != 0 {
		return SessionAllowed
	}
	return SessionWaiting
}

// AllowSessionDevice lets the running session set up a device that waited for a press, or that was skipped.
func (s *ProvisionerStore) AllowSessionDevice(ctx context.Context, deviceID uint, now time.Time) error {
	return s.pressSessionDevice(ctx, deviceID, now, SessionAllowed, SessionAsking, SessionSkipped)
}

// SkipSessionDevice leaves a device of the running session that waits for a press alone.
func (s *ProvisionerStore) SkipSessionDevice(ctx context.Context, deviceID uint, now time.Time) error {
	return s.pressSessionDevice(ctx, deviceID, now, SessionSkipped, SessionAsking)
}

// pressSessionDevice is press on the running session, with nothing chosen for the device.
func (s *ProvisionerStore) pressSessionDevice(ctx context.Context, deviceID uint, now time.Time,
	to string, from ...string,
) error {
	return s.inRunningSession(ctx, now, func(tx *gorm.DB, session *ProvisioningSession, devices []ProvisioningSessionDevice) error {
		return press(tx, session, devices, deviceID, now, "", to, from...)
	})
}

// press moves a device of the running session from one of the states to another, with what was chosen for it.
// A press keeps the session going.
func press(tx *gorm.DB, session *ProvisioningSession, devices []ProvisioningSessionDevice, deviceID uint,
	now time.Time, chosen, to string, from ...string,
) error {
	for _, device := range devices {
		if device.ID != deviceID || !slices.Contains(from, device.State) {
			continue
		}
		device.State, device.Reason, device.Chosen = to, "", chosen
		session.LastActivityAt = now
		if err := tx.Save(session).Error; err != nil {
			return err
		}
		return tx.Save(&device).Error
	}
	return ErrSessionNotAsking
}

// SettleSessions brings the open rows of every session up to their tasks, and so ends a setup that nobody can
// end any more. A session that fails does not keep the others from it.
func (s *ProvisionerStore) SettleSessions(ctx context.Context, now time.Time) error {
	var open []uint
	// Also a session that holds typed values for a waiting device: it ends when it is due, though nobody reads it.
	if err := s.db.WithContext(ctx).Model(&ProvisioningSessionDevice{}).
		Where("state IN ? AND task_id <> ? OR state = ? AND choice <> ?",
			[]string{SessionSettingUp, SessionNotKnown}, "", SessionAllowed, "").
		Distinct().Pluck("session_id", &open).Error; err != nil {
		return err
	}
	var failed []error
	for _, id := range open {
		failed = append(failed, s.tx(ctx, func(tx *gorm.DB) error {
			_, _, err := settleSession(tx, id, now)
			return err
		}))
	}
	return errors.Join(failed...)
}

// ProvisioningSession is one session.
type ProvisioningSession struct {
	ID         uint `gorm:"primaryKey"`
	TemplateID uint
	// AskTemplateID is the template of a session that asks before each device, and 0 else. Such a session keeps
	// no TemplateID, so that a server from before the option ends it and sets nothing up.
	AskTemplateID uint
	TemplateName  string
	WiFiName      string
	LoginSet      bool
	AgentID       string `gorm:"size:191"`
	// Running is true while the session runs and NULL once it ended: the unique index keeps one.
	Running   *bool `gorm:"uniqueIndex"`
	StartedAt time.Time
	// LastActivityAt is when the last thing happened (see sessionIdleLimit).
	LastActivityAt time.Time
	EndedAt        *time.Time
	EndReason      string
	// ScanProblem is why the last scan failed, and WiFiMissed how many scans in a row did not list the Wi-Fi.
	ScanProblem string
	WiFiMissed  int
	// Reserve says that each new device gets an address reserved on the router (session_reserve.go).
	Reserve bool
}

// ProvisioningSessionDevice is one new device a session saw.
type ProvisioningSessionDevice struct {
	ID        uint   `gorm:"primaryKey"`
	SessionID uint   `gorm:"uniqueIndex:idx_session_network,priority:1"`
	Network   string `gorm:"size:32;uniqueIndex:idx_session_network,priority:2"`
	Model     string `gorm:"size:64"`
	MAC       string `gorm:"size:32"`
	State     string `gorm:"size:16"`
	Reason    string
	TaskID    string `gorm:"size:191;index"`
	// Again is set when a person asked to set up a device the list holds.
	Again bool
	// See session_join.go. JoinSince is in milliseconds and 0 on a row that does not wait; DeviceID is the
	// device of the list that the row is about.
	JoinSince int64
	Claim     string `gorm:"size:32"`
	ClaimedAt int64
	DeviceID  uint
	// Chosen is a SessionChoice, see session_choice.go. It can hold passwords and is in no answer.
	Chosen string `gorm:"column:choice;serializer:text" json:"-"`
	// See session_reserve.go. ReserveSince is in milliseconds on the database's clock.
	Reserve        string `gorm:"size:16"`
	ReserveAddress string `gorm:"size:64"`
	ReserveWhy     string
	ReserveSince   int64
}

// SessionTemplate is what a session takes from its template, read before the transaction that needs it.
// Refusal says why the template can no longer be used.
type SessionTemplate struct {
	// Session is the running session the template was read for.
	Session  uint
	ID       uint
	Name     string
	WiFi     string
	Password string
	Login    bool
	Refusal  string
	// The login of the template and when it was last changed, for the send to a device that joined.
	LoginUser     string
	LoginPassword string
	Changed       time.Time
	// Chosen is what the next queued device gets instead, where a person chose something for it.
	Chosen *ChosenDevice
}

// runningSessionID is the id of the running session, or 0.
func runningSessionID(db *gorm.DB) (uint, error) {
	var id uint
	err := db.Model(&ProvisioningSession{}).Where("running = ?", true).Select("id").Scan(&id).Error
	return id, err
}

// RunningSession returns the running session, or nil.
func (s *ProvisionerStore) RunningSession(ctx context.Context) (*ProvisioningSession, error) {
	var session ProvisioningSession
	found := s.db.WithContext(ctx).Where("running = ?", true).Limit(1).Find(&session)
	if found.Error != nil || found.RowsAffected == 0 {
		return nil, found.Error
	}
	return &session, nil
}

// StartSession starts a session with the template, or returns ErrSessionRunning.
func (s *ProvisionerStore) StartSession(ctx context.Context, t SessionTemplate, ask, reserve bool, now time.Time) error {
	return s.tx(ctx, func(tx *gorm.DB) error {
		id, err := runningSessionID(tx)
		if err != nil {
			return err
		}
		if id != 0 {
			// One that is over but not yet marked so does not stand in the way.
			session, _, settleErr := settleSession(tx, id, now)
			if settleErr != nil {
				return settleErr
			}
			if session.Running != nil {
				return ErrSessionRunning
			}
		}
		if reserve {
			servers, serversErr := runningServers(tx)
			if serversErr != nil {
				return serversErr
			}
			if slices.ContainsFunc(servers, func(server runningServer) bool { return server.Step < reservationStep }) {
				return ErrSessionOlderServerReserve
			}
		}
		running := true
		session := ProvisioningSession{
			TemplateID: t.ID, TemplateName: t.Name, WiFiName: t.WiFi, LoginSet: t.Login,
			Running: &running, StartedAt: now, LastActivityAt: now, Reserve: reserve,
		}
		if ask {
			session.TemplateID, session.AskTemplateID = 0, t.ID
		}
		err = tx.Create(&session).Error
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return ErrSessionRunning
		}
		return err
	})
}

// settleSession locks the session after the tasks of its open rows, brings those rows up to their tasks and ends
// a session in which nothing happened for sessionIdleLimit.
func settleSession(tx *gorm.DB, id uint, now time.Time) (ProvisioningSession, []ProvisioningSessionDevice, error) {
	var session ProvisioningSession
	var devices []ProvisioningSessionDevice
	var taskIDs []string
	if err := tx.Model(&ProvisioningSessionDevice{}).Where("session_id = ? AND state IN ? AND task_id <> ?", id,
		[]string{SessionSettingUp, SessionNotKnown}, "").Pluck("task_id", &taskIDs).Error; err != nil {
		return session, nil, err
	}
	var tasks []ProvisioningTask
	if len(taskIDs) > 0 {
		if err := tx.Clauses(forUpdate()).Where("task_id IN ?", taskIDs).Find(&tasks).Error; err != nil {
			return session, nil, err
		}
	}
	// No run is longer than named.RunLimit, so a task under way that did not change for twice that has nobody left
	// to end it, whether its session still runs or not. A result that arrives late replaces this end.
	var stale, silent []string // silent: not heard of for longer than a row may wait
	for _, task := range tasks {
		if !ended(task.Status) && now.Sub(task.UpdatedAt) >= 2*named.RunLimit {
			stale = append(stale, task.TaskID)
			if now.Sub(task.UpdatedAt) >= SessionJoinExpiry {
				silent = append(silent, task.TaskID)
			}
		}
	}
	if len(stale) > 0 {
		if err := endNamedTasks(tx, now, "task_id IN ?", stale); err != nil {
			return session, nil, err
		}
		tasks = nil
		if err := tx.Clauses(forUpdate()).Where("task_id IN ?", taskIDs).Find(&tasks).Error; err != nil {
			return session, nil, err
		}
	}
	if err := tx.Clauses(forUpdate()).First(&session, id).Error; err != nil {
		return session, nil, err
	}
	if err := tx.Clauses(forUpdate()).Where("session_id = ?", id).Order("id").Find(&devices).Error; err != nil {
		return session, nil, err
	}
	// In a session that asks, a waiting row is one that nobody pressed (see SessionAllowed).
	for i := range devices {
		if session.AskTemplateID == 0 || devices[i].State != SessionWaiting {
			continue
		}
		devices[i].State = SessionAsking
		if err := tx.Save(&devices[i]).Error; err != nil {
			return session, nil, err
		}
	}
	// A server from before sessions removes finished tasks without reading the session.
	for i := range devices {
		d := &devices[i]
		if d.State != SessionSettingUp || !slices.Contains(taskIDs, d.TaskID) ||
			slices.ContainsFunc(tasks, func(task ProvisioningTask) bool { return task.TaskID == d.TaskID }) {
			continue
		}
		d.State, d.Reason = SessionNotKnown, named.NotKnownMessage
		d.removeChoice()
		if err := tx.Save(d).Error; err != nil {
			return session, nil, err
		}
	}
	// When the last setup ended. One that ended after the session was due to end does not bring it back: an
	// agent that returns hours later finds it over. What the time rule just ended is no activity.
	last := session.LastActivityAt
	slices.SortFunc(tasks, func(a, b ProvisioningTask) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	for _, task := range tasks {
		for i := range devices {
			if task.TaskID != devices[i].TaskID || !devices[i].takeOutcome(task) {
				continue
			}
			// As after the server was off: it is looked for only when a person asks.
			if slices.Contains(silent, task.TaskID) && devices[i].JoinSince > 0 {
				devices[i].State, devices[i].JoinSince = SessionNotSeen, 0
				devices[i].removeChoice()
			}
			// Nor does a device that a later setup stands for start to wait (see endOlderSetups).
			waits := devices[i].JoinSince > 0 && devices[i].State != SessionFailed
			if waits {
				later, err := laterSetup(tx, devices[i])
				if err != nil {
					return session, nil, err
				}
				if later {
					devices[i].State, devices[i].Reason, devices[i].JoinSince = SessionPartly, supersededReason, 0
					devices[i].Chosen, waits = "", false
				}
			}
			if err := tx.Save(&devices[i]).Error; err != nil {
				return session, nil, err
			}
			if waits {
				if err := endOlderSetups(tx, devices[i]); err != nil {
					return session, nil, err
				}
			}
			if !slices.Contains(stale, task.TaskID) && task.UpdatedAt.After(last) &&
				task.UpdatedAt.Sub(last) < sessionIdleLimit {
				last = task.UpdatedAt
			}
		}
	}
	if session.Running != nil && last.After(session.LastActivityAt) {
		session.LastActivityAt = last
		if err := tx.Save(&session).Error; err != nil {
			return session, nil, err
		}
	}
	if session.Running != nil && now.Sub(session.LastActivityAt) >= sessionIdleLimit {
		// The time it was over, not the time somebody looked.
		over := session.LastActivityAt.Add(sessionIdleLimit)
		if err := endSession(tx, &session, "Nothing to set up for 30 minutes", over); err != nil {
			return session, nil, err
		}
	}
	return session, devices, nil
}

// takeOutcome gives an open row the end of its task, and says whether that is news: the row changed, or an agent
// reported that it does not know, which reads like an end the server made. A row whose end nobody saw still takes
// a result that arrives late.
func (d *ProvisioningSessionDevice) takeOutcome(task ProvisioningTask) bool {
	if d.State != SessionSettingUp && d.State != SessionNotKnown {
		return false
	}
	was := *d
	switch task.Status {
	case "completed":
		d.State, d.Reason = SessionDone, ""
	case "failed":
		if result, _ := task.Config["_result"].(map[string]interface{}); result["not_known"] == true {
			d.State, d.Reason = SessionNotKnown, named.NotKnownMessage
		} else {
			reason, _ := task.Config["_error"].(string)
			d.State, d.Reason = SessionFailed, reason
		}
	}
	// The device may be on the network now. The agent says what a device is before it writes to it, so a row
	// without a hardware address got nothing.
	if d.JoinSince == 0 && d.MAC != "" && (d.State == SessionDone || d.State == SessionNotKnown) {
		d.JoinSince = task.UpdatedAt.UnixMilli()
	}
	// A row that leads to no send needs nothing of what was chosen.
	if d.State == SessionFailed || d.State != SessionSettingUp && d.JoinSince == 0 {
		d.removeChoice()
	}
	// Only an agent's report has an error: an end the server makes has none.
	_, reported := task.Config["_error"]
	return *d != was || reported && d.State == SessionNotKnown
}

func endSession(tx *gorm.DB, session *ProvisioningSession, reason string, now time.Time) error {
	// What was chosen for a device that no setup took is dropped with the session.
	if err := tx.Model(&ProvisioningSessionDevice{}).Where("session_id = ? AND state = ?", session.ID, SessionAllowed).
		Update("choice", "").Error; err != nil {
		return err
	}
	session.Running, session.EndedAt, session.EndReason = nil, &now, reason
	return tx.Save(session).Error
}

// sessionWork is what a poll of agent gets from the running session: one device to set up, a scan to make, or
// nothing. The caller holds the agent's row.
func sessionWork(tx *gorm.DB, agentID string, t SessionTemplate, now time.Time) (*ProvisioningTask, *named.SessionWork, error) {
	id, err := runningSessionID(tx)
	if err != nil || id == 0 {
		return nil, nil, err
	}
	// Another agent's row, where it holds the session, is locked before the tasks and the session: its own poll
	// takes them in that order. A locking read also gives, on MySQL, when it was last seen as of now.
	var heldBy string
	if err = tx.Model(&ProvisioningSession{}).Where("id = ?", id).Select("agent_id").Scan(&heldBy).Error; err != nil {
		return nil, nil, err
	}
	var holder ProvisionerAgent
	if heldBy != "" && heldBy != agentID {
		if err = tx.Clauses(forUpdate()).Where("agent_id = ?", heldBy).Limit(1).Find(&holder).Error; err != nil {
			return nil, nil, err
		}
	}
	session, devices, err := settleSession(tx, id, now)
	// Another session may have started since the handler read the template.
	if err != nil || session.Running == nil || session.ID != t.Session {
		return nil, nil, err
	}
	if t.Refusal != "" {
		return nil, nil, endSession(tx, &session, t.Refusal, now)
	}
	// The session shows the template as it is now, which is what a setup takes.
	if session.TemplateName != t.Name || session.WiFiName != t.WiFi || session.LoginSet != t.Login {
		session.TemplateName, session.WiFiName, session.LoginSet, session.WiFiMissed = t.Name, t.WiFi, t.Login, 0
		if err := tx.Save(&session).Error; err != nil {
			return nil, nil, err
		}
	}
	if session.AgentID != agentID {
		// The first agent that asks holds the session. Another takes over only when that one is silent for
		// twice the longest setup, and cannot say how the device in work ended, or can no longer run a session.
		// Where the holder changed while this poll waited, the next one judges it.
		if session.AgentID != heldBy || (holder.AgentID != "" && now.Sub(holder.LastSeen) < 2*named.RunLimit &&
			slices.Contains(holder.Capabilities, named.CapabilitySession) &&
			slices.Contains(holder.Capabilities, named.CapabilityReportsDevice)) {
			return nil, nil, nil
		}
		var left []string
		for i := range devices {
			if devices[i].State != SessionSettingUp {
				continue
			}
			left = append(left, devices[i].TaskID)
			devices[i].State, devices[i].Reason = SessionNotKnown, named.NotKnownMessage
			// With a hardware address it may have been written to, and is searched for.
			if devices[i].MAC == "" {
				devices[i].removeChoice()
			}
			if err := tx.Save(&devices[i]).Error; err != nil {
				return nil, nil, err
			}
		}
		// The silent one may be alive after all: with its task ended it is refused before it writes.
		if err := endNamedTasks(tx, now, "task_id IN ?", left); err != nil {
			return nil, nil, err
		}
		// What the former holder's scans said does not describe this agent's card.
		session.AgentID, session.ScanProblem, session.WiFiMissed = agentID, "", 0
		if err := tx.Save(&session).Error; err != nil {
			return nil, nil, err
		}
	}
	for i := range devices {
		if devices[i].State != session.queued() {
			continue
		}
		wifi, password := t.WiFi, t.Password
		if devices[i].Chosen != "" {
			chosen := t.Chosen
			// Not read, or pressed again since: the next poll reads it.
			if chosen == nil || chosen.Read != devices[i].Chosen {
				break
			}
			if chosen.Refusal != "" {
				devices[i].State, devices[i].Reason = SessionAsking, chosen.Refusal
				devices[i].removeChoice()
				if err := tx.Save(&devices[i]).Error; err != nil {
					return nil, nil, err
				}
				break
			}
			wifi, password = chosen.WiFi, chosen.Password
			if err := devices[i].keepNetwork(wifi); err != nil {
				return nil, nil, err
			}
		}
		task := &ProvisioningTask{
			TaskID: fmt.Sprintf("task_%d", time.Now().UnixNano()), Type: named.TaskType, TargetSSID: wifi,
			Config: map[string]interface{}{named.DeviceSSIDKey: devices[i].Network, "password": password},
			Status: "assigned", AgentID: agentID, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(task).Error; err != nil {
			return nil, nil, err
		}
		devices[i].State, devices[i].TaskID = SessionSettingUp, task.TaskID
		return task, &named.SessionWork{PollAfterSeconds: sessionPollSeconds}, tx.Save(&devices[i]).Error
	}
	return nil, &named.SessionWork{Scan: true, WiFi: t.WiFi, PollAfterSeconds: sessionScanPollSeconds}, nil
}

// takeSessionReport keeps what a device of a session says it is. A device the list holds is not written to: its
// task, which the caller holds and saves, ends here.
func takeSessionReport(tx *gorm.DB, task *ProvisioningTask, said map[string]interface{}, now time.Time) error {
	var row ProvisioningSessionDevice
	found := tx.Where("task_id = ?", task.TaskID).Limit(1).Find(&row)
	if found.Error != nil || found.RowsAffected == 0 {
		return found.Error
	}
	var session ProvisioningSession
	if err := tx.Clauses(forUpdate()).First(&session, row.SessionID).Error; err != nil {
		return err
	}
	if err := tx.Clauses(forUpdate()).First(&row, row.ID).Error; err != nil {
		return err
	}
	if row.State != SessionSettingUp {
		return nil
	}
	mac, _ := said["mac"].(string)
	// A person's press was for the device that was there then, not for another one under its network name. So
	// is an address that was reserved, or still is being.
	same := strings.EqualFold(mac, row.MAC)
	asked := row.Again && same
	if !same {
		row.forgetReservation()
	}
	row.MAC = mac
	if model, _ := said["model"].(string); model != "" {
		row.Model = model
	}
	if !asked {
		switch err := FirstDeviceByMAC(tx, &Device{}, mac); {
		case err == nil:
			row.State, row.Reason = SessionInList, alreadyInList
			row.removeChoice()
			task.Status, task.Config["_error"] = "failed", alreadyInList
			// The setup of this device ends here. As in settleSession, a late one does not revive the session.
			if session.Running != nil && now.Sub(session.LastActivityAt) < sessionIdleLimit {
				session.LastActivityAt = now
				if saveErr := tx.Save(&session).Error; saveErr != nil {
					return saveErr
				}
			}
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		}
	}
	return tx.Save(&row).Error
}

// ReportScan records what a scan saw for the session the agent holds. A report of any other agent changes
// nothing but the time it was last seen. It needs the agent's own token.
func (s *ProvisionerStore) ReportScan(ctx context.Context, actor ProvisionerActor, agentID string, report named.ScanReport, now time.Time) ([]error, error) {
	var skipped []error
	err := s.tx(ctx, func(tx *gorm.DB) error {
		skipped = nil
		agent, err := s.lockAgent(tx, actor, agentID)
		switch {
		case err != nil:
			return err
		case agent == nil:
			return ErrAgentNotFound
		case !holdsToken(actor.TokenHash, agent.TokenHash):
			return ErrForbidden
		}
		if seenErr := tx.Model(agent).Update("last_seen", now).Error; seenErr != nil {
			return seenErr
		}
		id, err := runningSessionID(tx)
		if err != nil || id == 0 {
			return err
		}
		session, devices, err := settleSession(tx, id, now)
		if err != nil || session.Running == nil || session.AgentID != agentID {
			return err
		}
		if report.Failure != "" {
			session.ScanProblem, session.WiFiMissed = truncate(report.Failure, MaxTaskErrorLen), 0
			return tx.Save(&session).Error
		}
		session.ScanProblem = ""
		session.WiFiMissed++
		if report.WiFiSeen {
			session.WiFiMissed = 0
		}
		known := map[string]bool{}
		for _, device := range devices {
			known[strings.ToLower(device.Network)] = true
		}
		added, tried := 0, 0
		state := SessionWaiting
		if session.AskTemplateID != 0 {
			state = SessionAsking
		}
		for _, seen := range report.Devices {
			if added == maxScannedDevices || tried == maxTriedNames {
				break
			}
			if seen.Network == "" || len(seen.Network) > 32 || known[strings.ToLower(seen.Network)] {
				continue
			}
			known[strings.ToLower(seen.Network)] = true
			tried++
			// A savepoint per name: one the database refuses (bytes that are no UTF-8, on PostgreSQL also a NUL)
			// or holds to be equal to another (MySQL ignores accents) is left out alone.
			refused := tx.Transaction(func(inner *gorm.DB) error {
				return inner.Create(&ProvisioningSessionDevice{
					SessionID: id, Network: seen.Network, Model: truncate(seen.Model, 64), State: state,
				}).Error
			})
			switch {
			case provider.IsLockTimeout(refused):
				return refused // not the name's fault: the report runs again
			case refused != nil:
				skipped = append(skipped, fmt.Errorf("network %q: %w", seen.Network, refused))
			default:
				session.LastActivityAt = now
				added++
			}
		}
		return tx.Save(&session).Error
	})
	return skipped, err
}

func truncate(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}

// ReadSession returns the running session or the last one, with its devices. With no session it returns nil.
func (s *ProvisionerStore) ReadSession(ctx context.Context, now time.Time) (*ProvisioningSession, []ProvisioningSessionDevice, error) {
	var out *ProvisioningSession
	var devices []ProvisioningSessionDevice
	err := s.tx(ctx, func(tx *gorm.DB) error {
		out, devices = nil, nil
		var id uint
		if err := tx.Model(&ProvisioningSession{}).Select("id").Order("id DESC").Limit(1).Scan(&id).Error; err != nil || id == 0 {
			return err
		}
		session, rows, err := settleSession(tx, id, now)
		out, devices = &session, rows
		return err
	})
	return out, devices, err
}

// inRunningSession runs fn on the running session, or returns ErrNoSession.
func (s *ProvisionerStore) inRunningSession(ctx context.Context, now time.Time,
	fn func(tx *gorm.DB, session *ProvisioningSession, devices []ProvisioningSessionDevice) error,
) error {
	over := false
	err := s.tx(ctx, func(tx *gorm.DB) error {
		over = false
		id, err := runningSessionID(tx)
		if err != nil {
			return err
		}
		if id == 0 {
			return ErrNoSession
		}
		session, devices, err := settleSession(tx, id, now)
		if err != nil {
			return err
		}
		if session.Running == nil {
			// It just ended. That is kept, so the transaction must commit before the error.
			over = true
			return nil
		}
		return fn(tx, &session, devices)
	})
	if err == nil && over {
		return ErrNoSession
	}
	return err
}

// StopSession ends the running session. A setup under way runs to its end.
func (s *ProvisionerStore) StopSession(ctx context.Context, now time.Time) error {
	return s.inRunningSession(ctx, now, func(tx *gorm.DB, session *ProvisioningSession, _ []ProvisioningSessionDevice) error {
		return endSession(tx, session, "Stopped", now)
	})
}

// SetUpSessionDevice puts a device of the running session back in the queue: a failed or unknown one, or one
// the list holds. The last is from then on set up although the list holds it.
func (s *ProvisionerStore) SetUpSessionDevice(ctx context.Context, deviceID uint, now time.Time) error {
	return s.inRunningSession(ctx, now, func(tx *gorm.DB, session *ProvisioningSession, devices []ProvisioningSessionDevice) error {
		for _, device := range devices {
			// A device that is searched for is not set up again before the search is over; one that was not
			// seen only where its setup was not known to have worked.
			again := device.State == SessionFailed || device.State == SessionInList ||
				device.State == SessionNotKnown && device.JoinSince == 0 ||
				device.State == SessionNotSeen && device.Reason != ""
			if device.ID != deviceID || !again {
				continue
			}
			device.Again = device.Again || device.State == SessionInList
			device.State, device.Reason, device.TaskID, device.Chosen = session.queued(), "", "", ""
			device.JoinSince, device.Claim = 0, ""
			if device.Reserve != "" {
				claimNow, err := ReservationTime(tx)
				if err != nil {
					return err
				}
				device.clearReservation(claimNow)
			}
			session.LastActivityAt = now
			if err := tx.Save(session).Error; err != nil {
				return err
			}
			return tx.Save(&device).Error
		}
		return ErrSessionDevice
	})
}

// purgeSessions brings every open row up to its task before the finished tasks go, and drops the sessions that
// ended before cutoff, never the last one.
func (s *ProvisionerStore) purgeSessions(ctx context.Context, now, cutoff time.Time) error {
	if err := s.SettleSessions(ctx, now); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *gorm.DB) error {
		var last uint
		if err := tx.Model(&ProvisioningSession{}).Select("id").Order("id DESC").Limit(1).Scan(&last).Error; err != nil {
			return err
		}
		var old []uint
		// The sessions are locked before their devices, as everywhere.
		if err := tx.Model(&ProvisioningSession{}).Clauses(forUpdate()).Where("ended_at < ? AND id <> ?", cutoff, last).
			Pluck("id", &old).Error; err != nil || len(old) == 0 {
			return err
		}
		if err := tx.Where("session_id IN ?", old).Delete(&ProvisioningSessionDevice{}).Error; err != nil {
			return err
		}
		return tx.Where("id IN ?", old).Delete(&ProvisioningSession{}).Error
	})
}
