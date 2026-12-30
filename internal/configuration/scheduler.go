package configuration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/shelly"
	"github.com/ginsys/shelly-manager/internal/shelly/gen1"
	"github.com/ginsys/shelly-manager/internal/shelly/gen2"
)

const (
	driftPollInterval = 30 * time.Second // how often the scheduler asks which schedules are due
	driftRunTimeout   = 10 * time.Minute // a run left running longer than this is interrupted
	driftRunsKept     = 100              // run rows kept per schedule

	// DriftStopWait is the longest Stop waits for the loop; it must fit the 25 seconds under
	// Kubernetes' default 30 second grace period (pinned in cmd/shelly-manager). The server's own
	// shutdown runs beside it.
	DriftStopWait = 15 * time.Second
)

// driftCronParser reads exactly five fields: no seconds and no descriptors such as @hourly.
var driftCronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// NextRun is the first instant after the given one that the spec names, in the server's time zone,
// returned in UTC. A spec that never fires (0 0 30 2 *) is an error.
func NextRun(spec string, after time.Time) (time.Time, error) {
	// The parser reads a zone prefix whatever its options say; the zone is the server's.
	if strings.HasPrefix(spec, "TZ=") || strings.HasPrefix(spec, "CRON_TZ=") {
		return time.Time{}, errors.New("a time zone prefix is not allowed: the schedule runs in the server's time zone")
	}
	schedule, err := driftCronParser.Parse(spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid cron spec (five fields: minute hour day-of-month month day-of-week): %w", err)
	}
	next := schedule.Next(after.In(time.Local))
	if next.IsZero() {
		return time.Time{}, fmt.Errorf("cron spec %q never fires", spec)
	}
	return next.UTC(), nil
}

// ValidateCronSpec accepts exactly five-field standard cron that fires at some time.
func ValidateCronSpec(spec string) error {
	_, err := NextRun(spec, time.Now())
	return err
}

// Scheduler runs the drift detection schedules stored in the database. The rows are the only copy
// of the schedule: every poll reads which enabled schedules are due, so a replica that starts or
// stops loses nothing, one that crashes mid-run leaves a run row that the first poll after its recorded
// start is more than the run timeout old marks interrupted, and several replicas on one database share the work through claim.
type Scheduler struct {
	db     *gorm.DB
	svc    *Service
	logger *logging.Logger

	// ticks replaces the poll timer (tests); nil means a timer of driftPollInterval.
	ticks <-chan time.Time
	// clientFor builds the client a run reads a device through. It must only read: the default is
	// the service's own builder, never the one that saves device logins.
	clientFor func(uint) (shelly.Client, error)
	// now is the clock: read when a poll is received and for the time a poll has taken (tests set it).
	now func() time.Time

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewScheduler creates a scheduler over the schedule rows.
func NewScheduler(db *gorm.DB, svc *Service, logger *logging.Logger) *Scheduler {
	return &Scheduler{db: db, svc: svc, logger: logger, clientFor: svc.createClientForDevice, now: time.Now}
}

// Start begins polling. It fails when the schedule table cannot be read, and when already started.
func (s *Scheduler) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return errors.New("the drift scheduler is already running")
	}
	var enabled int64
	if err := s.db.Model(&DriftDetectionSchedule{}).Where("enabled = ?", true).Count(&enabled).Error; err != nil {
		return fmt.Errorf("read drift schedules: %w", err)
	}
	s.logger.WithFields(map[string]any{"enabled_schedules": enabled, "component": "configuration"}).
		Info("Starting drift detection scheduler")

	runCtx, cancel := context.WithCancel(ctx)
	ticks := s.ticks
	stopTimer := func() {}
	if ticks == nil {
		timer := time.NewTicker(driftPollInterval)
		ticks, stopTimer = timer.C, timer.Stop
	}
	done := make(chan struct{})
	s.cancel, s.done = cancel, done
	go func() {
		defer close(done)
		defer stopTimer()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticks:
				// The timer value is the instant the poll was due; one delivered behind a long poll
				// would backdate the runs it starts, so the poll runs at the clock now.
				s.tick(runCtx, s.now())
			}
		}
	}()
	return nil
}

