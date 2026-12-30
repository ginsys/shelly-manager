package configuration

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// ginsys/shelly-manager#1214: a drift schedule run renews the lines of Past checks.

// lineDevice is the devices table as far as a run and the renewal read it.
type lineDevice struct {
	ID             uint
	MAC            string
	IP             string
	Type           string
	Name           string
	Settings       string
	LastSeen       time.Time
	Status         string
	DesiredConfig  string
	ConfigApplied  bool
	SettingsSentAt *time.Time
}

func (lineDevice) TableName() string { return "devices" }

func checkRunRenewsLines(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(Models()...))
	require.NoError(t, db.AutoMigrate(&lineDevice{}, &DriftDetectionSchedule{}, &DriftDetectionRun{}, &DriftScheduleDevice{}))
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)

	const mac = "02:00:00:00:12:14"
	sim := newSimDevice(t, mac, `{"name":"desk"}`)
	saved, sent := desiredNamed(t, "tv-office"), at(-time.Hour)
	svc := NewService(db, logger)
	repo := newMockRepository()
	repo.devices[1] = &ServiceDevice{ID: 1, MAC: mac, DesiredConfig: saved}
	svc.ConfigurationSvc = NewConfigurationService(repo, nil, nil)
	require.NoError(t, db.Create(&lineDevice{
		ID: 1, MAC: mac, IP: strings.TrimPrefix(sim.server.URL, "http://"), Type: "SHSW-1", Name: "Desk",
		Settings: `{"gen":1}`, LastSeen: sent, Status: "online",
		DesiredConfig: saved, ConfigApplied: true, SettingsSentAt: &sent,
	}).Error)
	require.NoError(t, db.Create(&DriftTrend{
		DeviceID: 1, Path: "system.device.gone", Occurrences: 5, FirstSeen: sent, LastSeen: sent,
	}).Error)

	_, err = NewScheduler(db, svc, logger).execute(context.Background(), DriftDetectionSchedule{ID: 1})
	require.NoError(t, err)

	var lines []DriftTrend
	require.NoError(t, db.Order("path").Find(&lines).Error)
	require.Len(t, lines, 2)
	assert.Equal(t, "system.device.gone", lines[0].Path)
	assert.True(t, lines[0].Resolved, "the line of a difference that is gone")
	assert.Equal(t, "system.device.name", lines[1].Path)
	assert.False(t, lines[1].Resolved)
	assert.Equal(t, 1, lines[1].Occurrences)
}

func TestSchedulerRun_RenewsDriftLines(t *testing.T) {
	_, db := setupTestService(t)
	checkRunRenewsLines(t, db)
}

func TestDriftSchedulerProviders_RunRenewsDriftLines(t *testing.T) {
	for _, srv := range lockServers(t) {
		t.Run(srv.name, func(t *testing.T) { checkRunRenewsLines(t, srv.open(t)) })
	}
}
