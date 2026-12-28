package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// plugMAC is the MAC of the made-up device and of its record.
const plugMAC = "68C63A123456"

// firmwarePlug is a made-up device with firmware to report and to update.
type firmwarePlug struct {
	gen     int
	mac     string // the MAC address the device reports
	version string
	offered string
	status  string                                       // of /ota, first generation
	answer  func(w http.ResponseWriter, r *http.Request) // to the update request
	onOffer func()                                       // runs as the device is asked what it offers
	onProbe func()                                       // runs as an identity check is answered
	locked  bool                                         // asks for a login to say what it offers
	noInfo  bool                                         // does not say what it is, except to an identity check
	asked   atomic.Int32                                 // requests received

	mu      sync.Mutex
	updates int        // update requests received
	checks  int        // times the device was asked to look for newer firmware
	form    url.Values // of the last update request, first generation
}

func newFirmwarePlug(gen int) *firmwarePlug {
	// "pending" beside has_update is how a first-generation device with a waiting update answers in
	// the reference's example. The reference defines neither word.
	return &firmwarePlug{gen: gen, mac: plugMAC, version: oldVersion, offered: newVersion, status: "pending"}
}

func (p *firmwarePlug) counts() (updates, checks int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.updates, p.checks
}

func (p *firmwarePlug) count(n *int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	*n++
}

func (p *firmwarePlug) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if p.onProbe != nil && r.UserAgent() == configuration.IdentityProbeUserAgent {
		defer p.onProbe()
	}
	info := fmt.Sprintf(`{"type":"SHPLG-S","mac":%q,"auth":false,"fw":%q}`, p.mac, p.version)
	if p.gen == 2 {
		info = fmt.Sprintf(`{"id":"plug","mac":%q,"gen":2,"model":"SNPL-00112EU","fw_id":"20231031-165617/x","ver":%q}`,
			p.mac, p.version)
	}
	update := func() {
		p.count(&p.updates)
		if p.answer != nil {
			p.answer(w, r)
			return
		}
		_, _ = fmt.Fprint(w, `{"id":1}`)
	}
	p.asked.Add(1)
	switch {
	case r.URL.Path == "/shelly":
		if p.noInfo && r.UserAgent() != configuration.IdentityProbeUserAgent {
			info = "not an answer"
		}
		_, _ = fmt.Fprint(w, info)
	case r.URL.Path == "/ota/check":
		p.count(&p.checks)
		_, _ = fmt.Fprint(w, `{"status":"ok"}`)
	case r.URL.Path == "/ota" && r.Method == http.MethodPost:
		_ = r.ParseForm()
		p.mu.Lock()
		p.form = r.PostForm
		p.mu.Unlock()
		update()
	case r.URL.Path == "/ota":
		if p.locked {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		offered := p.offered
		if offered == "" {
			offered = p.version
		}
		_, _ = fmt.Fprintf(w, `{"status":%q,"has_update":%v,"new_version":%q,"old_version":%q}`,
			p.status, p.offered != "", offered, p.version)
		if p.onOffer != nil {
			p.onOffer()
		}
	case r.URL.Path == "/rpc":
		var call struct{ Method string }
		_ = json.NewDecoder(r.Body).Decode(&call)
		switch call.Method {
		case "Shelly.GetDeviceInfo":
			_, _ = fmt.Fprintf(w, `{"id":1,"result":%s}`, info)
		case "Shelly.CheckForUpdate":
			if p.locked {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			p.count(&p.checks)
			if p.onOffer != nil {
				defer p.onOffer()
			}
			if p.offered == "" {
				_, _ = fmt.Fprint(w, `{"id":1,"result":{}}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"id":1,"result":{"stable":{"version":%q,"build_id":"20231101-000000/y"}}}`, p.offered)
		case "Shelly.Update":
			update()
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// storedPlug serves the plug and stores a record of it.
func storedPlug(t *testing.T, plug *firmwarePlug) (*ShellyService, uint) {
	t.Helper()
	wait := firmwareCheckWait
	firmwareCheckWait = 0
	t.Cleanup(func() { firmwareCheckWait = wait })
	// A list with no model that the plug is, so that no test reads Shelly's.
	madeUpList(t, listBody(`{"isok":true,"data":{"SHSW-1":{"version":"v0","url":""}}}`))
	server := httptest.NewServer(plug)
	t.Cleanup(server.Close)
	db := createTestDB(t)
	record := createTestDevice(t, db, server.URL[len("http://"):])
	record.Settings = fmt.Sprintf(`{"gen":%d,"auth_enabled":false}`, plug.gen)
	// A device that restarts reads as offline for a while, and must still be read.
	record.Status = "offline"
	require.NoError(t, saveDevice(db, record))
	return NewService(db, createTestConfig()), record.ID
}

func TestReadFirmware(t *testing.T) {
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("generation %d", gen), func(t *testing.T) {
			plug := newFirmwarePlug(gen)
			service, id := storedPlug(t, plug)

			plain, err := service.ReadFirmware(context.Background(), id, false)
			require.NoError(t, err)
			assert.Equal(t, oldVersion, plain.Version)
			_, checks := plug.counts()
			assert.Zero(t, checks, "a plain read asks for no search for newer firmware")

			checked, err := service.ReadFirmware(context.Background(), id, true)
			require.NoError(t, err)
			assert.Equal(t, oldVersion, checked.Version)
			assert.False(t, checked.Updating, "a waiting update is not one that is being installed")
			require.NotNil(t, checked.Offered)
			assert.Equal(t, newVersion, checked.Offered.Version)
			updates, checks := plug.counts()
			assert.Equal(t, 1, checks)
			assert.Zero(t, updates)
		})
	}
}

func TestReadFirmware_NoNewerFirmware(t *testing.T) {
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("generation %d", gen), func(t *testing.T) {
			plug := newFirmwarePlug(gen)
			plug.offered = ""
			service, id := storedPlug(t, plug)

			checked, err := service.ReadFirmware(context.Background(), id, true)
			require.NoError(t, err)
			assert.Equal(t, oldVersion, checked.Version)
			assert.Nil(t, checked.Offered)
		})
	}
}

func TestStartFirmwareUpdate_AsksOnce(t *testing.T) {
	for _, gen := range []int{1, 2} {
		for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
			"an answer":       nil,
			"an error status": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			"a lost answer":   func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		} {
			t.Run(fmt.Sprintf("generation %d, %s", gen, name), func(t *testing.T) {
				plug := newFirmwarePlug(gen)
				plug.answer = answer
				service, id := storedPlug(t, plug)

				require.NoError(t, service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion))

				updates, _ := plug.counts()
				assert.Equal(t, 1, updates)
			})
		}
		t.Run(fmt.Sprintf("generation %d, a refused login", gen), func(t *testing.T) {
			plug := newFirmwarePlug(gen)
			plug.answer = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }
			service, id := storedPlug(t, plug)

			err := service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)

			assert.True(t, shelly.IsAuthError(err), "%v", err)
			updates, _ := plug.counts()
			assert.Equal(t, 1, updates)
		})
	}
}