// Stop ends polling and the run in flight: the devices it has not read yet are reported skipped. It
// waits for the loop, at most DriftStopWait, and is a no-op when not running.
func (s *Scheduler) Stop() error {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel, s.done = nil, nil
	s.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-time.After(DriftStopWait):
		return fmt.Errorf("the drift scheduler did not stop within %s", DriftStopWait)
	}
}

// IsRunning reports whether Start has been called and Stop has not. The lifecycle tests read it.
func (s *Scheduler) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancel != nil
}

// tick handles every schedule that is due at now: it first ends runs another process left running.
func (s *Scheduler) tick(ctx context.Context, now time.Time) {
	// A tick that falls while a backup is put back is left to the next poll.
	leave, ok := s.svc.Gate.Enter()
	if !ok {
		return
	}
	defer leave()
	now = now.UTC()
	begun := s.now() // before any database call, so a wait there counts as elapsed time too
	s.interruptStaleRuns(now)

	var due []DriftDetectionSchedule
	if err := s.db.Where("enabled = ? AND (next_run IS NULL OR next_run <= ?)", true, now).
		Order("id").Find(&due).Error; err != nil {
		s.logError("read due drift schedules", 0, err)
		return
	}
	for _, sc := range due {
		if ctx.Err() != nil {
			return
		}
		// A schedule behind a long run starts later than the poll that found it due; its run row says
		// when it really started (whole seconds), or another replica would read the row as a dead run.
		s.handle(ctx, sc, now.Add(s.now().Sub(begun).Truncate(time.Second)))
	}
}

// interruptStaleRuns marks a run that has been running longer than the run timeout interrupted. Its
// process may have ended, or may still be inside a device read that the timeout cannot cut short
// (DetectDrift has no context), so the row says it did not finish in time and nothing more; without
// this no other tick would ever close the row of a process that did end.
func (s *Scheduler) interruptStaleRuns(now time.Time) {
	err := s.db.Model(&DriftDetectionRun{}).
		Where("status = ? AND started_at < ?", DriftRunRunning, now.Add(-driftRunTimeout)).
		Updates(map[string]any{
			"status":       DriftRunInterrupted,
			"error":        "the run was still marked running after the run timeout; its process may have ended or may still be reading a device",
			"completed_at": now,
		}).Error
	if err != nil {
		s.logError("interrupt stale drift runs", 0, err)
	}
}

func (s *Scheduler) handle(ctx context.Context, sc DriftDetectionSchedule, now time.Time) {
	next, err := NextRun(sc.CronSpec, now)
	if err != nil {
		s.failSchedule(sc, now, err)
		return
	}
	if sc.NextRun == nil {
		// Never armed (a row from before the scheduler ran): arm it, run it at its next instant.
		armErr := s.db.Model(&DriftDetectionSchedule{}).
			Where("id = ? AND enabled = ? AND cron_spec = ? AND next_run IS NULL AND revision = ?",
				sc.ID, true, sc.CronSpec, sc.Revision).
			Update("next_run", next).Error
		if armErr != nil {
			s.logError("arm drift schedule", sc.ID, armErr)
		}
		return
	}
	run, err := s.claimAndRecord(sc, next, now)
	if err != nil {
		s.logError("claim drift schedule", sc.ID, err)
		return
	}
	if run != nil {
		s.runClaimed(ctx, sc, run, now)
	}
}

