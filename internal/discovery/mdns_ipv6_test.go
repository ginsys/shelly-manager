package discovery

import (
	"net"
	"testing"

	"github.com/hashicorp/mdns"
	"github.com/stretchr/testify/assert"
)

// An mDNS answer may carry an IPv6 address, which is never probed. The host name is still looked up.
func TestMDNSAddressIsIPv4Only(t *testing.T) {
	scanner := &MDNSScanner{}
	v6 := net.ParseIP("2001:db8::1")

	assert.Empty(t, scanner.getBestIP(&mdns.ServiceEntry{AddrV6: v6}))
	assert.Equal(t, "127.0.0.1", scanner.getBestIP(&mdns.ServiceEntry{AddrV6: v6, Host: "localhost"}))
}
