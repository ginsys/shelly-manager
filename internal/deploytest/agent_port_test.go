package deploytest

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
)

// The agent's own port in the package (ginsys/shelly-manager#1128).

// agentPortOn is what the second port needs.
func agentPortOn(extra ...map[string]any) map[string]any {
	port := map[string]any{"enabled": true}
	for _, e := range extra {
		port = merge(port, e)
	}
	return map[string]any{"internalTLSSecret": "pod-tls", "agentKeySecret": "agent-key", "agentPort": port}
}

func objects(r Rendered, kind string) map[string]Object {
	out := map[string]Object{}
	for _, o := range r.All() {
		if o.Kind() == kind {
			out[o.Name()] = o
		}
	}
	return out
}

func TestAgentPort(t *testing.T) {
	for name, params := range map[string]map[string]any{
		"with an admin key":    minimal(agentPortOn()),
		"without an admin key": keyless(agentPortOn()),
	} {
		t.Run(name, func(t *testing.T) {
			r := Render(t, params)
			file, _ := settingsMap(t, r).Get("data", "shelly-manager.yaml").(string)
			assert.Contains(t, file, "agent_port: 8081")

			dep := r.Find("Deployment", "shelly-manager")
			require.NotNil(t, dep)
			assert.ElementsMatch(t, []any{
				map[string]any{"name": "http", "containerPort": 8080},
				map[string]any{"name": "agent", "containerPort": 8081},
			}, dep.Get("spec", "template", "spec", "containers", 0, "ports"))

			services := objects(r, "Service")
			require.Len(t, services, 2)
			assert.Equal(t, []any{map[string]any{"name": "http", "port": 8080, "targetPort": "http"}},
				services["shelly-manager"].Get("spec", "ports"), "the first Service never offers the agent's port")
			second := services["shelly-manager-agent"]
			require.NotNil(t, second)
			assert.Equal(t, []any{map[string]any{"name": "agent", "port": 8081, "targetPort": "agent"}}, second.Get("spec", "ports"))
			assert.Equal(t, "ClusterIP", second.Get("spec", "type"))
			assert.Nil(t, second.Get("metadata", "annotations"))
			assert.Equal(t, services["shelly-manager"].Get("spec", "selector"), second.Get("spec", "selector"))

			part := r.Find("Kustomization", "shelly-manager-agent-port")
			require.NotNil(t, part)
			assert.Equal(t, true, part.Get("spec", "prune"), "switching the port off removes the Service")
			assert.Equal(t, []any{map[string]any{"name": "shelly-manager-app"}}, part.Get("spec", "dependsOn"))
		})
	}
}

func TestAgentPortServiceTakesYourTypeAndAnnotations(t *testing.T) {
	r := Render(t, minimal(agentPortOn(map[string]any{
		"serviceType": "LoadBalancer", "annotations": map[string]any{"example.org/pool": "lan"},
	})))
	second := objects(r, "Service")["shelly-manager-agent"]
	require.NotNil(t, second)
	assert.Equal(t, "LoadBalancer", second.Get("spec", "type"))
	assert.Equal(t, "lan", second.Get("metadata", "annotations", "example.org/pool"))
	assert.Nil(t, objects(r, "Service")["shelly-manager"].Get("spec", "type"))
}

// Switched off, nothing of the port is installed.
func TestAgentPortSwitchedOff(t *testing.T) {
	without := Render(t, minimal())
	off := Render(t, minimal(map[string]any{"agentPort": map[string]any{"enabled": false}}))
	assert.Equal(t, without, off)
	// An empty YAML value reads as not set.
	assert.Equal(t, without, Render(t, minimal(map[string]any{"agentPort": map[string]any{"annotations": nil}})))
	assert.Len(t, objects(off, "Service"), 1)
	dep := off.Find("Deployment", "shelly-manager")
	require.NotNil(t, dep)
	assert.Equal(t, []any{map[string]any{"name": "http", "containerPort": 8080}},
		dep.Get("spec", "template", "spec", "containers", 0, "ports"))
	file, _ := settingsMap(t, off).Get("data", "shelly-manager.yaml").(string)
	assert.NotContains(t, file, "agent_port")
}

