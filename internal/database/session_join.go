package database

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// A device that got its Wi-Fi is found on the network and sent its settings (ginsys/shelly-manager#1122).
// Its row says since when it waits (JoinSince) and who sends to it since when (Claim, ClaimedAt), so that one
// of several servers does the work and another takes over from one that died. It goes on after its session.
const (
	SessionSending    = "sending"
	SessionConfigured = "configured"
	SessionPartly     = "partly"
	SessionNotSeen    = "not_seen"
)

// SessionJoinExpiry is how long after it began to wait a row may still lead to a send.
const SessionJoinExpiry = time.Hour

// SessionClaimLimit is how long a claim holds without a sign from its server. It is renewed before the send,
// which ends within 110 seconds.
const SessionClaimLimit = 3 * time.Minute

// JoiningDevices returns the rows that wait for their device on the network or are being sent their settings.
func (s *ProvisionerStore) JoiningDevices(ctx context.Context) ([]ProvisioningSessionDevice, error) {
	var rows []ProvisioningSessionDevice
	err := s.db.WithContext(ctx).
		Where("join_since > 0 AND state IN ?", []string{SessionDone, SessionNotKnown, SessionSending}).
		Order("id").Find(&rows).Error
	return rows, err
}

// JoinOrigin says which template the row's session sends, and when the device was handed its Wi-Fi: at the
// start of its task, or else of its session.
func (s *ProvisionerStore) JoinOrigin(ctx context.Context, row ProvisioningSessionDevice) (uint, time.Time, error) {
	var session ProvisioningSession
	if err := s.db.WithContext(ctx).First(&session, row.SessionID).Error; err != nil {
		return 0, time.Time{}, err
	}
	var tasks []ProvisioningTask
	if err := s.db.WithContext(ctx).Where("task_id = ?", row.TaskID).Limit(1).Find(&tasks).Error; err != nil {
		return 0, time.Time{}, err
	}
	if len(tasks) > 0 {
		return session.Template(), tasks[0].CreatedAt, nil
	}
	return session.Template(), session.StartedAt, nil
}

// changeRows writes values over the rows that the condition names and says whether there was one.
func (s *ProvisionerStore) changeRows(ctx context.Context, values map[string]any, where string, args ...any) (bool, error) {
	changed := false
	err := s.tx(ctx, func(tx *gorm.DB) error {
		result := tx.Model(&ProvisioningSessionDevice{}).Where(where, args...).Updates(values)
		changed = result.RowsAffected > 0
		return result.Error
	})
	return changed, err
}

// ClaimJoined takes a waiting row, or one whose claim ran out, for the caller that claim names. since is the
// wait that the caller saw: a row that began a new one meanwhile may be of another device. The times of a claim
// are on the database's clock: the clocks of two servers may differ.
func (s *ProvisionerStore) ClaimJoined(ctx context.Context, row uint, since int64, claim string) (bool, error) {
	now, err := DatabaseTime(s.db.WithContext(ctx))
	if err != nil {
		return false, err
	}
	return s.changeRows(ctx, map[string]any{"state": SessionSending, "claim": claim, "claimed_at": now.UnixMilli()},
		"id = ? AND join_since = ? AND (state IN ? OR (state = ? AND claimed_at < ?))", row, since,
		[]string{SessionDone, SessionNotKnown}, SessionSending, now.Add(-SessionClaimLimit).UnixMilli())
}

// RenewClaim holds a claimed row for another SessionClaimLimit. False: another server has it.
func (s *ProvisionerStore) RenewClaim(ctx context.Context, row uint, claim string) (bool, error) {
	now, err := DatabaseTime(s.db.WithContext(ctx))
	if err != nil {
		return false, err
	}
	// Another value than the stored one, always: MySQL counts a row that kept its values as not changed.
	later := gorm.Expr("CASE WHEN claimed_at < ? THEN ? ELSE claimed_at + 1 END", now.UnixMilli(), now.UnixMilli())
	return s.changeRows(ctx, map[string]any{"claimed_at": later},
		"id = ? AND state = ? AND claim = ?", row, SessionSending, claim)
}

