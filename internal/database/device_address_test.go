package database

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	addressOne, addressTwo = "192.0.2.11", "192.0.2.12"
	macA, macB, macNew     = "020000001153", "020000001154", "020000001155"
)

func managerOn(t *testing.T, target upgradeTarget) *Manager {
	t.Helper()
	manager, err := NewManagerWithLogger(target.open(t), testLogger(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	return manager
}

func storedDevice(t *testing.T, m *Manager, mac, ip, name string) *Device {
	t.Helper()
	device := &Device{
		MAC: mac, IP: ip, Name: name, Type: "Smart Plug", Status: "online", LastSeen: time.Now().Truncate(time.Second),
		Settings: `{"auth_user":"admin","auth_pass":"made-up"}`, TemplateIDs: "[7]", Overrides: `{"a":1}`,
		DesiredConfig: `{"v":1}`,
	}
	require.NoError(t, m.AddDevice(device))
	return reloadDevice(t, m, device.ID)
}

func reloadDevice(t *testing.T, m *Manager, id uint) *Device {
	t.Helper()
	device, err := m.GetDevice(id)
	require.NoError(t, err)
	return device
}

// foundAt is one device found by a search.
func foundAt(m *Manager, mac, ip string) error {
	_, _, _, err := m.UpsertDeviceFromDiscovery(mac, DiscoveryUpdate{
		IP: ip, Type: "Smart Plug", Status: "online", LastSeen: time.Now().Truncate(time.Second),
	}, "found "+mac)
	return err
}

func addressOf(t *testing.T, m *Manager, mac string) string {
	t.Helper()
	device, err := m.GetDeviceByMAC(mac)
	require.NoError(t, err)
	return device.IP
}

func addressCounts(t *testing.T, m *Manager) (null, empty int64) {
	t.Helper()
	require.NoError(t, m.GetDB().Raw("SELECT COUNT(*) FROM devices WHERE ip IS NULL").Scan(&null).Error)
	require.NoError(t, m.GetDB().Raw("SELECT COUNT(*) FROM devices WHERE ip = ''").Scan(&empty).Error)
	return null, empty
}

// failStoringAFoundDevice fails the insert of a new device and the write of a discovery, which sets
// the status. Taking the address from another record sets neither. It counts the writes it failed:
// the provider hides the error.
func failStoringAFoundDevice(t *testing.T, m *Manager) *int {
	t.Helper()
	failed := new(int)
	fail := func(tx *gorm.DB) {
		*failed++
		_ = tx.AddError(errors.New("made-up failure to store the found device"))
	}
	require.NoError(t, m.GetDB().Callback().Create().Before("gorm:create").Register("made-up:create", fail))
	require.NoError(t, m.GetDB().Callback().Update().Before("gorm:update").Register("made-up:update",
		func(tx *gorm.DB) {
			if columns, ok := tx.Statement.Dest.(map[string]any); ok && columns["status"] != nil {
				fail(tx)
			}
		}))
	return failed
}

// assertLostAddress says that the record holds what it held, but no address, and that a client that
// read it before finds it changed.
func assertLostAddress(t *testing.T, m *Manager, before *Device) {
	t.Helper()
	after := reloadDevice(t, m, before.ID)
	assert.Empty(t, after.IP)
	assert.True(t, after.UpdatedAt.After(before.UpdatedAt), "the version did not move")
	kept := *after
	kept.IP, kept.UpdatedAt = before.IP, before.UpdatedAt
	assert.Equal(t, *before, kept)
}

// A device that answers at an address has it, whichever record held it
// (ginsys/shelly-manager#1153).
func testDeviceAddress(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name+"/a known device takes it", func(t *testing.T) {
			m := managerOn(t, target)
			holder := storedDevice(t, m, macA, addressOne, "porch light")
			moved := storedDevice(t, m, macB, addressTwo, "hall plug")

			require.NoError(t, foundAt(m, macB, addressOne))

			assert.Equal(t, addressOne, reloadDevice(t, m, moved.ID).IP)
			assertLostAddress(t, m, holder)
		})

		t.Run(target.name+"/a new device takes it", func(t *testing.T) {
			m := managerOn(t, target)
			holder := storedDevice(t, m, macA, addressOne, "porch light")

			require.NoError(t, foundAt(m, macNew, addressOne))

			assert.Equal(t, addressOne, addressOf(t, m, macNew))
			assertLostAddress(t, m, holder)
		})

		t.Run(target.name+"/a record without MAC loses it to a known device", func(t *testing.T) {
			m := managerOn(t, target)
			byHand := storedDevice(t, m, "", addressOne, "by hand")
			storedDevice(t, m, macB, addressTwo, "hall plug")

			require.NoError(t, foundAt(m, macB, addressOne))

			assert.Equal(t, addressOne, addressOf(t, m, macB))
			assertLostAddress(t, m, byHand)
		})

		for name, order := range map[string][]string{"A first": {macA, macB}, "B first": {macB, macA}} {
			t.Run(target.name+"/two devices swapped, "+name, func(t *testing.T) {
				m := managerOn(t, target)
				storedDevice(t, m, macA, addressOne, "porch light")
				storedDevice(t, m, macB, addressTwo, "hall plug")
				now := map[string]string{macA: addressTwo, macB: addressOne}

				for _, mac := range order {
					require.NoError(t, foundAt(m, mac, now[mac]))
				}

				assert.Equal(t, addressTwo, addressOf(t, m, macA))
				assert.Equal(t, addressOne, addressOf(t, m, macB))
			})
		}

		// The address moves and the found device is stored, or neither.
		for name, mac := range map[string]string{"a known device": macB, "a new device": macNew} {
			t.Run(target.name+"/"+name+" that cannot be stored takes nothing", func(t *testing.T) {
				m := managerOn(t, target)
				holder := storedDevice(t, m, macA, addressOne, "porch light")
				storedDevice(t, m, macB, addressTwo, "hall plug")
				failed := failStoringAFoundDevice(t, m)

				require.Error(t, foundAt(m, mac, addressOne))

				require.Equal(t, 1, *failed, "the found device was not the write that failed")

				assert.Equal(t, holder, reloadDevice(t, m, holder.ID))
			})
		}

		t.Run(target.name+"/several records without an address", func(t *testing.T) {
			m := managerOn(t, target)
			storedDevice(t, m, macA, addressOne, "porch light")
			storedDevice(t, m, macB, addressTwo, "hall plug")
			require.NoError(t, foundAt(m, macNew, addressOne))
			require.NoError(t, foundAt(m, "020000001156", addressTwo))
			third := storedDevice(t, m, "020000001157", "", "cellar")

			null, empty := addressCounts(t, m)
			assert.Equal(t, int64(3), null)
			assert.Zero(t, empty)

			// A change of the whole record keeps it so.
			third.Name = "attic"
			require.NoError(t, m.UpdateDeviceIfVersion(third, third.UpdatedAt))
			null, empty = addressCounts(t, m)
			assert.Equal(t, int64(3), null)
			assert.Zero(t, empty)
		})

		t.Run(target.name+"/a discovery without an address leaves NULL", func(t *testing.T) {
			m := managerOn(t, target)
			for _, device := range []*Device{
				storedDevice(t, m, macA, addressOne, "porch light"),
				storedDevice(t, m, macB, addressTwo, "hall plug"),
			} {
				require.NoError(t, m.UpdateDeviceDiscovery(device.ID, DiscoveryUpdate{
					Type: "Smart Plug", Status: "online", LastSeen: time.Now().Truncate(time.Second),
				}))
			}

			null, empty := addressCounts(t, m)
			assert.Equal(t, int64(2), null)
			assert.Zero(t, empty)
		})

		t.Run(target.name+"/two servers store a swap at once", func(t *testing.T) {
			servers := twoServersOn(t, target)
			storedDevice(t, servers[0], macA, addressOne, "porch light")
			storedDevice(t, servers[0], macB, addressTwo, "hall plug")

			addresses := []string{addressOne, addressTwo}
			for turn := 1; turn <= 20; turn++ {
				wantA, wantB := addresses[turn%2], addresses[(turn+1)%2]
				var both sync.WaitGroup
				var errs [2]error
				both.Add(2)
				go func() { defer both.Done(); errs[0] = foundAt(servers[0], macA, wantA) }()
				go func() { defer both.Done(); errs[1] = foundAt(servers[1], macB, wantB) }()
				both.Wait()

				require.NoError(t, errs[0], "turn %d", turn)
				require.NoError(t, errs[1], "turn %d", turn)
				require.Equal(t, wantA, addressOf(t, servers[0], macA), "turn %d", turn)
				require.Equal(t, wantB, addressOf(t, servers[0], macB), "turn %d", turn)
			}
		})

		t.Run(target.name+"/upgrade from step 11", func(t *testing.T) {
			cfg := target.open(t)
			db := openTarget(t, cfg)
			require.NoError(t, upgradeDatabase(db, testLogger(t), upgradeSteps()[:11], time.Minute))
			execAll(t, db, "INSERT INTO devices (id, ip, mac, type, name, status, settings, template_ids, overrides, desired_config, config_applied, created_at, updated_at) VALUES (3, '', '020000001153', 'SHSW-1', 'no address', 'unknown', '{}', '[]', '{}', '{}', FALSE, '2026-01-01 00:00:00', '2026-01-01 00:00:00')")

			manager, err := NewManagerWithLogger(cfg, testLogger(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = manager.Close() })

			null, empty := addressCounts(t, manager)
			assert.Equal(t, int64(1), null)
			assert.Zero(t, empty)
			assert.Empty(t, reloadDevice(t, manager, 3).IP)
		})
	}
}

