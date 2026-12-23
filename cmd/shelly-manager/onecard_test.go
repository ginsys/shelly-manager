package main

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
)

// The server's own scan and provision commands use the named card too. The server itself needs none.
func TestCommandsThatUseTheCardNeedItsName(t *testing.T) {
	saved := cfg
	t.Cleanup(func() { cfg = saved })

	for _, cmd := range []*cobra.Command{scanAPCmd, provisionCmd} {
		t.Run(cmd.Name(), func(t *testing.T) {
			require.NotNil(t, cmd.PreRunE, "nothing checks the card before the command runs")

			cfg = &config.Config{}
			err := cmd.PreRunE(cmd, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "network.interface")

			cfg.Network.Interface = "wlan1"
			assert.NoError(t, cmd.PreRunE(cmd, nil))
		})
	}
	assert.Nil(t, serverCmd.PreRunE, "the server starts with no card named")
}
