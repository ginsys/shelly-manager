package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// asked is what the last search, a made-up one, was asked to do.
type asked struct {
	networks []string
	wait     time.Duration
}

func fakeScan(s *ShellyService) *asked {
	last := &asked{}
	s.SetDiscoverFunc(func(_ context.Context, networks []string, wait time.Duration) ([]discovery.ShellyDevice, error) {
		*last = asked{networks, wait}
		return nil, nil
	})
	return last
}

func pageConfig() *config.Config {
	cfg := createTestConfig()
	cfg.Discovery.Networks = []string{"192.0.2.0/24"}
	cfg.Discovery.Timeout = 5
	return cfg
}

// ginsys/shelly-manager#1201: what a person sets on the Admin page counts for the next search, stays
// for a server that starts later, and gives way to the default again.
func TestPageSettings_TheNextSearchUsesThem(t *testing.T) {
	db := createTestDB(t)
	server := NewService(db, pageConfig())
	last := fakeScan(server)
	var probed time.Duration
	server.probe = func(_ context.Context, _ string, wait time.Duration) (*discovery.ShellyDevice, error) {
		probed = wait
		return nil, nil
	}
	search(t, server, "", "")
	assert.Equal(t, asked{[]string{"192.0.2.0/24"}, 5 * time.Second}, *last)

	require.NoError(t, server.SetPageSetting(context.Background(), SettingNetworks, "198.51.100.0/24,\n203.0.113.0/28"))
	require.NoError(t, server.SetPageSetting(context.Background(), SettingTimeout, " 9 "))
	set := asked{[]string{"198.51.100.0/24", "203.0.113.0/28"}, 9 * time.Second}
	search(t, server, "", "")
	assert.Equal(t, set, *last)
	_, err := server.DiscoverHost("192.0.2.1", "")
	require.NoError(t, err)
	assert.Equal(t, set.wait, probed, "adding a device by its address")

	restarted := NewService(db, pageConfig())
	last = fakeScan(restarted)
	search(t, restarted, "", "")
	assert.Equal(t, set, *last)

	require.NoError(t, restarted.ResetPageSetting(context.Background(), SettingNetworks))
	require.NoError(t, restarted.ResetPageSetting(context.Background(), SettingTimeout))
	search(t, restarted, "", "")
	assert.Equal(t, asked{[]string{"192.0.2.0/24"}, 5 * time.Second}, *last)
}

func TestPageSettings_ARunningSearchKeepsItsValues(t *testing.T) {
	server := NewService(createTestDB(t), pageConfig())
	last := fakeScan(server)
	run, err := server.StartDeviceSearch("auto", "", "")
	require.NoError(t, err)
	require.NotNil(t, run)
	require.NoError(t, server.SetPageSetting(context.Background(), SettingNetworks, "198.51.100.0/24"))
	require.NoError(t, server.SetPageSetting(context.Background(), SettingTimeout, "9"))
	run()
	assert.Equal(t, asked{[]string{"192.0.2.0/24"}, 5 * time.Second}, *last)
}

