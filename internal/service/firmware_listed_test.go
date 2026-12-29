package service

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

const listFile = "http://firmware.shelly.cloud/gen1/SHPLG-S.zip"

// plugList is a made-up list with one version for one model.
func plugList(model, version, file string) http.HandlerFunc {
	return listBody(fmt.Sprintf(`{"isok":true,"data":{%q:{"version":%q,"url":%q}}}`, model, version, file))
}

// quietPlug is a first-generation device that offers nothing, its record, and a list that has newVersion
// for its model.
func quietPlug(t *testing.T) (*firmwarePlug, *ShellyService, uint, *atomic.Int32) {
	t.Helper()
	plug := newFirmwarePlug(1)
	plug.offered, plug.status = "", "idle"
	service, id := storedPlug(t, plug)
	return plug, service, id, madeUpList(t, plugList("SHPLG-S", newVersion, listFile))
}

func TestReadFirmware_OffersTheListVersion(t *testing.T) {
	_, service, id, reads := quietPlug(t)

	checked, err := service.ReadFirmware(context.Background(), id, true)

	require.NoError(t, err)
	require.NotNil(t, checked.Offered)
	assert.Equal(t, newVersion, checked.Offered.Version)
	assert.True(t, checked.FromList)
	assert.Equal(t, "SHPLG-S", checked.Model)
	assert.False(t, checked.ListUnread)
	assert.Equal(t, int32(1), reads.Load())
}

func TestReadFirmware_NoOfferFromTheList(t *testing.T) {
	for name, test := range map[string]struct {
		list   http.HandlerFunc
		unread bool
	}{
		"an older version": {list: plugList("SHPLG-S", "20180101-000000/v1.0.0", listFile)},
		"another model":    {list: plugList("SHSW-1", newVersion, listFile)},
		"another host":     {list: plugList("SHPLG-S", newVersion, "http://example.com/a.zip")},
		"a broken list":    {list: listBody(`{`), unread: true},
	} {
		t.Run(name, func(t *testing.T) {
			_, service, id, _ := quietPlug(t)
			madeUpList(t, test.list)

			checked, err := service.ReadFirmware(context.Background(), id, true)

			require.NoError(t, err)
			assert.Equal(t, oldVersion, checked.Version)
			assert.Nil(t, checked.Offered)
			assert.False(t, checked.FromList)
			assert.Equal(t, test.unread, checked.ListUnread)
		})
	}
}

// The list is read for a person who pressed Check for update, on a device that offers nothing.
func TestReadFirmware_LeavesTheListAlone(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*firmwarePlug)
		check  bool
	}{
		"nobody pressed":          {change: func(*firmwarePlug) {}},
		"the device offers one":   {change: func(p *firmwarePlug) { p.offered = newVersion }, check: true},
		"the device is updating":  {change: func(p *firmwarePlug) { p.status = "updating" }, check: true},
		"a second generation one": {change: func(p *firmwarePlug) { p.gen = 2 }, check: true},
	} {
		t.Run(name, func(t *testing.T) {
			plug := newFirmwarePlug(1)
			plug.offered = ""
			test.change(plug)
			service, id := storedPlug(t, plug)
			reads := madeUpList(t, plugList("SHPLG-S", newVersion, listFile))

			checked, err := service.ReadFirmware(context.Background(), id, test.check)

			require.NoError(t, err)
			assert.False(t, checked.FromList)
			assert.Zero(t, reads.Load())
		})
	}
}

// The answer that names the model says who gave it too.
func TestReadFirmware_AnotherDeviceNamesTheModel(t *testing.T) {
	plug, service, id, reads := quietPlug(t)
	plug.onOffer = func() { plug.onProbe = func() { plug.mac = "AABBCC000000" } }

	firmware, err := service.ReadFirmware(context.Background(), id, true)

	assert.ErrorIs(t, err, configuration.ErrDeviceIdentity)
	assert.Nil(t, firmware)
	assert.Zero(t, reads.Load())
}

// Without the model there is no list to look in, and what the device said still stands.
func TestReadFirmware_TheModelNotSaid(t *testing.T) {
	plug, service, id, reads := quietPlug(t)
	plug.onOffer = func() { plug.noInfo = true }

	checked, err := service.ReadFirmware(context.Background(), id, true)

	require.NoError(t, err)
	assert.Equal(t, oldVersion, checked.Version)
	assert.Nil(t, checked.Offered)
	assert.Zero(t, reads.Load())
}

func TestStartListFirmwareUpdate_SendsTheAddressOnce(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"an answer":       nil,
		"an error status": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"a lost answer":   func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			plug, service, id, _ := quietPlug(t)
			plug.answer = answer

			require.NoError(t, service.StartListFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion))

			updates, _ := plug.counts()
			assert.Equal(t, 1, updates)
			assert.Equal(t, url.Values{"url": {listFile}}, plug.form)
		})
	}
}

