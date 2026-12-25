package database

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// An older server may save another MAC while step 6 runs: PostgreSQL and MySQL take no lock on the
// rows the step reads. The step must not put the one that it read back over it, also where the two
// differ only in what MySQL's collation passes over.
func testMACSavedMeanwhile(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		for name, saved := range map[string]string{"another MAC": "11:22:33:44:55:66", "an accent": "áa:bb:cc:dd:ee:01"} {
			t.Run(target.name+"/"+name, func(t *testing.T) {
				cfg := target.open(t)
				startOnce(t, cfg)
				db := openTarget(t, cfg)
				require.NoError(t, db.Exec(typedDevice(1, "aa:bb:cc:dd:ee:01")).Error)
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:older_server", func(tx *gorm.DB) {
					require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE devices SET mac = ? WHERE id = 1", saved).Error)
				}))

				logFile := filepath.Join(t.TempDir(), "upgrade.log")
				logger, err := logging.New(logging.Config{Output: logFile})
				require.NoError(t, err)

				require.NoError(t, storeMACsInOneForm(db, logger))

				var mac string
				require.NoError(t, db.Raw("SELECT mac FROM devices WHERE id = 1").Scan(&mac).Error)
				assert.Equal(t, saved, mac)
				log, err := os.ReadFile(logFile)
				require.NoError(t, err)
				assert.Regexp(t, macNotRewritten+`.*device_id\W+1\b`, string(log))
				assert.NotContains(t, string(log), saved, "the line names a MAC address")
				assert.NotContains(t, string(log), "ee:01", "the line names a MAC address")
			})
		}
	}
}