// The configuration of the server wins over a value that is stored, as where somebody fixes a setting
// after it was set on the page.
func TestPageSettings_TheConfigurationWins(t *testing.T) {
	db := createTestDB(t)
	require.NoError(t, database.SavePageSetting(db.GetDB(), SettingNetworks, "198.51.100.0/24"))
	require.NoError(t, database.SavePageSetting(db.GetDB(), SettingTimeout, "9"))
	require.NoError(t, database.SavePageSetting(db.GetDB(), SettingLogLevel, "debug"))
	cfg := pageConfig()
	cfg.Logging.Level = "warn"
	cfg.SetOrigin(SettingNetworks, config.Origin{Kind: config.FromVariable, Variable: "SHELLY_DISCOVERY_NETWORKS"})
	cfg.SetOrigin(SettingTimeout, config.Origin{Kind: config.FromFile})
	cfg.SetOrigin(SettingLogLevel, config.Origin{Kind: config.FromFile})
	server := NewService(db, cfg)
	last := fakeScan(server)

	search(t, server, "", "")
	assert.Equal(t, asked{[]string{"192.0.2.0/24"}, 5 * time.Second}, *last)
	settings, err := server.PageSettings(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []PageSetting{
		{Name: SettingNetworks, Value: "192.0.2.0/24", Origin: config.FromVariable,
			Variable: "SHELLY_DISCOVERY_NETWORKS", Unused: true},
		{Name: SettingTimeout, Value: "5", Origin: config.FromFile, Unused: true},
		{Name: SettingLogLevel, Value: "warn", Origin: config.FromFile, Unused: true},
	}, settings)
	for _, name := range []string{SettingNetworks, SettingTimeout, SettingLogLevel} {
		var fixed FixedSettingError
		assert.True(t, errors.As(server.SetPageSetting(context.Background(), name, "1"), &fixed), "set %s", name)
		assert.True(t, errors.As(server.ResetPageSetting(context.Background(), name), &fixed), "reset %s", name)
	}
}

// A configured word that the logger does not know is shown as the level that the logger uses.
func TestPageSettings_ShowTheLevelInUse(t *testing.T) {
	for word, used := range map[string]string{"": "info", "verbose": "info", "WARN": "warn", "debug": "debug"} {
		cfg := pageConfig()
		cfg.Logging.Level = word
		settings, err := NewService(createTestDB(t), cfg).PageSettings(context.Background())
		require.NoError(t, err)
		require.Len(t, settings, 3)
		assert.Equal(t, used, settings[2].Value, "%q", word)
	}
}

func TestPageSettings_Refusals(t *testing.T) {
	db := createTestDB(t)
	server := NewService(db, pageConfig())
	for _, name := range []string{"discovery.enable_mdns", "security.admin_api_key", ""} {
		assert.ErrorIs(t, server.SetPageSetting(context.Background(), name, "1"), ErrNoPageSetting, name)
		assert.ErrorIs(t, server.ResetPageSetting(context.Background(), name), ErrNoPageSetting, name)
	}
	for name, values := range map[string][]string{
		SettingNetworks: {"", " ,\n", "192.168.1.1", "-1", "192.168.1.0/33", "2001:db8::/64", "192.168.1.0/24, x",
			strings.Repeat("192.0.2.0/24,", 5100)}, // more than MySQL holds
		SettingTimeout:  {"", "0", "31", "2.5", "-1", "5s", "5\n6"},
		SettingLogLevel: {"", "INFO", "verbose", "-1", "info\nwarn"},
	} {
		for _, value := range values {
			var refused SettingValueError
			assert.True(t, errors.As(server.SetPageSetting(context.Background(), name, value), &refused), "%s %.40q", name, value)
		}
	}
	stored, err := database.PageSettings(db.GetDB())
	require.NoError(t, err)
	assert.Empty(t, stored)
}

// The timer's look has read the level when a person saves another one: the saved level is the one in
// use afterwards. The look is held between its read and its use of the level.
func TestPageSettings_ALookDoesNotUndoASave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.log")
	logger, err := logging.New(logging.Config{Level: "info", Format: "json", Output: path})
	require.NoError(t, err)
	t.Cleanup(func() { _ = logger.Close() })
	db := createTestDB(t)
	server := NewServiceWithLogger(db, pageConfig(), logger)
	require.NoError(t, database.SavePageSetting(db.GetDB(), SettingLogLevel, "debug"))

	read, goOn := make(chan struct{}), make(chan struct{})
	var held atomic.Bool
	require.NoError(t, db.GetDB().Callback().Query().After("gorm:query").Register("hold the look", func(*gorm.DB) {
		if held.CompareAndSwap(false, true) {
			close(read)
			<-goOn
		}
	}))
	looked, saved := make(chan struct{}), make(chan error, 1)
	go func() { server.ApplyLogLevel(); close(looked) }()
	<-read
	go func() { saved <- server.SetPageSetting(context.Background(), SettingLogLevel, "error") }()
	// Where the held look does not have the lock, the save ends first and the older level comes after
	// it; where it does, the save waits for the look.
	if server.levelLock.TryLock() {
		server.levelLock.Unlock()
		saved <- <-saved
	}
	// A save that sets the level without the lock ends while the look is held.
	select {
	case early := <-saved:
		saved <- early
	case <-time.After(time.Second):
	}
	close(goOn)
	require.NoError(t, <-saved)
	<-looked

	logger.Warn("quiet")
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(content), "quiet")
}

