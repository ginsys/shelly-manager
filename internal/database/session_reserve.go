package database

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// A session can reserve an address on the router for each new device (ginsys/shelly-manager#1131). The row
// of a device says what became of it, so that every server reads the same and only one works on it.

// The values of ProvisioningSessionDevice.Reserve, "" where nothing was reserved.
const (
	// ReserveRunning and ReserveLate say that the work is under way; late, that the agent was told to go on.
	ReserveRunning = "running"
	ReserveLate    = "late"
	// ReserveDone is reserved and in effect, ReserveRestart so but only after the agent was told to go on.
	ReserveDone    = "done"
	ReserveRestart = "restart"
	// ReserveExisting is a reservation that the router had already, ReserveExistingStopped so with the DHCP
	// service stopped.
	ReserveExisting        = "existing"
	ReserveExistingStopped = "existing_stopped"
	// ReserveNotInEffect is saved and not put into effect, ReserveStopped so with the DHCP service stopped.
	ReserveNotInEffect = "not_in_effect"
	// ReserveEffectUnknown is a saved reservation whose apply got no answer, ReserveUnknownStopped so with
	// the DHCP service stopped.
	ReserveEffectUnknown  = "effect_unknown"
	ReserveUnknownStopped = "unknown_stopped"
	ReserveStopped        = "stopped"
	// ReserveNone is no reservation, with the reason, ReserveNoneStopped so with the DHCP service stopped;
	// ReserveUnknown that nobody can tell.
	ReserveNone        = "none"
	ReserveNoneStopped = "none_stopped"
	ReserveUnknown     = "unknown"
)

// reservationStep is the upgrade step that added the columns.
const reservationStep = 21

// ErrSessionOlderServerReserve: a server from before the step lets the agent go on while another still saves.
var ErrSessionOlderServerReserve = errors.New("a server that cannot hold a device for its address still runs")

// ReserveClaimLimit is how long a claim counts as work under way. A job writes nothing that could end after
// it (reserveWriteFor in internal/api).
const ReserveClaimLimit = 5 * time.Minute

// Reserving says whether the work on the row is under way or was, as far as the row knows.
func (d *ProvisioningSessionDevice) Reserving() bool {
	return d.Reserve == ReserveRunning || d.Reserve == ReserveLate
}

// ReserveStale says whether the claim of a row under way is too old to count.
func (d *ProvisioningSessionDevice) ReserveStale(now time.Time) bool {
	return now.UnixMilli()-d.ReserveSince >= ReserveClaimLimit.Milliseconds()
}

// Reservation is how the work of one row ended.
type Reservation struct {
	State, Address, Why string
}

// ReservationTime is the database's clock in milliseconds: the servers that read one claim may differ, and
// the answers to an agent are timed to about a second.
func ReservationTime(db *gorm.DB) (time.Time, error) {
	query := "SELECT CAST((julianday('now') - 2440587.5) * 86400000 AS integer)"
	switch db.Name() {
	case "postgres":
		query = "SELECT CAST(EXTRACT(EPOCH FROM clock_timestamp()) * 1000 AS bigint)"
	case "mysql":
		query = "SELECT CAST(UNIX_TIMESTAMP(NOW(3)) * 1000 AS SIGNED)"
	}
	var millis int64
	err := ownStatement(db).Raw(query).Scan(&millis).Error
	return time.UnixMilli(millis), provider.SealOperationError(err)
}

// ReservationRow returns the row of the task where it is being set up in a session that reserves, else nil.
func (s *ProvisionerStore) ReservationRow(ctx context.Context, taskID string) (*ProvisioningSessionDevice, error) {
	db := s.db.WithContext(ctx)
	var rows []ProvisioningSessionDevice
	err := db.Where("task_id = ? AND state = ? AND mac <> ?", taskID, SessionSettingUp, "").
		Where("session_id IN (?)", s.db.Model(&ProvisioningSession{}).Select("id").Where("reserve = ?", true)).
		Limit(1).Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// ReadReservation returns the row as it is now.
func (s *ProvisionerStore) ReadReservation(ctx context.Context, row uint) (ProvisioningSessionDevice, error) {
	var device ProvisioningSessionDevice
	err := s.db.WithContext(ctx).First(&device, row).Error
	return device, err
}

// ClaimReservation takes a row that nothing was reserved for, only while it is the setup that row was read
// as. since names the claim.
func (s *ProvisionerStore) ClaimReservation(
	ctx context.Context, row ProvisioningSessionDevice, since int64,
) (bool, error) {
	return s.changeRows(ctx, map[string]any{
		"reserve": ReserveRunning, "reserve_since": since, "reserve_address": "", "reserve_why": "",
	}, "id = ? AND task_id = ? AND state = ? AND mac = ? AND COALESCE(reserve, '') = ''",
		row.ID, row.TaskID, row.State, row.MAC)
}

// ReservationClaimed says whether the work of the claim since still has the row.
func (s *ProvisionerStore) ReservationClaimed(ctx context.Context, row uint, since int64) (bool, error) {
	var found int64
	err := s.db.WithContext(ctx).Model(&ProvisioningSessionDevice{}).
		Where("id = ? AND reserve_since = ? AND reserve IN ?", row, since, []string{ReserveRunning, ReserveLate}).
		Count(&found).Error
	return found == 1, err
}

// LateReservation records that the agent is told to go on while the work of the claim since runs.
func (s *ProvisionerStore) LateReservation(ctx context.Context, row uint, since int64) error {
	_, err := s.changeRows(ctx, map[string]any{"reserve": ReserveLate},
		"id = ? AND reserve_since = ? AND reserve = ?", row, since, ReserveRunning)
	return err
}

// EndReservation writes how the work of the claim since ended. One that ends as done after the agent was
// told to go on reads as restart. It writes nothing where the row has another claim or none.
func (s *ProvisionerStore) EndReservation(ctx context.Context, row uint, since int64, end Reservation) error {
	var state any = end.State
	if end.State == ReserveDone {
		state = gorm.Expr("CASE WHEN reserve = ? THEN ? ELSE ? END", ReserveLate, ReserveRestart, ReserveDone)
	}
	_, err := s.changeRows(ctx, map[string]any{
		"reserve": state, "reserve_address": end.Address, "reserve_why": end.Why,
	}, "id = ? AND reserve_since = ? AND reserve IN ?", row, since, []string{ReserveRunning, ReserveLate})
	return err
}

// clearReservation forgets how the work of a row ended, so that a new setup of its device reserves again.
// Work that still counts as under way stays, and the new setup waits for it.
func (d *ProvisioningSessionDevice) clearReservation(now time.Time) {
	if d.Reserving() && !d.ReserveStale(now) {
		return
	}
	d.forgetReservation()
}

// forgetReservation empties what the row says of an address. Work that still runs for it writes nothing more
// to the row, and looks for its claim before it saves on the router.
func (d *ProvisioningSessionDevice) forgetReservation() {
	d.Reserve, d.ReserveAddress, d.ReserveWhy, d.ReserveSince = "", "", "", 0
}