func TestUpgrade_StoredMACFormKeepsAMACSavedMeanwhile(t *testing.T) {
	testMACSavedMeanwhile(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_StoredMACFormKeepsAMACSavedMeanwhile(t *testing.T) {
	testMACSavedMeanwhile(t, serverUpgradeTargets())
}

// Step 5 keeps the character set of the column, which need not be the connection's: MySQL then holds
// other bytes for the same text.
func TestUpgradeProviders_StoredMACFormUTF16Column(t *testing.T) {
	cfg := serverUpgradeTargets()[1].open(t) // MySQL
	startOnce(t, cfg)
	db := openTarget(t, cfg)
	require.NoError(t, db.Exec("ALTER TABLE devices MODIFY mac varchar(191) CHARACTER SET utf16 COLLATE utf16_general_ci NULL").Error)
	for i, mac := range []string{"aa:bb:cc:dd:ee:01", "AABBCCDDEE02", "aa:bb:cc:dd:ee:02"} {
		require.NoError(t, db.Exec(typedDevice(i+1, mac)).Error)
	}

	require.NoError(t, storeMACsInOneForm(db, logging.GetDefault()))

	var macs []string
	require.NoError(t, db.Raw("SELECT mac FROM devices ORDER BY id").Scan(&macs).Error)
	// The third row is the second device in another form, so it stays as it is.
	assert.Equal(t, []string{"AABBCCDDEE01", "AABBCCDDEE02", "aa:bb:cc:dd:ee:02"}, macs)
}

// typedDevice is a device row whose MAC is stored as a person typed it.
func typedDevice(id int, mac string) string {
	return fmt.Sprintf("INSERT INTO devices (id, ip, mac, type, name, status, settings, template_ids, overrides, desired_config, config_applied, created_at, updated_at) VALUES (%d, '192.0.2.%d', '%s', 'SHSW-1', 'by hand', 'unknown', '{}', '[]', '{}', '{}', FALSE, '2026-01-01 00:00:00', '2026-01-01 00:00:00')", id, id, mac)
}

const (
	oneMACTwice     = "Two devices have one MAC address"
	macNotRewritten = "The MAC address of a device was not rewritten"
)

// The upgrade writes every typed MAC in the stored form (ginsys/shelly-manager#1025). Two rows that
// turn out to be one device both stay, and the log names them.
func testMACFormUpgrade(t *testing.T, targets []upgradeTarget) {
	typed := []string{
		typedDevice(3, "aa:bb:cc:dd:ee:01"),
		typedDevice(4, "AA-BB-CC-DD-EE-02"),
		typedDevice(5, "not a mac"),
		typedDevice(6, "68C63A001025"),
		typedDevice(7, "AA:BB:CC:DD:EE:03"), // 8 holds its stored form already
		typedDevice(8, "AABBCCDDEE03"),
		typedDevice(9, "aa:bb:cc:dd:ee:04"), // two typed forms of one device
		typedDevice(10, "AA-BB-CC-DD-EE-04"),
	}
	upgraded := map[uint]string{
		3: "AABBCCDDEE01", 4: "AABBCCDDEE02", 5: "not a mac", 6: "68C63A001025",
		7: "AA:BB:CC:DD:EE:03", 8: "AABBCCDDEE03", 9: "AABBCCDDEE04", 10: "AA-BB-CC-DD-EE-04",
	}
	check := func(t *testing.T, rows []deviceRows) {
		t.Helper()
		got := map[uint]string{}
		for _, row := range rows {
			if _, ok := upgraded[row.ID]; ok {
				got[row.ID] = row.MAC
			}
		}
		assert.Equal(t, upgraded, got)
	}
	logged := func(log string, first, second int) bool {
		for _, line := range strings.Split(log, "\n") {
			if strings.Contains(line, oneMACTwice) &&
				regexp.MustCompile(fmt.Sprintf(`device_id\W+%d\b`, first)).MatchString(line) &&
				regexp.MustCompile(fmt.Sprintf(`other_id\W+%d\b`, second)).MatchString(line) {
				assert.NotContains(t, line, "192.0.2.", "the line names an address")
				return true
			}
		}
		return false
	}

	for _, target := range targets {
		configured := false
		t.Run(target.name+"/typed forms", func(t *testing.T) {
			cfg := target.open(t)
			configured = true
			makeStepFourDatabase(t, cfg, typed...)
			before := countDevices(t, cfg)

			log := startOnce(t, cfg)

			rows := eachDevice(t, cfg)
			check(t, rows)
			assert.Equal(t, before, countDevices(t, cfg))
			assert.True(t, logged(log, 7, 8), "no line for devices 7 and 8:\n%s", lastLines(log))
			assert.True(t, logged(log, 10, 9), "no line for devices 10 and 9:\n%s", lastLines(log))
			assert.NotContains(t, log, macNotRewritten)
			assert.Empty(t, schemaStatement.FindAllString(startOnce(t, cfg), -1), "the second start changes the schema")
			assert.Equal(t, rows, eachDevice(t, cfg))
			assertEveryStepRecordedOnce(t, cfg)
		})
		if !configured {
			continue // no such database here: the subtest was skipped, and so would every cut be
		}

		// The upgrade is cut before each statement that writes, and the next start finishes it.
		last := 0
		for write, killed := 1, true; killed; write++ {
			t.Run(fmt.Sprintf("%s/killed before write %d", target.name, write), func(t *testing.T) {
				cfg := target.open(t)
				makeStepFourDatabase(t, cfg, typed...)
				if killed = wasKilled(t, upgradeChild{Config: cfg, KillWrite: write}); !killed {
					return
				}
				startOnce(t, cfg)

				check(t, eachDevice(t, cfg))
				assertEveryStepRecordedOnce(t, cfg)
			})
			if t.Failed() {
				return
			}
			if killed {
				last = write
			}
		}
		assert.Greater(t, last, 3, "%s: the cuts did not reach the three rewrites of step 6", target.name)
	}
}

func TestUpgrade_StoredMACForm(t *testing.T) {
	testMACFormUpgrade(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_StoredMACForm(t *testing.T) {
	testMACFormUpgrade(t, serverUpgradeTargets())
}
