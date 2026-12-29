package main

import (
	"os"
	"strings"
	"testing"

	"github.com/ginsys/shelly-manager/internal/testutil/dialguard"
)

// noSearchByItself keeps a server that a test starts from searching by itself. The servers inherit
// it from the test process; one that is given its own environment gets it there.
const noSearchByItself = "SHELLY_DISCOVERY_AUTOMATIC=false"

func TestMain(m *testing.M) {
	name, value, _ := strings.Cut(noSearchByItself, "=")
	if err := os.Setenv(name, value); err != nil {
		panic(err)
	}
	dialguard.Main(m)
}
