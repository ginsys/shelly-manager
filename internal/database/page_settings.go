package database

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// PageSetting is a setting that a person changed on the Admin page, by its name in the configuration:
// one row each, so that it holds for every server on the database (ginsys/shelly-manager#1201).
type PageSetting struct {
	Name  string `gorm:"primaryKey;size:64"`
	Value string `gorm:"type:text"`
}

// PageSettings returns the stored values by name.
func PageSettings(db *gorm.DB) (map[string]string, error) {
	var rows []PageSetting
	if err := ownStatement(db).Find(&rows).Error; err != nil {
		return nil, provider.SealOperationError(err)
	}
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		values[row.Name] = row.Value
	}
	return values, nil
}

// SavePageSetting stores a value; of two writers the last one wins.
func SavePageSetting(db *gorm.DB, name, value string) error {
	return provider.SealOperationError(ownStatement(db).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&PageSetting{Name: name, Value: value}).Error)
}

// DeletePageSetting removes a stored value, where there is one.
func DeletePageSetting(db *gorm.DB, name string) error {
	return provider.SealOperationError(ownStatement(db).Where("name = ?", name).Delete(&PageSetting{}).Error)
}