// A read of the log level that the database does not answer ends by itself and keeps the level.
func TestPageSettings_TheReadOfTheLogLevelEnds(t *testing.T) {
	limit := levelReadLimit
	levelReadLimit = 10 * time.Millisecond
	t.Cleanup(func() { levelReadLimit = limit })
	path := filepath.Join(t.TempDir(), "server.log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "json", Output: path})
	require.NoError(t, err)
	t.Cleanup(func() { _ = logger.Close() })
	db := createTestDB(t)
	server := NewServiceWithLogger(db, pageConfig(), logger)
	require.NoError(t, database.SavePageSetting(db.GetDB(), SettingLogLevel, "error"))
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	require.NoError(t, db.GetDB().Callback().Query().Before("gorm:query").Register("no answer", func(tx *gorm.DB) {
		select {
		case <-tx.Statement.Context.Done():
		case <-release:
		}
	}))
	done := make(chan struct{})
	go func() { server.ApplyLogLevel(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the read of the log level does not end")
	}
	logger.Debug("the level stays")
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(content), "Could not read the log level")
	assert.Contains(t, string(content), "the level stays")
}

// A setting that says nothing about the log does not wait for a look at the log level.
func TestPageSettings_OtherSettingsDoNotWaitForTheLogLevel(t *testing.T) {
	server := NewService(createTestDB(t), pageConfig())
	server.levelLock.Lock()
	defer server.levelLock.Unlock()
	done := make(chan error, 1)
	go func() {
		err := server.SetPageSetting(context.Background(), SettingNetworks, "198.51.100.0/24")
		if err == nil {
			err = server.ResetPageSetting(context.Background(), SettingNetworks)
		}
		done <- err
	}()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Error("a change of the networks waits for the log level")
	}
}

// The level counts for the loggers that were made from the one of the service, and a server takes
// over a level that another one saved.
func TestPageSettings_TheLogLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.log")
	logger, err := logging.New(logging.Config{Level: "info", Format: "json", Output: path})
	require.NoError(t, err)
	t.Cleanup(func() { _ = logger.Close() })
	derived := logger.WithFields(map[string]any{"component": "made up"})
	db := createTestDB(t)
	cfg := pageConfig()
	cfg.Logging.Level = "info"
	server := NewServiceWithLogger(db, cfg, logger)
	written := func(line string) bool {
		content, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		return strings.Contains(string(content), line)
	}

	derived.Debug("before")
	require.NoError(t, database.SavePageSetting(db.GetDB(), SettingLogLevel, "debug")) // by another server
	server.ApplyLogLevel()
	derived.Debug("taken over")
	require.NoError(t, server.SetPageSetting(context.Background(), SettingLogLevel, "error"))
	derived.Warn("quiet")
	require.NoError(t, server.ResetPageSetting(context.Background(), SettingLogLevel))
	derived.Info("back")
	derived.Debug("not again")
	assert.False(t, written("before"))
	assert.True(t, written("taken over"))
	assert.False(t, written("quiet"))
	assert.True(t, written("back"))
	assert.False(t, written("not again"))

	pool, err := db.GetDB().DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close()) // every read fails from here
	server.ApplyLogLevel()
	server.ApplyLogLevel()
	text, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(text), "Could not read the log level"))
}
