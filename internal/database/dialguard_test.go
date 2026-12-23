package database

import (
	"os"
	"testing"

	"github.com/ginsys/shelly-manager/internal/testutil/dialguard"
)

// The test mode of the security validation makes SQLite hold its file for one connection, and the
// tests here open several.
func TestMain(m *testing.M) {
	_ = os.Unsetenv("SHELLY_SECURITY_VALIDATION_TEST_MODE")
	dialguard.Main(m)
}