func TestStartListFirmwareUpdate_SendsNothing(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*firmwarePlug)
		list   http.HandlerFunc
		want   error
	}{
		"the list has another version": {
			list: plugList("SHPLG-S", "20240101-000000/v1.15.0", listFile), want: ErrFirmwareListGone,
		},
		"the version is another model's": {list: plugList("SHSW-1", newVersion, listFile), want: ErrFirmwareListGone},
		"the address is elsewhere": {
			list: plugList("SHPLG-S", newVersion, "http://example.com/a.zip"), want: ErrFirmwareListGone,
		},
		"the list is not read": {list: listBody(`{`), want: ErrFirmwareListUnread},
		"the device is updating": {
			change: func(p *firmwarePlug) { p.status = "updating" }, want: ErrFirmwareUpdating,
		},
		"another device": {
			change: func(p *firmwarePlug) { p.mac = "AABBCC000000" }, want: configuration.ErrDeviceIdentity,
		},
		"another device names the model": {
			change: func(p *firmwarePlug) { p.onOffer = func() { p.onProbe = func() { p.mac = "AABBCC000000" } } },
			want:   configuration.ErrDeviceIdentity,
		},
	} {
		t.Run(name, func(t *testing.T) {
			plug, service, id, _ := quietPlug(t)
			if test.list != nil {
				madeUpList(t, test.list)
			}
			if test.change != nil {
				test.change(plug)
			}

			err := service.StartListFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)

			assert.ErrorIs(t, err, test.want)
			updates, _ := plug.counts()
			assert.Zero(t, updates)
		})
	}
}

// The list's version is older than what the device has by now: it was never an update.
func TestStartListFirmwareUpdate_NotNewer(t *testing.T) {
	plug, service, id, _ := quietPlug(t)
	older := strings.Replace(oldVersion, "v1.5.0", "v1.0.0", 1)
	madeUpList(t, plugList("SHPLG-S", older, listFile))

	err := service.StartListFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, older)

	assert.ErrorIs(t, err, ErrFirmwareListGone)
	updates, _ := plug.counts()
	assert.Zero(t, updates)
}

func TestStartListFirmwareUpdate_TheInstalledVersionChanged(t *testing.T) {
	plug, service, id, _ := quietPlug(t)
	plug.version = "20200101-000000/v1.9.0"

	err := service.StartListFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)

	var changed *FirmwareChangedError
	require.ErrorAs(t, err, &changed)
	updates, _ := plug.counts()
	assert.Zero(t, updates)
}

// Only a hand-made request asks this. Neither the device nor the list is asked anything.
func TestStartListFirmwareUpdate_ASecondGenerationDevice(t *testing.T) {
	plug := newFirmwarePlug(2)
	service, id := storedPlug(t, plug)
	reads := madeUpList(t, plugList("SNPL-00112EU", "1.1.0", listFile))

	err := service.StartListFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, "1.1.0")

	assert.ErrorIs(t, err, ErrFirmwareNoList)
	assert.Zero(t, plug.asked.Load())
	assert.Zero(t, reads.Load())
}

// A record removed while the device was read gets no request.
func TestStartFirmwareUpdate_TheRecordChangedBeforeTheSend(t *testing.T) {
	change := func(t *testing.T, s *ShellyService, id uint, edit func(*database.Device)) {
		device, err := s.DB.GetDevice(id)
		require.NoError(t, err)
		edit(device)
		require.NoError(t, s.DB.GetDB().Save(device).Error)
	}
	for name, test := range map[string]struct {
		change func(*testing.T, *ShellyService, uint)
		refuse func(*testing.T, error)
	}{
		"removed": {
			func(t *testing.T, s *ShellyService, id uint) { assert.NoError(t, s.DB.DeleteDevice(id)) },
			func(t *testing.T, err error) { assert.ErrorContains(t, err, "not found") },
		},
		"another MAC": {
			func(t *testing.T, s *ShellyService, id uint) {
				change(t, s, id, func(d *database.Device) { d.MAC = "AA:BB:CC:00:00:01" })
			},
			func(t *testing.T, err error) { assert.ErrorIs(t, err, ErrFirmwareOtherDevice) },
		},
		"another address": {
			func(t *testing.T, s *ShellyService, id uint) {
				change(t, s, id, func(d *database.Device) { d.IP = "192.0.2.99" })
			},
			func(t *testing.T, err error) { assert.ErrorIs(t, err, ErrFirmwareMoved) },
		},
	} {
		for _, fromList := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, from the list %v", name, fromList), func(t *testing.T) {
				plug, service, id, _ := quietPlug(t)
				start := service.StartListFirmwareUpdate
				if !fromList {
					plug.offered, start = newVersion, service.StartFirmwareUpdate
				}
				plug.onOffer = func() { test.change(t, service, id) }

				err := start(context.Background(), id, plugMAC, oldVersion, newVersion)

				test.refuse(t, err)
				updates, _ := plug.counts()
				assert.Zero(t, updates)
			})
		}
	}
}

// What the device offers itself is installed without the list.
func TestStartFirmwareUpdate_WithoutTheList(t *testing.T) {
	plug := newFirmwarePlug(1)
	service, id := storedPlug(t, plug)
	reads := madeUpList(t, listBody(`{`))

	require.NoError(t, service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion))

	updates, _ := plug.counts()
	assert.Equal(t, 1, updates)
	assert.Equal(t, url.Values{"update": {"true"}}, plug.form)
	assert.Zero(t, reads.Load())
}
