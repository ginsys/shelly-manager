package sync

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// ISC dhcpd takes a hardware address with colons only.
func TestGenerateDHCPConfig_WritesTheMACWithColons(t *testing.T) {
	config := generateDHCPConfig([]interface{}{
		map[string]interface{}{"mac": "68C63A001025", "ip": "192.0.2.25", "hostname": "plug"},
	})

	assert.Contains(t, config, "hardware ethernet 68:C6:3A:00:10:25;")
}