// With the port on, the agent's pod reaches the server there, and without an admin key only there is it accepted.
func TestAgentPodUsesTheAgentPort(t *testing.T) {
	for name, params := range map[string]map[string]any{
		"with an admin key":    minimal(agentOn, map[string]any{"agentPort": map[string]any{"enabled": true}}),
		"without an admin key": keyless(agentOn, map[string]any{"agentPort": map[string]any{"enabled": true}}),
	} {
		t.Run(name, func(t *testing.T) {
			r := Render(t, params)
			_, _, container := agentPod(t, r)
			assert.Equal(t, "https://shelly-manager-agent."+Namespace+".svc:8081", environment(t, container)["SHELLY_API_URL"])
			part := r.Find("Kustomization", "shelly-manager-agent")
			require.NotNil(t, part)
			assert.Equal(t, []any{map[string]any{"name": "shelly-manager-agent-port"}}, part.Get("spec", "dependsOn"))
		})
	}
}

func TestAgentPortRefusals(t *testing.T) {
	key := map[string]any{"agentKeySecret": "agent-key"}
	tls := map[string]any{"internalTLSSecret": "pod-tls"}
	port := func(values any) map[string]any { return map[string]any{"agentPort": values} }
	on := map[string]any{"enabled": true}
	for _, c := range []struct {
		params map[string]any
		want   string
	}{
		{keyless(agentOn), "agent.enabled: with adminAuth none it needs agentPort.enabled"},
		{keyless(agentOn, port(map[string]any{"enabled": false})), "agent.enabled: with adminAuth none it needs agentPort.enabled"},
		{minimal(tls, port(on)), "agentPort.enabled: needs agentKeySecret"},
		{minimal(key, port(on)), "agentPort.enabled: needs internalTLSSecret"},
		{minimal(key, tls, port(map[string]any{"enabled": "yes"})), "agentPort.enabled: must be true or false"},
		{minimal(agentPortOn(map[string]any{"serviceType": "NodePort"})), "agentPort.serviceType: must be ClusterIP or LoadBalancer"},
		{minimal(agentPortOn(map[string]any{"serviceType": 5})), "agentPort.serviceType: must be text"},
		{minimal(port(map[string]any{"serviceType": "LoadBalancer"})), "agentPort.serviceType: only with agentPort.enabled"},
		{minimal(port(map[string]any{"enabled": false, "annotations": map[string]any{"a": "b"}})), "agentPort.annotations: only with agentPort.enabled"},
		{minimal(agentPortOn(map[string]any{"annotations": "a"})), "agentPort.annotations: must be a set of annotations"},
		{minimal(agentPortOn(map[string]any{"annotations": map[string]any{"a": 1}})), "agentPort.annotations: every value must be text"},
		{minimal(port("on")), "agentPort: must be a set of parameters"},
		{minimal(port(map[string]any{"port": 9000})), "agentPort.port: unknown parameter"},
	} {
		t.Run(c.want, func(t *testing.T) {
			assert.Contains(t, Refusal(t, c.params), c.want)
		})
	}
}

// The settings file of the package, with the keys its Secrets give, passes the server's start checks.
func TestAgentPortSettingsPassTheStartChecks(t *testing.T) {
	for name, c := range map[string]struct {
		params map[string]any
		admin  string
	}{
		"with an admin key":    {minimal(agentPortOn()), "made-up-admin-key"},
		"without an admin key": {keyless(agentPortOn()), ""},
	} {
		t.Run(name, func(t *testing.T) {
			file, _ := settingsMap(t, Render(t, c.params)).Get("data", "shelly-manager.yaml").(string)
			path := filepath.Join(t.TempDir(), "shelly-manager.yaml")
			require.NoError(t, os.WriteFile(path, []byte(file), 0o600))
			cfg, err := config.Load(path)
			require.NoError(t, err)
			cfg.Security.AdminAPIKey, cfg.Security.AgentAPIKey = c.admin, "made-up-agent-key"
			cfg.Security.EncryptionKey = base64.StdEncoding.EncodeToString([]byte("made-up-key-of-32-bytes-for-test"))
			require.NoError(t, errors.Join(cfg.ValidateAdminAuth(), cfg.ValidateAgentEnrolment(),
				cfg.ValidateManagedDeployment(), cfg.ValidateAgentPort()))
			assert.Equal(t, 8081, cfg.Server.AgentPort)
		})
	}
}
