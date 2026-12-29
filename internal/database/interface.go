package database

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// DatabaseInterface defines the contract for database operations
// This provides a clean abstraction for database operations
type DatabaseInterface interface {
	// Core operations
	GetDB() *gorm.DB
	Close() error
	// Ready says why this server may not serve from the database, or nil.
	Ready(ctx context.Context) error

	// Device operations
	AddDevice(device *Device) error
	GetDevices() ([]Device, error)
	GetDevice(id uint) (*Device, error)
	// A writer saves the columns it owns (ginsys/shelly-manager#572). A save that builds on a row
	// read earlier, the device PUT and a settings write, names the updated_at of that row
	// (ginsys/shelly-manager#957).
	UpdateDeviceIfVersion(device *Device, version time.Time, omit ...string) error
	RecordDeviceSeen(id uint, status string, lastSeen time.Time) error
	UpdateDeviceSettings(id uint, settings string, version time.Time) error
	UpdateDeviceDiscovery(id uint, update DiscoveryUpdate) error
	UpdateDeviceFirmware(id uint, firmware string) error
	DeleteDevice(id uint) error
	GetDeviceByMAC(mac string) (*Device, error)
	UpsertDeviceFromDiscovery(mac string, update DiscoveryUpdate, initialName string) (device *Device, created bool, released []ReleasedDevice, err error)

	// Discovered device operations
	AddDiscoveredDevice(device *DiscoveredDevice) error
	GetDiscoveredDevices(agentID string) ([]DiscoveredDevice, error)
	UpsertDiscoveredDevice(device *DiscoveredDevice) error
	CleanupExpiredDiscoveredDevices() (int64, error)
}

// Ensure Manager implements the interface
var _ DatabaseInterface = (*Manager)(nil)
