package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// The settings that a person can change on the Admin page where the configuration does not fix them.
// One is decided in this order: the configuration of the server, then the page, then the default. A
// value that the database holds for a fixed one does not count, and s.Config is never changed.
const (
	SettingNetworks = "discovery.networks"
	SettingTimeout  = "discovery.timeout"
	SettingLogLevel = "logging.level"
)

// SetOnPage is the origin of a value that a person set on the Admin page.
const SetOnPage config.OriginKind = "set_on_page"

// listedSetting is a setting of the list. Its check returns the value in the form that is stored.
type listedSetting struct {
	name  string
	check func(string) (string, error)
}

// pageSettings is the closed list of what the page may set.
var pageSettings = []listedSetting{
	{SettingNetworks, checkNetworks},
	{SettingTimeout, checkTimeout},
	{SettingLogLevel, checkLogLevel},
}

// ErrNoPageSetting refuses a name that is not on the list.
var ErrNoPageSetting = errors.New("This setting cannot be changed on this page") //nolint:staticcheck // the page shows it as written

// FixedSettingError refuses to change a setting that the configuration fixes.
type FixedSettingError struct{ Name string }

func (e FixedSettingError) Error() string {
	return "The configuration of this server fixes " + e.Name + "; change it there"
}

// SettingValueError refuses a value; its text is for the person.
type SettingValueError string

func (e SettingValueError) Error() string { return string(e) }

// PageSetting is a setting of the list as the server uses it now.
type PageSetting struct {
	Name     string            `json:"name"`
	Value    string            `json:"value"`
	Origin   config.OriginKind `json:"origin"`
	Variable string            `json:"variable,omitempty"`
	// Unused says that a value set on the page is stored and the configuration fixes the setting.
	Unused bool `json:"page_value_unused,omitempty"`
}

// PageSettings returns every setting of the list as the server uses it now.
func (s *ShellyService) PageSettings(ctx context.Context) ([]PageSetting, error) {
	stored, err := database.PageSettings(s.DB.GetDB().WithContext(ctx))
	if err != nil {
		return nil, err
	}
	settings := make([]PageSetting, 0, len(pageSettings))
	for _, listed := range pageSettings {
		origin := s.Config.Origin(listed.name)
		setting := PageSetting{Name: listed.name, Origin: origin.Kind, Variable: origin.Variable}
		if !origin.Fixed() {
			setting.Origin = config.FromDefault
		}
		_, set := stored[listed.name]
		switch {
		case !set:
		case origin.Fixed():
			setting.Unused = true
		default:
			setting.Origin = SetOnPage
		}
		switch listed.name {
		case SettingNetworks:
			setting.Value = strings.Join(s.networksFrom(stored), ", ")
		case SettingTimeout:
			setting.Value = strconv.Itoa(int(s.waitFrom(stored) / time.Second))
		case SettingLogLevel:
			setting.Value = logging.LevelName(s.levelFrom(stored))
		}
		settings = append(settings, setting)
	}
	return settings, nil
}

// SetPageSetting stores a value that a person set on the page. A request that has ended writes nothing.
// Applying a written log level does not depend on the request.
func (s *ShellyService) SetPageSetting(ctx context.Context, name, value string) error {
	check, err := s.changeable(name)
	if err != nil {
		return err
	}
	if value, err = check(value); err != nil {
		return err
	}
	if err := database.SavePageSetting(s.DB.GetDB().WithContext(ctx), name, value); err != nil {
		return err
	}
	// Before the level applies: a change to error leaves its own line behind. A sealed value never goes here.
	s.logger.WithFields(map[string]any{"setting": name, "value": value, "component": "service"}).
		Info("A setting was changed on the Admin page")
	s.applyChangedLevel(name)
	return nil
}

// ResetPageSetting removes the value set on the page: the default counts again.
func (s *ShellyService) ResetPageSetting(ctx context.Context, name string) error {
	if _, err := s.changeable(name); err != nil {
		return err
	}
	if err := database.DeletePageSetting(s.DB.GetDB().WithContext(ctx), name); err != nil {
		return err
	}
	s.applyChangedLevel(name)
	s.logger.WithFields(map[string]any{"setting": name, "component": "service"}).
		Info("A setting was set back to its default on the Admin page")
	return nil
}

// applyChangedLevel applies the log level after a change of it. No other change waits for the log.
func (s *ShellyService) applyChangedLevel(name string) {
	if name == SettingLogLevel {
		s.ApplyLogLevel()
	}
}

