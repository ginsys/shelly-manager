package configuration

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// The base template is the one template that setting up new devices will use
// (ginsys/shelly-manager#1120). A search and a read of a device try its login already (BaseLogin).

// BaseTemplateMark is the one row that names it, so that marking another is one write, also with
// several servers. The mark is not part of an export.
type BaseTemplateMark struct {
	ID         int `gorm:"primaryKey;autoIncrement:false"`
	TemplateID uint
}

// TableName pins the table name.
func (BaseTemplateMark) TableName() string { return "base_templates" }

// baseTemplateMarkID is the id of the one row.
const baseTemplateMarkID = 1

// Why a template cannot be the base template. Each is a sentence for the person, with no stored value.
const (
	notBaseOneModel   = "It is made for one model."
	notBaseNoSetting  = "It holds no setting."
	notBaseNotFitting = "It does not fit every device."
	notBaseNotChecked = "It could not be checked against every device."
	notBaseNoPassword = "It names a Wi-Fi network but has no saved password for it."
	notBaseAPOff      = "It switches the access point off and also gives a Wi-Fi name or password. " +
		"A second generation device does not take both in one send."
)

// NotBaseError refuses to mark a template that cannot be the base template.
type NotBaseError struct{ Reasons []string }

func (e *NotBaseError) Error() string {
	return "this template cannot be the base template: " + strings.Join(e.Reasons, " ")
}

// BaseCheck says whether every device takes all the settings of a template (FitEveryDevice) and why
// it cannot be the base template; no reason means it can.
func (s *ConfigurationService) BaseCheck(template *ServiceConfigTemplate) (*EveryDevice, []string) {
	if template.Scope == ScopeDeviceType {
		return nil, []string{notBaseOneModel}
	}
	every := s.FitEveryDevice(template)
	if every == nil {
		return nil, []string{notBaseNoSetting}
	}
	if unknown := unknownSettings(template.Config); unknown != "" {
		return every, []string{"It " + unknown + "."}
	}
	var config DeviceConfiguration
	if every.CheckFailed != "" || json.Unmarshal(template.Config, &config) != nil {
		return every, []string{notBaseNotChecked}
	}
	if !sendsSetting(config) {
		return every, []string{notBaseNoSetting}
	}
	var reasons []string
	if !every.Fits {
		reasons = append(reasons, notBaseNotFitting)
	}
	// The two Wi-Fi rules hang on the state of a device, so the check of every device leaves them
	// out (prepareWiFiStation).
	if w := config.WiFi; w != nil {
		name := w.SSID != nil && *w.SSID != ""
		password := w.Password != nil && gen2WiFiPasswordUsable(*w.Password)
		if name && !password {
			reasons = append(reasons, notBaseNoPassword)
		}
		if ap := w.AccessPoint; ap != nil && ap.Enable != nil && !*ap.Enable && (name || password) {
			reasons = append(reasons, notBaseAPOff)
		}
	}
	return every, reasons
}

// sendsSetting says that the configuration holds a setting a send writes: an empty Wi-Fi name, or
// an empty password of the network or the access point, is never written.
func sendsSetting(config DeviceConfiguration) bool {
	if config.WiFi != nil {
		wifi := *config.WiFi
		if wifi.SSID != nil && *wifi.SSID == "" {
			wifi.SSID = nil
		}
		if wifi.Password != nil && !usableWiFiSecret(*wifi.Password) {
			wifi.Password = nil
		}
		if ap := wifi.AccessPoint; ap != nil && ap.Password != nil && !usableWiFiSecret(*ap.Password) {
			open := *ap
			open.Password = nil
			wifi.AccessPoint = &open
		}
		config.WiFi = &wifi
	}
	dropEmptySections(reflect.ValueOf(&config).Elem())
	return len(settingsHeld(&config)) > 0
}

// BaseTemplate is the marked template and why it cannot be the base template any more; a change to
// the template leaves the mark. It is nil where none is marked.
func (s *ConfigurationService) BaseTemplate() (*ServiceConfigTemplate, []string, error) {
	template, err := s.markedTemplate()
	if template == nil {
		return nil, nil, err
	}
	_, reasons := s.BaseCheck(template)
	return template, reasons, nil
}

// BaseLogin is the name of the marked template and the login it holds, also where the template cannot
// be the base template any more. All three are empty where none is marked or it holds no whole login.
// An error names no value of the template.
func (s *ConfigurationService) BaseLogin() (name, user, password string, err error) {
	template, err := s.markedTemplate()
	if template == nil {
		return "", "", "", err
	}
	// The whole template is parsed: one that cannot be is read for none of its sections. The parser's
	// text can quote the stored settings, so it is left out.
	var held DeviceConfiguration
	if json.Unmarshal(template.Config, &held) != nil {
		return "", "", "", fmt.Errorf("the settings of template %d cannot be parsed", template.ID)
	}
	a := held.Auth
	if a == nil || a.Enable == nil || !*a.Enable || a.Username == nil || a.Password == nil {
		return "", "", "", nil
	}
	// A lost login is not "no login": no other one takes its place. Before the other tests: with an
	// empty user, a lost password would else read as no login.
	if err := cmp.Or(seal.Check("base template login user", *a.Username),
		seal.Check("base template login password", *a.Password)); err != nil {
		return "", "", "", err
	}
	if *a.Username == "" || !gen2WiFiPasswordUsable(*a.Password) {
		return "", "", "", nil
	}
	return template.Name, *a.Username, *a.Password, nil
}

