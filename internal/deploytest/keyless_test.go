package deploytest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// keyless is the smallest installation that runs without an admin key.
func keyless(extra ...map[string]any) map[string]any {
	params := without(minimal(extra...), "adminKeySecret")
	params["adminAuth"] = "none"
	return params
}

// With adminAuth none the server gets no admin key, and its settings file says that there is none.
func TestKeylessInstallation(t *testing.T) {
	for name, params := range map[string]map[string]any{
		"the smallest":                 keyless(),
		"a route and metrics":          keyless(gatewayRoute, metricsOn),
		"postgresql, created, ingress": keyless(db(inCluster), ingressRoute),
		"the word key":                 minimal(with("adminAuth", "key")),
	} {
		t.Run(name, func(t *testing.T) {
			r := Render(t, params)
			dep := r.Find("Deployment", "shelly-manager")
			require.NotNil(t, dep)
			containers, _ := dep.Get("spec", "template", "spec", "containers").([]any)
			require.Len(t, containers, 1)
			env, _ := containers[0].(map[string]any)["env"].([]any)
			var names []string
			for _, e := range env {
				names = append(names, e.(map[string]any)["name"].(string))
			}
			file, _ := settingsMap(t, r).Get("data", "shelly-manager.yaml").(string)
			if params["adminAuth"] == "none" {
				assert.NotContains(t, names, "SHELLY_SECURITY_ADMIN_API_KEY")
				assert.Contains(t, file, "admin_auth: none")
				assert.Contains(t, file, "managed_deployment: true")
			} else {
				assert.Contains(t, names, "SHELLY_SECURITY_ADMIN_API_KEY")
				assert.NotContains(t, file, "admin_auth")
			}
		})
	}
}

// Nothing opens by accident: only the word none does it, and it goes with nothing that needs a key.
func TestKeylessRefusals(t *testing.T) {
	for _, c := range []struct {
		params map[string]any
		want   string
	}{
		{without(minimal(), "adminKeySecret"), "adminKeySecret: required"},
		{without(minimal(with("adminAuth", "key")), "adminKeySecret"), "adminKeySecret: required"},
		{without(minimal(with("adminAuth", "off")), "adminKeySecret"), "adminAuth: must be key or none"},
		{without(minimal(with("adminAuth", "None")), "adminKeySecret"), "adminAuth: must be key or none"},
		{without(minimal(with("adminAuth", "")), "adminKeySecret"), "adminAuth: must not be empty"},
		{without(minimal(with("adminAuth", false)), "adminKeySecret"), "adminAuth: must be text"},
		{minimal(with("adminAuth", "none")), "adminKeySecret: not with adminAuth none"},
		{merge(keyless(), with("adminKeySecret", "")), "adminKeySecret: must not be empty"},
		{keyless(agentOn), "agent.enabled: with adminAuth none it needs agentPort.enabled"},
		// Without an admin key the passwords still need their key.
		{without(keyless(), "encryptionKeySecret"), "encryptionKeySecret: required"},
	} {
		t.Run(c.want, func(t *testing.T) {
			assert.Contains(t, Refusal(t, c.params), c.want)
		})
	}
}