// EndJoined writes how a claimed row ended. It writes nothing where another server has the row by now.
func (s *ProvisionerStore) EndJoined(ctx context.Context, row uint, claim, state, reason string, device uint) error {
	_, err := s.changeRows(ctx, map[string]any{
		"state": state, "reason": reason, "device_id": device, "join_since": 0, "claim": "", "choice": "",
	}, "id = ? AND state = ? AND claim = ?", row, SessionSending, claim)
	return err
}

// ReleaseJoined puts a claimed row back to wait.
func (s *ProvisionerStore) ReleaseJoined(ctx context.Context, row uint, claim string) error {
	_, err := s.changeRows(ctx, map[string]any{"state": SessionDone, "claim": ""},
		"id = ? AND state = ? AND claim = ?", row, SessionSending, claim)
	return err
}

// GiveUpJoined says that the device of a waiting row, or of one whose claim ran out, was not seen. since is
// the wait that ran out: a row that began a new one meanwhile stays.
func (s *ProvisionerStore) GiveUpJoined(ctx context.Context, row uint, since int64) error {
	now, err := DatabaseTime(s.db.WithContext(ctx))
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *gorm.DB) error {
		result := tx.Model(&ProvisioningSessionDevice{}).
			Where("id = ? AND join_since = ? AND (state IN ? OR (state = ? AND claimed_at < ?))", row, since,
				[]string{SessionDone, SessionNotKnown}, SessionSending, now.Add(-SessionClaimLimit).UnixMilli()).
			Updates(map[string]any{"state": SessionNotSeen, "join_since": 0, "claim": ""})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		// Writes of their own, after the row is this transaction's: an expression cannot be encrypted.
		if err := tx.Model(&ProvisioningSessionDevice{}).Where("id = ? AND choice <> ?", row, "").
			Update("choice", removedChoice).Error; err != nil {
			return err
		}
		// A row from before the column has NULL there, and is left with the empty text.
		return tx.Model(&ProvisioningSessionDevice{}).Where("id = ? AND choice IS NULL", row).
			Update("choice", "").Error
	})
}

// supersededReason ends the wait of a setup that a newer one of the same device stands for.
const supersededReason = "the device was set up again later, so nothing was sent for this setup"

// laterSetup says whether a setup of row's device that did not fail came after it.
func laterSetup(db *gorm.DB, row ProvisioningSessionDevice) (bool, error) {
	var later int64
	err := db.Model(&ProvisioningSessionDevice{}).Where("mac = ? AND id > ? AND state <> ?", row.MAC, row.ID,
		SessionFailed).Count(&later).Error
	return later > 0, err
}

// endOlderSetups is called when row starts to wait. Of the setups of one device only the newest that did not
// fail may lead to a send, so the waits of the older ones end.
func endOlderSetups(tx *gorm.DB, row ProvisioningSessionDevice) error {
	var older []uint
	// A plain read first, as in endNamedTasks: MySQL locks all that an update reads.
	err := tx.Model(&ProvisioningSessionDevice{}).Where("mac = ? AND id < ? AND join_since > 0", row.MAC, row.ID).
		Pluck("id", &older).Error
	if err != nil || len(older) == 0 {
		return err
	}
	// Still waiting: one of them may have ended since the read. A failed one waits for nothing and keeps its text.
	return tx.Model(&ProvisioningSessionDevice{}).Where("id IN ? AND join_since > 0 AND state <> ?", older,
		SessionFailed).Updates(map[string]any{
		"state": SessionPartly, "join_since": 0, "claim": "", "reason": supersededReason, "choice": "",
	}).Error
}

// LookForSessionDevice waits again for a device that was not seen, also after the session ended. The reason
// stays: it says that the setup was not known to have worked, so that it can be run again.
func (s *ProvisionerStore) LookForSessionDevice(ctx context.Context, row uint, now time.Time) error {
	db := s.db.WithContext(ctx)
	var this ProvisioningSessionDevice
	if err := db.Limit(1).Find(&this, row).Error; err != nil {
		return err
	}
	// Not where a later setup of the device stands in this one's place (see endOlderSetups).
	if later, err := laterSetup(db, this); err != nil {
		return err
	} else if later {
		return ErrSessionDevice
	}
	changed, err := s.changeRows(ctx, map[string]any{"state": SessionDone, "join_since": now.UnixMilli()},
		"id = ? AND state = ?", row, SessionNotSeen)
	if err == nil && !changed {
		return ErrSessionDevice
	}
	return err
}