// markedTemplate is the template that has the mark, or nil.
func (s *ConfigurationService) markedTemplate() (*ServiceConfigTemplate, error) {
	id, err := s.repo.BaseTemplateID()
	if err != nil || id == 0 {
		return nil, err
	}
	template, err := s.repo.GetTemplate(id)
	// A server from before the mark deletes a template and leaves the row.
	if errors.Is(err, ErrTemplateNotFound) {
		return nil, nil
	}
	return template, err
}

// BaseTemplateID is the id the mark names, or 0.
func (s *ConfigurationService) BaseTemplateID() (uint, error) { return s.repo.BaseTemplateID() }

// MarkBaseTemplate makes the template the base template and leaves in template what is stored of it.
// It returns the name of another template that had the mark, or "". A template that cannot be it is
// refused with a NotBaseError; the one that has the mark already keeps it.
func (s *ConfigurationService) MarkBaseTemplate(template *ServiceConfigTemplate) (string, error) {
	// The check reads the template and the models alone, so it may run under the lock.
	previous, err := s.repo.SetBaseTemplate(template.ID, func(stored *ServiceConfigTemplate, previous uint) error {
		*template = *stored
		if previous == stored.ID {
			return nil
		}
		if _, reasons := s.BaseCheck(stored); len(reasons) > 0 {
			return &NotBaseError{Reasons: reasons}
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("failed to mark the base template: %w", err)
	}
	s.logger.WithFields(map[string]any{"template_id": template.ID, "component": "config_service"}).
		Info("Base template marked")
	if previous == 0 || previous == template.ID {
		return "", nil
	}
	// The mark has moved: a name that cannot be read is left out of the answer.
	if had, err := s.repo.GetTemplate(previous); err == nil {
		return had.Name, nil
	}
	return "", nil
}

// UnmarkBaseTemplate takes the mark off the template. A template without it is left as it is.
func (s *ConfigurationService) UnmarkBaseTemplate(id uint) error {
	return s.repo.ClearBaseTemplate(id)
}

// BaseTemplateID reads the mark.
func (r *GormConfigRepository) BaseTemplateID() (uint, error) {
	var marks []BaseTemplateMark
	if err := r.db.Where("id = ?", baseTemplateMarkID).Limit(1).Find(&marks).Error; err != nil {
		return 0, fmt.Errorf("failed to read the base template: %w", err)
	}
	if len(marks) == 0 {
		return 0, nil
	}
	return marks[0].TemplateID, nil
}

// SetBaseTemplate writes the mark and returns the id it held before. judge gets the template as it is
// stored and that id; its error leaves the mark where it was. The template and the mark stay locked
// until the mark is written: no save or delete comes between the judgement and the mark, and of two
// marks at once the later one reads what the earlier one wrote. judge must not use the database.
func (r *GormConfigRepository) SetBaseTemplate(id uint,
	judge func(stored *ServiceConfigTemplate, previous uint) error) (previous uint, err error) {
	err = provider.RepeatTransaction(r.db, func(tx *gorm.DB) error {
		locked := clause.Locking{Strength: "UPDATE"}
		var ids []uint
		found := tx.Clauses(locked).Model(&DbConfigTemplate{}).Where("id = ?", id).Pluck("id", &ids)
		if found.Error != nil {
			return found.Error
		}
		if len(ids) == 0 {
			return ErrTemplateNotFound
		}
		// The row is made where there is none and held where there is one, so that two first marks
		// wait for each other too and nobody takes it away before the read. Its template_id stays:
		// PostgreSQL locks no row that it leaves alone, so the id is written to itself.
		made := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{"id"}),
		}).Create(&BaseTemplateMark{ID: baseTemplateMarkID})
		if made.Error != nil {
			return made.Error
		}
		var marks []BaseTemplateMark
		if read := tx.Clauses(locked).Where("id = ?", baseTemplateMarkID).Find(&marks); read.Error != nil {
			return read.Error
		}
		previous = 0
		if len(marks) > 0 {
			previous = marks[0].TemplateID
		}
		stored, readErr := NewGormConfigRepositoryOn(tx, r.logger).GetTemplate(id)
		if readErr != nil {
			return readErr
		}
		if refused := judge(stored, previous); refused != nil {
			return refused
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{"template_id"}),
		}).Create(&BaseTemplateMark{ID: baseTemplateMarkID, TemplateID: id}).Error
	})
	return previous, err
}

// ClearBaseTemplate removes the mark where it names the template.
func (r *GormConfigRepository) ClearBaseTemplate(id uint) error {
	if err := clearBaseTemplate(r.db, id); err != nil {
		return fmt.Errorf("failed to take the base template mark off: %w", err)
	}
	return nil
}

func clearBaseTemplate(db *gorm.DB, id uint) error {
	return db.Where("template_id = ?", id).Delete(&BaseTemplateMark{}).Error
}
