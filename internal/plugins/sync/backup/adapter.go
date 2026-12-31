package backup

import "github.com/ginsys/shelly-manager/internal/database"

// DatabaseManagerAdapter adapts database.Manager to DatabaseManagerInterface.
type DatabaseManagerAdapter struct {
	*database.Manager
}

// GetDB returns the database connection as interface{}.
func (a *DatabaseManagerAdapter) GetDB() interface{} {
	if a == nil || a.Manager == nil {
		return nil
	}
	return a.Manager.GetDB()
}
