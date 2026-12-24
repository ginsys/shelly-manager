package deploytest

import (
	"path"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// With a pod certificate the server speaks only HTTPS, so a probe that stays on HTTP, or that asks another
// port, restarts a healthy server, and a certificate path outside the mount stops its start.
func TestPodCertificate(t *testing.T) {
	seen := 0
	for _, c := range installations() {
		if c.params["internalTLSSecret"] == nil {
			continue
		}
		seen++
		t.Run(c.name, func(t *testing.T) {
			r := Render(t, c.params)
			var settings struct {
				Server struct {
					Port int `yaml:"port"`
					TLS  struct {
						CertFile string `yaml:"cert_file"`
						KeyFile  string `yaml:"key_file"`
					} `yaml:"tls"`
				} `yaml:"server"`
			}
			text, _ := settingsMap(t, r).Get("data", "shelly-manager.yaml").(string)
			require.NoError(t, yaml.Unmarshal([]byte(text), &settings))

			container := Object(r.Find("Deployment", "shelly-manager").Get("spec", "template", "spec", "containers", 0).(map[string]any))
			ports := map[any]any{}
			list, _ := container.Get("ports").([]any)
			for _, p := range list {
				port := Object(p.(map[string]any))
				ports[port.Get("name")] = port.Get("containerPort")
			}
			for _, probe := range []string{"startupProbe", "livenessProbe", "readinessProbe"} {
				assert.Equal(t, "HTTPS", container.Get(probe, "httpGet", "scheme"), probe)
				assert.Equal(t, settings.Server.Port, ports[container.Get(probe, "httpGet", "port")], "%s: the port the server listens on", probe)
			}

			var mounted string
			mounts, _ := container.Get("volumeMounts").([]any)
			for _, m := range mounts {
				if mount := Object(m.(map[string]any)); mount.Get("name") == "tls" {
					mounted, _ = mount.Get("mountPath").(string)
				}
			}
			require.NotEmpty(t, mounted, "the certificate is not mounted")
			var secret any
			volumes, _ := r.Find("Deployment", "shelly-manager").Get("spec", "template", "spec", "volumes").([]any)
			for _, v := range volumes {
				if volume := Object(v.(map[string]any)); volume.Get("name") == "tls" {
					secret = volume.Get("secret", "secretName")
				}
			}
			assert.Equal(t, c.params["internalTLSSecret"], secret, "the certificate comes from another Secret")
			assert.Equal(t, path.Join(mounted, "tls.crt"), settings.Server.TLS.CertFile)
			assert.Equal(t, path.Join(mounted, "tls.key"), settings.Server.TLS.KeyFile)
		})
	}
	require.GreaterOrEqual(t, seen, 3, "installations with a pod certificate")
}
