package configuration

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An older device stores one host:port string. A port in the server text and a separate port would
// be written as host:port:port, and one of the two would be lost, so the apply is refused before
// anything is written, also where the two are equal. The settings table offers no port box beside
// such a server.
func TestApplyDesiredConfig_Gen1RefusesAPortBesideAServerWithAPort(t *testing.T) {
	for name, port := range map[string]int{"another port": 1883, "the same port": 1884} {
		t.Run(name, func(t *testing.T) {
			svc, repo := newServiceWithDesiredName(t, "tv-office")
			mqtt := &MQTTConfiguration{Server: StringPtr("broker.test:1884"), Port: IntPtr(port)}
			setDesired(t, repo, &DeviceConfiguration{MQTT: mqtt, System: mergeName(nil)})
			dev := newFakeGen1Device()

			_, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")

			require.Error(t, err)
			assert.Contains(t, err.Error(), "mqtt.port")
			assert.Equal(t, 0, dev.setCalls, "the supported name must not be written either")
		})
	}
}