// claim takes one due tick of a schedule that was read earlier. It compares and sets the integer
// run_count, which counts claimed ticks (skipped ones too), so of several replicas that read the same
// row exactly one wins: a timestamp would be read back in another precision than it was written. It
// also matches the revision that was read, so a tick read before an edit or a toggle is not claimed: the
// claim would put the old state's next instant over the edit's, or run a schedule that was switched off
// and on again. It matches enabled and the cron_spec that was read too, for a writer of the release before
// the revision, which changes either without bumping it.
func (s *Scheduler) claim(db *gorm.DB, sc DriftDetectionSchedule, next time.Time) (bool, error) {
	res := db.Model(&DriftDetectionSchedule{}).
		Where("id = ? AND enabled = ? AND cron_spec = ? AND run_count = ? AND revision = ?",
			sc.ID, true, sc.CronSpec, sc.RunCount, sc.Revision).
		Updates(map[string]any{"next_run": next, "run_count": gorm.Expr("run_count + 1")})
	return res.RowsAffected == 1, res.Error
}

// claimAndRecord claims the tick and writes its run row in one transaction, so a process that ends
// after the claim leaves a row that is marked interrupted once it is older than the run timeout, never a tick that nobody ran. The
// row is skipped when a run of the schedule is still running, otherwise running. It returns nil when
// another replica took the tick.
func (s *Scheduler) claimAndRecord(sc DriftDetectionSchedule, next, now time.Time) (*DriftDetectionRun, error) {
	var run *DriftDetectionRun
	err := provider.RepeatTransaction(s.db, func(tx *gorm.DB) error {
		run = nil
		won, err := s.claim(tx, sc, next)
		if err != nil || !won {
			return err
		}
		var running int64
		if err := tx.Model(&DriftDetectionRun{}).
			Where("schedule_id = ? AND status = ?", sc.ID, DriftRunRunning).Count(&running).Error; err != nil {
			return err
		}
		row := DriftDetectionRun{ScheduleID: sc.ID, StartedAt: now, Status: DriftRunRunning}
		if running > 0 {
			row.Status, row.CompletedAt = DriftRunSkipped, &now
			row.Error = "the previous run of this schedule is still running"
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if row.Status == DriftRunRunning {
			if err := tx.Model(&DriftDetectionSchedule{}).Where("id = ?", sc.ID).Update("last_run", now).Error; err != nil {
				return err
			}
		}
		run = &row
		return nil
	})
	return run, err
}

// failSchedule records one failed run for a schedule that cannot run and disables it, so it is
// reported once and not on every tick. The disable is the arbiter: of several replicas that read the
// same row, only the one that turns enabled off records the failure. It matches the revision that
// failed, and the enabled flag and cron_spec that were read (for a writer of the release before the
// revision, which bumps nothing), so a schedule edited or already disabled since the read is never
// disabled, nor its failure recorded again; it bumps the revision itself, so the other replicas' reads of
// the schedule go stale too.
func (s *Scheduler) failSchedule(sc DriftDetectionSchedule, now time.Time, cause error) {
	err := provider.RepeatTransaction(s.db, func(tx *gorm.DB) error {
		res := tx.Model(&DriftDetectionSchedule{}).
			Where("id = ? AND enabled = ? AND cron_spec = ? AND revision = ?", sc.ID, true, sc.CronSpec, sc.Revision).
			Updates(map[string]any{"enabled": false, "next_run": nil, "revision": gorm.Expr("revision + 1")}) // a disabled schedule has no next run
		if res.Error != nil || res.RowsAffected != 1 {
			return res.Error
		}
		return tx.Create(&DriftDetectionRun{
			ScheduleID: sc.ID, Status: DriftRunFailed, StartedAt: now, CompletedAt: &now, Error: cause.Error(),
		}).Error
	})
	if err != nil {
		s.logError("record a drift schedule that cannot run", sc.ID, err)
		return
	}
	s.logError("drift schedule cannot run", sc.ID, cause)
	s.pruneRuns(sc.ID)
}

// runClaimed executes a claimed tick whose run row is open: a read-only drift check of the
// schedule's devices. A skipped row has nothing to run.
func (s *Scheduler) runClaimed(ctx context.Context, sc DriftDetectionSchedule, run *DriftDetectionRun, now time.Time) {
	defer s.pruneRuns(sc.ID)
	if run.Status != DriftRunRunning {
		return
	}

	started := s.now()
	result, err := s.execute(ctx, sc)
	completed := now.Add(s.now().Sub(started))
	run.CompletedAt = &completed
	duration := completed.Sub(now)
	run.Duration = &duration
	if err != nil {
		run.Status, run.Error = DriftRunFailed, err.Error()
	} else {
		run.Status = DriftRunCompleted
		run.Results, err = json.Marshal(result)
		if err != nil {
			run.Status, run.Error = DriftRunFailed, fmt.Sprintf("encode the run result: %v", err)
		}
	}
	// An update, not Save: Save inserts the row again when its schedule was deleted while it ran.
	if err := s.db.Model(&DriftDetectionRun{}).Where("id = ?", run.ID).
		Select("status", "error", "completed_at", "duration", "results").Updates(run).Error; err != nil {
		s.logError("save drift run", sc.ID, err)
	}
}

// execute reads the drift of the schedule's devices. A panic in the read path fails the run and not
// the process.
func (s *Scheduler) execute(ctx context.Context, sc DriftDetectionSchedule) (result *BulkDriftResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			result, err = nil, fmt.Errorf("drift check panicked: %v", r)
		}
	}()
	ids, err := s.resolveDevices(sc)
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithTimeout(ctx, driftRunTimeout)
	defer cancel()
	// BulkDetectDrift asks for one client at a time.
	var stored []uint
	result, err = s.svc.BulkDetectDrift(runCtx, ids, func(id uint) (shelly.Client, error) {
		client, read, clientErr := s.readingClient(id)
		if read {
			stored = append(stored, id)
		}
		return client, clientErr
	}, false)
	// Not where the run was stopped: another replica may have taken the schedule.
	if ctx.Err() == nil {
		s.svc.RenewDriftLines(stored)
	}
	return result, err
}

