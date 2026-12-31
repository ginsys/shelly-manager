package sync

import (
	"context"
	"errors"
)

// ErrDevicesFileUnreadable means that a stored record cannot be written into a devices file.
var ErrDevicesFileUnreadable = errors.New("a stored record cannot be read")

// DevicesFile is the file that holds the devices and the templates.
type DevicesFile struct {
	Format    string
	Version   int
	Devices   []FileDevice
	Templates []FileTemplate
}

// FileDevice is one device of a devices file.
type FileDevice struct {
	MAC, Name, Description, Address, Hostname, Type, Model string
	Generation                                             int
	Login                                                  *FileLogin
	Templates                                              []string
	Differences                                            map[string]any
}

// FileLogin is the login of a device.
type FileLogin struct {
	Enabled        bool
	User, Password string
}

// FileTemplate is one template of a devices file.
type FileTemplate struct {
	Name, Description, Scope, DeviceType string
	Generation                           int
	IsDefault                            bool
	Variables                            any
	Settings                             map[string]any
}

// DevicesFile reads the devices and the templates as the file holds them.
func (e *SyncEngine) DevicesFile(context.Context, bool) (*DevicesFile, error) {
	return nil, errors.New("not written yet")
}

// Encode writes the file as JSON or YAML.
func (f *DevicesFile) Encode(string) ([]byte, error) {
	return nil, errors.New("not written yet")
}