// A start that arrives while one runs is refused, not queued behind it: the first ends soon, and
// the device may still offer the same version.
func TestStartFirmwareUpdate_ASecondWhileOneRuns(t *testing.T) {
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("generation %d", gen), func(t *testing.T) {
			arrived := make(chan struct{})
			var once sync.Once
			plug := newFirmwarePlug(gen)
			plug.answer = func(w http.ResponseWriter, _ *http.Request) {
				once.Do(func() { close(arrived) })
				time.Sleep(200 * time.Millisecond)
				_, _ = fmt.Fprint(w, `{"id":1}`)
			}
			service, id := storedPlug(t, plug)
			first := make(chan error, 1)
			go func() {
				first <- service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)
			}()
			select {
			case <-arrived:
			case err := <-first:
				t.Fatalf("the first start ended without asking the device: %v", err)
			}

			err := service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)

			assert.ErrorIs(t, err, configuration.ErrApplyInProgress)
			require.NoError(t, <-first)
			updates, _ := plug.counts()
			assert.Equal(t, 1, updates)
		})
	}
}

// The person agreed to one device. A record that was given another one's MAC since is refused, and
// the device at its address is asked nothing.
func TestStartFirmwareUpdate_ARecordThatBecameAnotherDevice(t *testing.T) {
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("generation %d", gen), func(t *testing.T) {
			plug := newFirmwarePlug(gen)
			service, id := storedPlug(t, plug)
			checked, err := service.ReadFirmware(context.Background(), id, true)
			require.NoError(t, err)
			assert.Equal(t, plugMAC, checked.MAC)
			record, err := service.DB.GetDevice(id)
			require.NoError(t, err)
			record.MAC, plug.mac = "AABBCC000000", "AABBCC000000"
			require.NoError(t, service.DB.UpdateDeviceIfVersion(record, record.UpdatedAt))
			plug.onProbe = func() { t.Error("the device was asked who it is") }

			err = service.StartFirmwareUpdate(context.Background(), id, checked.MAC, oldVersion, newVersion)

			assert.ErrorIs(t, err, ErrFirmwareOtherDevice)
			updates, _ := plug.counts()
			assert.Zero(t, updates)
		})
	}
}

