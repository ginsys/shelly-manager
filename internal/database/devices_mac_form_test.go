package database

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// typedDevice is a device row whose MAC is stored as a person typed it.
func typedDevice(id int, mac string) string {
	return fmt.Sprintf("INSERT INTO devices (id, ip, mac, type, name, status, settings, template_ids, overrides, desired_config, config_applied, created_at, updated_at) VALUES (%d, '192.0.2.%d', '%s', 'SHSW-1', 'by hand', 'unknown', '{}', '[]', '{}', '{}', FALSE, '2026-01-01 00:00:00', '2026-01-01 00:00:00')", id, id, mac)
}

const oneMACTwice = "Two devices have one MAC address"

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