// twoServersOn are two servers on one database.
func twoServersOn(t *testing.T, target upgradeTarget) (servers [2]*Manager) {
	t.Helper()
	cfg := target.open(t)
	for i := range servers {
		manager, err := NewManagerWithLogger(cfg, testLogger(t))
		require.NoError(t, err)
		t.Cleanup(func() { _ = manager.Close() })
		servers[i] = manager
	}
	return servers
}

// meanwhile runs do once, after the first read of m that fits: between that read and what follows it.
func meanwhile(t *testing.T, m *Manager, fits func(sql string, rows int64) bool, do func()) {
	t.Helper()
	var once sync.Once
	require.NoError(t, m.GetDB().Callback().Query().After("gorm:query").Register("made-up:meanwhile",
		func(tx *gorm.DB) {
			if fits(tx.Statement.SQL.String(), tx.RowsAffected) {
				once.Do(do)
			}
		}))
}

// Another writer can come between the reads of a discovery and its writes. SQLite lets no second
// writer in there, so these run on the database servers.
func testDeviceAddressMeanwhile(t *testing.T, targets []upgradeTarget) {
	found := func(_ string, rows int64) bool { return rows == 1 }
	for _, target := range targets {
		t.Run(target.name+"/the address moves on while its device is stored", func(t *testing.T) {
			servers := twoServersOn(t, target)
			m, other := servers[0], servers[1]
			first := storedDevice(t, m, macA, addressOne, "porch light")
			second := storedDevice(t, m, macB, addressTwo, "hall plug")
			meanwhile(t, m, found, func() { assert.NoError(t, foundAt(other, macB, addressOne)) })

			require.NoError(t, foundAt(m, macA, addressOne))

			assert.Equal(t, addressOne, reloadDevice(t, m, first.ID).IP)
			assert.Empty(t, reloadDevice(t, m, second.ID).IP)
		})

		t.Run(target.name+"/a record that gets another MAC takes no address", func(t *testing.T) {
			servers := twoServersOn(t, target)
			m, other := servers[0], servers[1]
			edited := storedDevice(t, m, macA, addressOne, "porch light")
			holder := storedDevice(t, m, macB, addressTwo, "hall plug")
			meanwhile(t, m, found, func() {
				assert.NoError(t, other.GetDB().Exec("UPDATE devices SET mac = ? WHERE id = ?", "020000001199", edited.ID).Error)
			})

			require.NoError(t, foundAt(m, macA, addressTwo))

			assert.Equal(t, addressOne, reloadDevice(t, m, edited.ID).IP)
			assert.Equal(t, addressTwo, addressOf(t, m, macA))
			assert.Empty(t, reloadDevice(t, m, holder.ID).IP)
		})

		t.Run(target.name+"/a record added by hand meanwhile is filled in", func(t *testing.T) {
			servers := twoServersOn(t, target)
			m, other := servers[0], servers[1]
			noMAC := func(sql string, _ int64) bool { return strings.Contains(sql, "mac IS NULL") }
			meanwhile(t, m, noMAC, func() {
				assert.NoError(t, other.AddDevice(&Device{
					IP: addressOne, Name: "by hand", Type: "Smart Plug", LastSeen: time.Now().Truncate(time.Second),
				}))
			})

			require.NoError(t, foundAt(m, macNew, addressOne))

			devices, err := m.GetDevices()
			require.NoError(t, err)
			require.Len(t, devices, 1)
			assert.Equal(t, []string{"by hand", macNew, addressOne}, []string{devices[0].Name, devices[0].MAC, devices[0].IP})
		})

		// Each holds its own row when it asks for the other's, so the database ends one of them.
		t.Run(target.name+"/a swap that locks both ways", func(t *testing.T) {
			servers := twoServersOn(t, target)
			storedDevice(t, servers[0], macA, addressOne, "porch light")
			storedDevice(t, servers[0], macB, addressTwo, "hall plug")
			holds := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
			locked := func(sql string, rows int64) bool { return rows == 1 && strings.Contains(sql, "FOR UPDATE") }
			for i := range servers {
				meanwhile(t, servers[i], locked, func() {
					close(holds[i])
					select {
					case <-holds[1-i]:
					case <-time.After(10 * time.Second):
						t.Error("the other server never held its row")
					}
				})
			}

			var both sync.WaitGroup
			var errs [2]error
			both.Add(2)
			go func() { defer both.Done(); errs[0] = foundAt(servers[0], macA, addressTwo) }()
			go func() { defer both.Done(); errs[1] = foundAt(servers[1], macB, addressOne) }()
			both.Wait()

			for i := range holds {
				select {
				case <-holds[i]:
				default:
					t.Errorf("server %d never held its own row", i)
				}
			}
			require.NoError(t, errs[0])
			require.NoError(t, errs[1])
			assert.Equal(t, addressTwo, addressOf(t, servers[0], macA))
			assert.Equal(t, addressOne, addressOf(t, servers[0], macB))
		})
	}
}

func TestDeviceAddress(t *testing.T) { testDeviceAddress(t, sqliteUpgradeTargets()) }

func TestDeviceAddressProviders(t *testing.T) {
	testDeviceAddress(t, serverUpgradeTargets())
	testDeviceAddressMeanwhile(t, serverUpgradeTargets())
}