func (s *ShellyService) changeable(name string) (func(string) (string, error), error) {
	i := slices.IndexFunc(pageSettings, func(p listedSetting) bool { return p.name == name })
	switch {
	case i < 0:
		return nil, ErrNoPageSetting
	case s.Config.Origin(name).Fixed():
		return nil, FixedSettingError{name}
	}
	return pageSettings[i].check, nil
}

// storedFor is what is stored, for the use of one setting: nothing where the configuration fixes it,
// which then needs no database.
func (s *ShellyService) storedFor(ctx context.Context, name string) (map[string]string, error) {
	if s.Config.Origin(name).Fixed() || s.DB == nil {
		return nil, nil
	}
	return database.PageSettings(s.DB.GetDB().WithContext(ctx))
}

// Networks are the networks that a search with none of its own scans now.
func (s *ShellyService) Networks() ([]string, error) {
	stored, err := s.storedFor(context.Background(), SettingNetworks)
	if err != nil {
		return nil, err
	}
	return s.networksFrom(stored), nil
}

// searchWait is how long a search waits for a device now.
func (s *ShellyService) searchWait() (time.Duration, error) {
	stored, err := s.storedFor(context.Background(), SettingTimeout)
	if err != nil {
		return 0, err
	}
	return s.waitFrom(stored), nil
}

func (s *ShellyService) networksFrom(stored map[string]string) []string {
	if value, set := stored[SettingNetworks]; set && !s.Config.Origin(SettingNetworks).Fixed() {
		return strings.Split(value, ",")
	}
	return s.Config.Discovery.Networks
}

func (s *ShellyService) waitFrom(stored map[string]string) time.Duration {
	seconds := s.Config.Discovery.Timeout
	if !s.Config.Origin(SettingTimeout).Fixed() {
		if set, err := strconv.Atoi(stored[SettingTimeout]); err == nil {
			seconds = set
		}
	}
	if seconds <= 0 {
		seconds = 2
	}
	return time.Duration(seconds) * time.Second
}

func (s *ShellyService) levelFrom(stored map[string]string) string {
	if value, set := stored[SettingLogLevel]; set && !s.Config.Origin(SettingLogLevel).Fixed() {
		return value
	}
	return s.Config.Logging.Level
}

// levelReadLimit ends a read of the log level: the look for joined devices and a save wait for it.
var levelReadLimit = 3 * time.Second

// ApplyLogLevel gives the log the level that counts now. A read that fails or does not end in time
// leaves the level as it is and is logged once, until a read works again.
func (s *ShellyService) ApplyLogLevel() {
	s.levelLock.Lock()
	defer s.levelLock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), levelReadLimit)
	defer cancel()
	stored, err := s.storedFor(ctx, SettingLogLevel)
	if err != nil {
		if !s.levelUnread {
			s.logger.WithFields(map[string]any{"error": err.Error(), "component": "service"}).
				Warn("Could not read the log level set on the Admin page; the level stays as it is")
		}
		s.levelUnread = true
		return
	}
	s.levelUnread = false
	s.logger.SetLevel(s.levelFrom(stored))
}

func checkNetworks(value string) (string, error) {
	networks := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(networks) == 0 {
		return "", SettingValueError("Enter at least one network, such as 192.168.1.0/24")
	}
	for _, network := range networks {
		if err := checkIPv4(network); err != nil {
			return "", SettingValueError(err.Error())
		}
		if _, _, err := net.ParseCIDR(network); err != nil {
			return "", SettingValueError(fmt.Sprintf("%q is not a network, such as 192.168.1.0/24", network))
		}
	}
	joined := strings.Join(networks, ",")
	if len(joined) > 65535 { // what the column holds on MySQL
		return "", SettingValueError("This list of networks is too long: enter at most 65535 characters")
	}
	return joined, nil
}

// checkTimeout takes no more than 30 seconds: a device that is added by its address is not waited for
// longer.
func checkTimeout(value string) (string, error) {
	seconds, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || seconds < 1 || seconds > 30 {
		return "", SettingValueError("Enter a whole number of seconds from 1 to 30")
	}
	return strconv.Itoa(seconds), nil
}

func checkLogLevel(value string) (string, error) {
	if !slices.Contains([]string{"debug", "info", "warn", "error"}, value) {
		return "", SettingValueError("Enter debug, info, warn or error")
	}
	return value, nil
}