// repointedAfterFirstRead is a database whose record is given another device's MAC between the first
// read of it and the next, as a second caller's edit would be.
type repointedAfterFirstRead struct {
	database.DatabaseInterface
	reads  atomic.Int32
	change func(*database.Device)
}

func (d *repointedAfterFirstRead) GetDevice(id uint) (*database.Device, error) {
	device, err := d.DatabaseInterface.GetDevice(id)
	if err == nil && d.reads.Add(1) > 1 {
		d.change(device)
	}
	return device, err
}

// The client is looked up with a second read of the record, which replaces the MAC that was compared.
func TestStartFirmwareUpdate_ARecordRepointedDuringTheStart(t *testing.T) {
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("generation %d", gen), func(t *testing.T) {
			plug := newFirmwarePlug(gen)
			service, id := storedPlug(t, plug)
			service.DB = &repointedAfterFirstRead{DatabaseInterface: service.DB, change: func(device *database.Device) {
				device.MAC, plug.mac = "AABBCC000000", "AABBCC000000"
			}}

			err := service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)

			assert.ErrorIs(t, err, ErrFirmwareOtherDevice)
			updates, _ := plug.counts()
			assert.Zero(t, updates)
		})
	}
}

// The address can change hands while the offer is read. Nothing of that answer is used, also not to
// say which version "the device" has.
func TestStartFirmwareUpdate_AnotherDeviceAfterTheOfferRead(t *testing.T) {
	for _, gen := range []int{1, 2} {
		for name, version := range map[string]string{"the agreed version": oldVersion, "another version": newVersion} {
			t.Run(fmt.Sprintf("generation %d, %s", gen, name), func(t *testing.T) {
				plug := newFirmwarePlug(gen)
				plug.version = version
				plug.onOffer = func() { plug.mac = "AABBCC000000" }
				service, id := storedPlug(t, plug)

				err := service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)

				assert.ErrorIs(t, err, configuration.ErrDeviceIdentity)
				updates, _ := plug.counts()
				assert.Zero(t, updates)
			})
		}
	}
}

// The address can change hands while the device is read: what another device says is not given.
func TestReadFirmware_AnotherDeviceDuringTheRead(t *testing.T) {
	for _, gen := range []int{1, 2} {
		for name, check := range map[string]bool{"a plain read": false, "a check": true} {
			t.Run(fmt.Sprintf("generation %d, %s", gen, name), func(t *testing.T) {
				plug := newFirmwarePlug(gen)
				service, id := storedPlug(t, plug)
				// The client is built first, so that the one identity check left is the one before the read.
				_, err := service.ReadFirmware(context.Background(), id, false)
				require.NoError(t, err)
				plug.onProbe = func() { plug.mac = "AABBCC000000" }

				firmware, err := service.ReadFirmware(context.Background(), id, check)

				assert.ErrorIs(t, err, configuration.ErrDeviceIdentity)
				assert.Nil(t, firmware)
			})
		}
	}
}

// Another device at the address refuses a login that it never had: the answer names the identity,
// not the stored login. The stored device that refuses it is still a refused login.
func TestFirmware_ARefusedLoginOnTheRead(t *testing.T) {
	for _, gen := range []int{1, 2} {
		for name, takenOver := range map[string]bool{"by another device": true, "by the stored device": false} {
			t.Run(fmt.Sprintf("generation %d, %s", gen, name), func(t *testing.T) {
				plug := newFirmwarePlug(gen)
				service, id := storedPlug(t, plug)
				// The client is built first, so that the one identity check left is the one before the read.
				_, err := service.ReadFirmware(context.Background(), id, false)
				require.NoError(t, err)
				plug.onProbe = func() {
					plug.locked = true
					if takenOver {
						plug.mac = "AABBCC000000"
					}
				}
				assertRefusal := func(err error) {
					t.Helper()
					assert.Equal(t, takenOver, errors.Is(err, configuration.ErrDeviceIdentity), "%v", err)
					assert.Equal(t, !takenOver, shelly.IsAuthError(err), "%v", err)
				}

				_, checkErr := service.ReadFirmware(context.Background(), id, true)
				assertRefusal(checkErr)
				plug.locked, plug.mac = false, "68C63A123456"
				assertRefusal(service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion))

				updates, _ := plug.counts()
				assert.Zero(t, updates)
			})
		}
	}
}

