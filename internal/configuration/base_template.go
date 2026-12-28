package configuration

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// The base template is the one template that setting up new devices will use
// (ginsys/shelly-manager#1120).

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
	var config DeviceConfiguration
	if every.CheckFailed != "" || json.Unmarshal(template.Config, &config) != nil {
		return every, []string{notBaseNotChecked}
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

// BaseTemplate is the marked template and why it cannot be the base template any more; a change to
// the template leaves the mark. It is nil where none is marked.
func (s *ConfigurationService) BaseTemplate() (*ServiceConfigTemplate, []string, error) {
	id, err := s.repo.BaseTemplateID()
	if err != nil || id == 0 {
		return nil, nil, err
	}
	template, err := s.repo.GetTemplate(id)
	// A server from before the mark deletes a template and leaves the row.
	if errors.Is(err, ErrTemplateNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	_, reasons := s.BaseCheck(template)
	return template, reasons, nil
}

// BaseTemplateID is the id the mark names, or 0.
func (s *ConfigurationService) BaseTemplateID() (uint, error) { return s.repo.BaseTemplateID() }

// MarkBaseTemplate makes the template the base template. It returns the name of another template
// that had the mark, or "". A template that cannot be it is refused with a NotBaseError.
func (s *ConfigurationService) MarkBaseTemplate(template *ServiceConfigTemplate) (string, error) {
	if _, reasons := s.BaseCheck(template); len(reasons) > 0 {
		return "", &NotBaseError{Reasons: reasons}
	}
	previous, err := s.repo.SetBaseTemplate(template.ID)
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

// SetBaseTemplate writes the mark and returns the id it held before. The template is locked while the
// mark is written, so that a delete cannot leave a mark that names no template.
func (r *GormConfigRepository) SetBaseTemplate(id uint) (previous uint, err error) {
	err = provider.RepeatTransaction(r.db, func(tx *gorm.DB) error {
		var ids []uint
		found := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Model(&DbConfigTemplate{}).
			Where("id = ?", id).Pluck("id", &ids)
		if found.Error != nil {
			return found.Error
		}
		if len(ids) == 0 {
			return ErrTemplateNotFound
		}
		if previous, err = NewGormConfigRepositoryOn(tx, r.logger).BaseTemplateID(); err != nil {
			return err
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