// readingClient is the client a run compares a device through, after its reading is stored: the
// device list and the differences page then answer with what the run saw. It says whether the reading
// was stored.
func (s *Scheduler) readingClient(deviceID uint) (shelly.Client, bool, error) {
	client, err := s.clientFor(deviceID)
	if err != nil {
		return nil, false, err
	}
	client = readOnce(client)
	return client, s.storeReading(deviceID, client), nil
}

// storeReading keeps what the device at the record's address answers, if it is that device. A
// reading that is not stored changes nothing about the check that follows.
func (s *Scheduler) storeReading(deviceID uint, client shelly.Client) bool {
	device, err := s.svc.ConfigurationSvc.repo.GetDevice(deviceID)
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err = CheckDeviceIdentity(ctx, client, device.MAC)
	}
	if err == nil {
		_, err = s.svc.ImportFromDevice(deviceID, client)
	}
	if err != nil {
		s.logger.WithFields(map[string]any{
			"device_id": deviceID, "error": err.Error(), "component": "configuration",
		}).Warn("Drift scheduler: the reading of the device was not stored")
	}
	return err == nil
}

// readOnce asks a device for its identity and its settings once each, so that a run stores the very
// reading it compares; only the scheduler wants an old answer back. It keeps the concrete client, by
// whose other methods the comparison knows what the device can do.
func readOnce(client shelly.Client) shelly.Client {
	info, config := firstAnswer(client.GetInfo), firstAnswer(client.GetConfig)
	switch c := client.(type) {
	case *gen1.Client:
		return onceGen1{c, info, config}
	case *gen2.Client:
		return onceGen2{c, info, config}
	}
	return client
}

