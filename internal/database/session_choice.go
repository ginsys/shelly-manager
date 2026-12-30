package database

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"
)

// What a person chose for one device of a session that asks (ginsys/shelly-manager#1124) is kept in its row
// until the device has it as its own settings, and no longer: it can hold two passwords.

// choiceStep is the step that added the column.
const choiceStep = 17

// ErrSessionOlderServer: a server from before the column would set the device up with the template's values.
var ErrSessionOlderServer = errors.New("a server that cannot keep these values still runs")

// SessionChoice is what takes the place of the template's values for one device. An empty field is the template's.
type SessionChoice struct {
	Name          string `json:"name,omitempty"`
	TemplateID    uint   `json:"templateId,omitempty"`
	WiFiName      string `json:"wifiName,omitempty"`
	WiFiPassword  string `json:"wifiPassword,omitempty"`
	LoginUser     string `json:"loginName,omitempty"`
	LoginPassword string `json:"loginPassword,omitempty"`
	// Removed is left in place of a choice that was dropped before the device had it.
	Removed bool `json:"removed,omitempty"`
}

// ChosenDevice is what a poll read for the next queued device before its transaction, where a person chose
// something for it.
type ChosenDevice struct {
	// Read is the choice that the rest was read from. A row that holds another one by now waits for the next poll.
	Read     string
	WiFi     string
	Password string
	Refusal  string
}

const removedChoice = `{"removed":true}`

func encodeChoice(c SessionChoice) (string, error) {
	if c == (SessionChoice{}) {
		return "", nil
	}
	out, err := json.Marshal(c)
	return string(out), err
}

// Choice is what was chosen for the row's device.
func (d *ProvisioningSessionDevice) Choice() (SessionChoice, error) {
	var c SessionChoice
	if d.Chosen == "" {
		return c, nil
	}
	// The text of a parse error could quote a password.
	if json.Unmarshal([]byte(d.Chosen), &c) != nil {
		return SessionChoice{}, errors.New("what was chosen for the device cannot be read")
	}
	return c, nil
}

// ChoiceRemoved says that something was chosen for the device and dropped before it had it.
func (d *ProvisioningSessionDevice) ChoiceRemoved() bool { return d.Chosen == removedChoice }

func (d *ProvisioningSessionDevice) removeChoice() {
	if d.Chosen != "" {
		d.Chosen = removedChoice
	}
}

// keepNetwork keeps beside a typed password the network that the device is handed, so that the password is not
// recorded for a network that the template names later.
func (d *ProvisioningSessionDevice) keepNetwork(ssid string) error {
	c, err := d.Choice()
	if err != nil || c.WiFiPassword == "" {
		return err
	}
	c.WiFiName = ssid
	d.Chosen, err = encodeChoice(c)
	return err
}

// removedInUpdate is removeChoice in an update of rows that are not read.
func removedInUpdate() any {
	return gorm.Expr("CASE WHEN choice IS NULL OR choice = '' THEN '' ELSE ? END", removedChoice)
}

// NextChoice returns the row that the next poll of the session takes and what was chosen for it, or a row
// without an ID where nothing was chosen.
func (s *ProvisionerStore) NextChoice(ctx context.Context, session *ProvisioningSession) (
	ProvisioningSessionDevice, SessionChoice, error,
) {
	var rows []ProvisioningSessionDevice
	err := s.db.WithContext(ctx).Where("session_id = ? AND state = ?", session.ID, session.queued()).
		Order("id").Limit(1).Find(&rows).Error
	if err != nil || len(rows) == 0 || rows[0].Chosen == "" {
		return ProvisioningSessionDevice{}, SessionChoice{}, err
	}
	choice, err := rows[0].Choice()
	return rows[0], choice, err
}

// SessionDevice returns a row of the running session, or ErrSessionNotAsking.
func (s *ProvisionerStore) SessionDevice(ctx context.Context, deviceID uint) (*ProvisioningSession, *ProvisioningSessionDevice, error) {
	session, err := s.RunningSession(ctx)
	if err != nil {
		return nil, nil, err
	}
	if session == nil {
		return nil, nil, ErrNoSession
	}
	var rows []ProvisioningSessionDevice
	err = s.db.WithContext(ctx).Where("id = ? AND session_id = ?", deviceID, session.ID).Limit(1).Find(&rows).Error
	if err != nil {
		return nil, nil, err
	}
	if len(rows) == 0 {
		return nil, nil, ErrSessionNotAsking
	}
	return session, &rows[0], nil
}

// AllowSessionDeviceWith is AllowSessionDevice with values for this device alone. They are refused while a
// server that does not know them runs.
func (s *ProvisionerStore) AllowSessionDeviceWith(ctx context.Context, deviceID uint, choice SessionChoice,
	now time.Time,
) error {
	stored, err := encodeChoice(choice)
	if err != nil {
		return err
	}
	return s.inRunningSession(ctx, now, func(tx *gorm.DB, session *ProvisioningSession, devices []ProvisioningSessionDevice) error {
		if stored != "" {
			servers, err := runningServers(tx)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(servers, func(server runningServer) bool { return server.Step < choiceStep }) {
				return ErrSessionOlderServer
			}
		}
		return press(tx, session, devices, deviceID, now, stored, SessionAllowed, SessionAsking, SessionSkipped)
	})
}

// NameJoined gives the listed device the name that was typed for it and takes the name out of the choice, both
// in one step, so that a later pass does not write over a name that a person gave meanwhile. A row that another
// server has by now is left alone.
func (s *ProvisionerStore) NameJoined(ctx context.Context, row ProvisioningSessionDevice, claim string,
	device uint,
) error {
	return s.tx(ctx, func(tx *gorm.DB) error {
		// The name is read here, under the lock: another server may have written it since row was read.
		var held ProvisioningSessionDevice
		found := tx.Clauses(forUpdate()).Where("id = ? AND state = ? AND claim = ?", row.ID, SessionSending, claim).
			Limit(1).Find(&held)
		if found.Error != nil || found.RowsAffected == 0 {
			return found.Error
		}
		choice, err := held.Choice()
		if err != nil || choice.Name == "" {
			return err
		}
		name := choice.Name
		choice.Name = ""
		rest, err := encodeChoice(choice)
		if err != nil {
			return err
		}
		var stored Device
		if err := tx.Clauses(forUpdate()).Select("id", "updated_at").First(&stored, device).Error; err != nil {
			return err
		}
		// search_name is emptied: it is a person's name, which the first host name leaves.
		if err := tx.Table("devices").Where("id = ?", device).UpdateColumns(map[string]any{
			"name": name, "search_name": "", "updated_at": NextDeviceVersion(stored.UpdatedAt),
		}).Error; err != nil {
			return err
		}
		return tx.Model(&held).Update("choice", rest).Error
	})
}
