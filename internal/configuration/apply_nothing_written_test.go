package configuration

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/shelly"
)

// timeOutDevice ends the time of the send while its settings are read, before the first write.
type timeOutDevice struct {
	*fakeGen1Device
	end context.CancelFunc
}

func (d *timeOutDevice) GetConfig(ctx context.Context) (*shelly.DeviceConfig, error) {
	d.end()
	return d.fakeGen1Device.GetConfig(ctx)
}

// A send that wrote nothing changes no flag (ginsys/shelly-manager#1122), so a device that was in
// step stays in step.
func TestApplyDesiredConfig_NothingWrittenChangesNoFlag(t *testing.T) {
	svc, repo := newServiceWithDesiredName(t, "tv-office")
	repo.devices[1].ConfigApplied = true
	ctx, end := context.WithCancel(context.Background())
	defer end()
	dev := &timeOutDevice{fakeGen1Device: newFakeGen1Device(), end: end}

	_, err := svc.ApplyDesiredConfig(ctx, 1, dev, "SHPLG-S")

	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, dev.setCalls)
	assert.True(t, repo.devices[1].ConfigApplied, "nothing was written, so the device is still in step")
	assert.False(t, repo.devices[1].PendingReboot)
	assert.Nil(t, repo.devices[1].SettingsSentAt, "no send is recorded, so an earlier reading still counts")
}