// firstAnswer asks once and keeps the answer, an error too.
func firstAnswer[T any](ask func(context.Context) (T, error)) func(context.Context) (T, error) {
	var (
		asked  bool
		answer T
		err    error
	)
	return func(ctx context.Context) (T, error) {
		if !asked {
			asked = true
			answer, err = ask(ctx)
		}
		return answer, err
	}
}

type onceGen1 struct {
	*gen1.Client
	info   func(context.Context) (*shelly.DeviceInfo, error)
	config func(context.Context) (*shelly.DeviceConfig, error)
}

func (c onceGen1) GetInfo(ctx context.Context) (*shelly.DeviceInfo, error)     { return c.info(ctx) }
func (c onceGen1) GetConfig(ctx context.Context) (*shelly.DeviceConfig, error) { return c.config(ctx) }

type onceGen2 struct {
	*gen2.Client
	info   func(context.Context) (*shelly.DeviceInfo, error)
	config func(context.Context) (*shelly.DeviceConfig, error)
}

func (c onceGen2) GetInfo(ctx context.Context) (*shelly.DeviceInfo, error)     { return c.info(ctx) }
func (c onceGen2) GetConfig(ctx context.Context) (*shelly.DeviceConfig, error) { return c.config(ctx) }

// resolveDevices is the stored list when the schedule has one, else the devices its filter selects,
// else every device. A stored list is never widened: devices deleted since drop out of the check and
// show in it as not found.
func (s *Scheduler) resolveDevices(sc DriftDetectionSchedule) ([]uint, error) {
	var listed []uint
	if err := s.db.Model(&DriftScheduleDevice{}).Where("schedule_id = ?", sc.ID).
		Order("device_id").Pluck("device_id", &listed).Error; err != nil {
		return nil, fmt.Errorf("read the schedule's devices: %w", err)
	}
	if len(listed) > 0 {
		return listed, nil
	}

	query := s.db.Table("devices")
	if raw := bytes.TrimSpace(sc.DeviceFilter); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		var filter DriftDeviceFilter
		if err := decoder.Decode(&filter); err != nil {
			return nil, fmt.Errorf("device filter: %w", err)
		}
		if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
			return nil, errors.New("device filter: unexpected text after the filter")
		}
		if filter.Type != "" {
			query = query.Where("type = ?", filter.Type)
		}
		if filter.Status != "" {
			query = query.Where("status = ?", filter.Status)
		}
	}
	var ids []uint
	if err := query.Order("id").Pluck("id", &ids).Error; err != nil {
		return nil, fmt.Errorf("read the devices of the schedule: %w", err)
	}
	return ids, nil
}

// pruneRuns keeps the newest driftRunsKept runs of a schedule: each row holds a result document.
func (s *Scheduler) pruneRuns(scheduleID uint) {
	var keep []uint
	if err := s.db.Model(&DriftDetectionRun{}).Where("schedule_id = ?", scheduleID).
		Order("started_at DESC, id DESC").Limit(driftRunsKept).Pluck("id", &keep).Error; err != nil {
		s.logError("read drift runs to keep", scheduleID, err)
		return
	}
	if len(keep) < driftRunsKept {
		return
	}
	s.deleteRunsNotIn(scheduleID, keep)
}

// deleteRunsNotIn deletes the runs of a schedule that are not in keep and older than its newest row:
// a run another replica added after keep was read has a higher id and stays.
func (s *Scheduler) deleteRunsNotIn(scheduleID uint, keep []uint) {
	var newest uint
	for _, id := range keep {
		newest = max(newest, id)
	}
	if err := s.db.Where("schedule_id = ? AND id NOT IN ? AND id < ?", scheduleID, keep, newest).
		Delete(&DriftDetectionRun{}).Error; err != nil {
		s.logError("prune drift runs", scheduleID, err)
	}
}

func (s *Scheduler) logError(what string, scheduleID uint, err error) {
	s.logger.WithFields(map[string]any{
		"schedule_id": scheduleID, "error": err.Error(), "component": "configuration",
	}).Error("Drift scheduler: " + what)
}