// An update to the installed version could never be seen to work.
func TestFirmware_TheInstalledVersionIsNoOffer(t *testing.T) {
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("generation %d", gen), func(t *testing.T) {
			plug := newFirmwarePlug(gen)
			plug.offered = oldVersion
			service, id := storedPlug(t, plug)

			checked, err := service.ReadFirmware(context.Background(), id, true)
			require.NoError(t, err)
			assert.Nil(t, checked.Offered)

			err = service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, oldVersion)

			assert.ErrorIs(t, err, ErrFirmwareOfferGone)
			updates, _ := plug.counts()
			assert.Zero(t, updates)
		})
	}
}

func TestStartFirmwareUpdate_SendsNothing(t *testing.T) {
	lockHeld := func(t *testing.T, s *ShellyService, id uint) {
		unlock, _, err := s.ConfigSvc.ConfigurationSvc.LockDevice(context.Background(), id, time.Second)
		require.NoError(t, err)
		t.Cleanup(unlock)
	}
	for _, gen := range []int{1, 2} {
		cases := map[string]struct {
			change func(*firmwarePlug)
			before func(*testing.T, *ShellyService, uint)
			want   error
		}{
			"the offer changed": {change: func(p *firmwarePlug) { p.offered = "20240101-000000/v1.15.0" }, want: ErrFirmwareOfferGone},
			"the offer is gone": {change: func(p *firmwarePlug) { p.offered = "" }, want: ErrFirmwareOfferGone},
			"a send is running": {before: lockHeld, want: configuration.ErrApplyInProgress},
			"another device":    {change: func(p *firmwarePlug) { p.mac = "AABBCC000000" }, want: configuration.ErrDeviceIdentity},
		}
		if gen == 1 {
			// The second generation does not say that it is updating.
			cases["the device is updating"] = struct {
				change func(*firmwarePlug)
				before func(*testing.T, *ShellyService, uint)
				want   error
			}{change: func(p *firmwarePlug) { p.status = "updating" }, want: ErrFirmwareUpdating}
		}
		for name, test := range cases {
			t.Run(fmt.Sprintf("generation %d, %s", gen, name), func(t *testing.T) {
				plug := newFirmwarePlug(gen)
				if test.change != nil {
					test.change(plug)
				}
				service, id := storedPlug(t, plug)
				if test.before != nil {
					test.before(t, service, id)
				}

				err := service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)

				assert.ErrorIs(t, err, test.want)
				updates, _ := plug.counts()
				assert.Zero(t, updates)
			})
		}
	}
}

// The lock against the other replicas can be gone by the time the device is to be asked.
func TestStartFirmwareUpdate_TheLockLostBeforeTheSend(t *testing.T) {
	take := firmwareLock
	t.Cleanup(func() { firmwareLock = take })
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("generation %d", gen), func(t *testing.T) {
			var lost atomic.Bool
			firmwareLock = func(s *configuration.ConfigurationService, ctx context.Context, id uint, wait time.Duration,
			) (func(), func() error, error) {
				release, _, err := take(s, ctx, id, wait)
				return release, func() error {
					if lost.Load() {
						return errors.New("the database session is gone")
					}
					return nil
				}, err
			}
			plug := newFirmwarePlug(gen)
			plug.onOffer = func() { lost.Store(true) }
			service, id := storedPlug(t, plug)

			err := service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)

			assert.ErrorIs(t, err, ErrFirmwareLockLost)
			updates, _ := plug.counts()
			assert.Zero(t, updates)
		})
	}
}

// Agreed to from one version, the update is not asked of a device that has another by now.
func TestStartFirmwareUpdate_TheInstalledVersionChanged(t *testing.T) {
	const since = "20200101-000000/v1.9.0"
	for _, gen := range []int{1, 2} {
		t.Run(fmt.Sprintf("generation %d", gen), func(t *testing.T) {
			plug := newFirmwarePlug(gen)
			plug.version = since
			service, id := storedPlug(t, plug)

			err := service.StartFirmwareUpdate(context.Background(), id, plugMAC, oldVersion, newVersion)

			var changed *FirmwareChangedError
			require.ErrorAs(t, err, &changed)
			assert.Equal(t, since, changed.Now.Version)
			updates, _ := plug.counts()
			assert.Zero(t, updates)
		})
	}
}
