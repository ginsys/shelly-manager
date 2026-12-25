package deploytest

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func agentPod(t *testing.T, r Rendered) (set, pod, container Object) {
	t.Helper()
	set = r.Find("StatefulSet", "shelly-agent")
	require.NotNil(t, set, "the agent's StatefulSet")
	pod = Object(set.Get("spec", "template", "spec").(map[string]any))
	require.Len(t, pod["containers"], 1)
	return set, pod, Object(pod.Get("containers", 0).(map[string]any))
}

func environment(t *testing.T, container Object) map[string]string {
	t.Helper()
	out := map[string]string{}
	list, _ := container.Get("env").([]any)
	for _, e := range list {
		entry := e.(map[string]any)
		name, _ := entry["name"].(string)
		value, ok := entry["value"].(string)
		require.True(t, ok, "%s: the agent takes its secrets as files", name)
		out[name] = value
	}
	return out
}

// The agent's pod: one at most, on the named node's network and D-Bus, with no right it does not need, and
// its secrets as files.
func TestAgentPod(t *testing.T) {
	r := Render(t, minimal(agentOn))
	set, pod, container := agentPod(t, r)

	// A StatefulSet makes the next pod only when the old one is gone, also after somebody deleted it. Parallel
	// lets a corrected template replace a pod that never became ready.
	assert.Equal(t, 1, set.Get("spec", "replicas"))
	assert.Equal(t, "Parallel", set.Get("spec", "podManagementPolicy"))
	assert.Nil(t, set.Get("spec", "updateStrategy"))

	assert.Equal(t, true, pod["hostNetwork"])
	assert.Equal(t, "ClusterFirstWithHostNet", pod["dnsPolicy"], "the server's name must resolve on the host's network")
	assert.Equal(t, true, pod["hostUsers"], "the node's D-Bus must see uid 10001")
	assert.Equal(t, false, pod["automountServiceAccountToken"])
	assert.Equal(t, map[string]any{"kubernetes.io/hostname": "pi"}, pod["nodeSelector"])
	assert.Equal(t, map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "fsGroup": 10001,
		"seccompProfile": map[string]any{"type": "RuntimeDefault"}}, pod["securityContext"])
	for _, key := range []string{"hostPID", "hostIPC", "initContainers", "serviceAccountName", "imagePullSecrets"} {
		assert.Nil(t, pod[key], key)
	}
	assert.Equal(t, map[string]any{
		"allowPrivilegeEscalation": false,
		"readOnlyRootFilesystem":   true,
		"capabilities":             map[string]any{"drop": []any{"ALL"}},
	}, container["securityContext"])
	for _, probe := range []string{"startupProbe", "livenessProbe", "readinessProbe"} {
		assert.Nil(t, container[probe], "%s: each status call scans with the card", probe)
	}
	assert.Equal(t, "ghcr.io/ginsys/shelly-provisioner:v0.0.0", container["image"])
	assert.Equal(t, map[string]any{
		"requests": map[string]any{"memory": "128Mi", "cpu": "100m"},
		"limits":   map[string]any{"memory": "256Mi", "cpu": "250m"},
	}, container["resources"])
	assert.Equal(t, map[string]string{
		"SHELLY_API_URL":                      "https://shelly-manager." + Namespace + ".svc:8080",
		"SHELLY_NETWORK_INTERFACE":            "wlan1",
		"SHELLY_PROVISIONING_ENROLMENT":       "strict",
		"SHELLY_API_KEY_FILE":                 "/run/secrets/agent-api-key",
		"SHELLY_PROVISIONING_AGENT_SEED_FILE": "/run/secrets/agent-seed",
		"SSL_CERT_FILE":                       "/run/secrets/ca.crt",
	}, environment(t, container))

	assert.Equal(t, []any{
		map[string]any{"name": "dbus", "mountPath": "/run/dbus/system_bus_socket"},
		map[string]any{"name": "secrets", "mountPath": "/run/secrets", "readOnly": true},
	}, container["volumeMounts"])
	key := func(kind, name, key string) map[string]any {
		return map[string]any{kind: map[string]any{"name": name, "items": []any{map[string]any{"key": key, "path": key}}}}
	}
	assert.ElementsMatch(t, []any{
		map[string]any{"name": "dbus", "hostPath": map[string]any{"path": "/run/dbus/system_bus_socket", "type": "Socket"}},
		map[string]any{"name": "secrets", "projected": map[string]any{"defaultMode": 0o440, "sources": []any{
			key("secret", "agent-key", "agent-api-key"),
			key("secret", "agent-seed", "agent-seed"),
			key("configMap", "pod-ca", "ca.crt"),
		}}},
	}, pod["volumes"])

	parts := r.Parts["shelly-manager-agent"]
	require.Len(t, parts, 1, "the agent part holds its pod and nothing else")
	assert.Equal(t, "StatefulSet", parts[0].Kind())
	assert.Equal(t, "shelly-agent", parts[0].Name())
	// Not waited for: a node without NetworkManager must not fail an installation or block an upgrade.
	part := r.Find("Kustomization", "shelly-manager-agent")
	require.NotNil(t, part)
	assert.Equal(t, false, part.Get("spec", "wait"))
	assert.Equal(t, true, part.Get("spec", "prune"), "switching the agent off removes it")
	assert.Equal(t, []any{map[string]any{"name": "shelly-manager-app"}}, part.Get("spec", "dependsOn"))
	assert.Nil(t, part.Get("spec", "healthChecks"))

	// The server takes the same key from the same Secret.
	env, _ := r.Find("Deployment", "shelly-manager").Get("spec", "template", "spec", "containers", 0, "env").([]any)
	assert.Contains(t, env, map[string]any{"name": "SHELLY_SECURITY_AGENT_API_KEY",
		"valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": "agent-key", "key": "agent-api-key"}}})
}

func TestAgentPodTakesYourImageAndSizes(t *testing.T) {
	r := RenderIn(t, "home", minimal(agentOn, map[string]any{
		"imagePullSecret": "registry",
		"images":          map[string]any{"agent": "registry.local/agent:1"},
		"resources": map[string]any{"agent": map[string]any{
			"limits": map[string]any{"memory": "512Mi"}, "requests": map[string]any{"cpu": "20m"},
		}},
	}))
	_, pod, container := agentPod(t, r)
	assert.Equal(t, "registry.local/agent:1", container["image"])
	assert.Equal(t, []any{map[string]any{"name": "registry"}}, pod["imagePullSecrets"])
	// What you set replaces that one value; the others stay as the package has them.
	assert.Equal(t, map[string]any{
		"requests": map[string]any{"memory": "128Mi", "cpu": "20m"},
		"limits":   map[string]any{"memory": "512Mi", "cpu": "250m"},
	}, container["resources"])
	assert.Equal(t, "https://shelly-manager.home.svc:8080", environment(t, container)["SHELLY_API_URL"])
}

func TestAgentPodTakesYourNodeCardAndSeed(t *testing.T) {
	r := Render(t, minimal(agentOn, map[string]any{"agent": map[string]any{
		"enabled": true, "nodeSelector": map[string]any{"wifi": "yes"}, "interface": "wlp2s0", "seedSecret": "other-seed",
	}}))
	_, pod, container := agentPod(t, r)
	assert.Equal(t, map[string]any{"wifi": "yes"}, pod["nodeSelector"])
	assert.Equal(t, "wlp2s0", environment(t, container)["SHELLY_NETWORK_INTERFACE"])
	var seeds []any
	volumes, _ := pod["volumes"].([]any)
	for _, v := range volumes {
		sources, _ := Object(v.(map[string]any)).Get("projected", "sources").([]any)
		for _, s := range sources {
			if source := Object(s.(map[string]any)); source.Get("secret", "items", 0, "key") == "agent-seed" {
				seeds = append(seeds, source.Get("secret", "name"))
			}
		}
	}
	assert.Equal(t, []any{"other-seed"}, seeds)
}

// Switching the agent off is one value: the other agent values may stay, and nothing but the agent changes.
func TestAgentSwitchedOff(t *testing.T) {
	on := Render(t, minimal(agentOn))
	off := Render(t, minimal(agentOn, map[string]any{"agent": map[string]any{
		"enabled": false, "nodeSelector": map[string]any{"kubernetes.io/hostname": "pi"}, "interface": "wlan1", "seedSecret": "agent-seed",
	}}))
	require.NotNil(t, on.Find("StatefulSet", ""))
	assert.Nil(t, off.Find("StatefulSet", ""))

	delete(on.Parts, "shelly-manager-agent")
	assert.Equal(t, on.Parts, off.Parts)
	var others []Object
	for _, o := range on.Flux {
		if o.Name() != "shelly-manager-agent" {
			others = append(others, o)
		}
	}
	assert.Equal(t, others, off.Flux)
}

// Where the two ways to run the agent must agree, the pod is held against the Compose file.
func TestAgentPodAgreesWithCompose(t *testing.T) {
	docker := filepath.Join(Dir(), "..", "docker")
	file, err := os.ReadFile(filepath.Join(docker, "agent", "compose.yaml"))
	require.NoError(t, err)
	var compose struct {
		Services struct {
			Agent struct {
				NetworkMode     string            `yaml:"network_mode"`
				CapDrop         []any             `yaml:"cap_drop"`
				SecurityOpt     []string          `yaml:"security_opt"`
				StopGracePeriod string            `yaml:"stop_grace_period"`
				Environment     map[string]string `yaml:"environment"`
				Secrets         []string          `yaml:"secrets"`
				Volumes         []string          `yaml:"volumes"`
			} `yaml:"agent"`
		} `yaml:"services"`
	}
	require.NoError(t, yaml.Unmarshal(file, &compose))
	agent := compose.Services.Agent

	_, pod, container := agentPod(t, Render(t, minimal(agentOn)))

	dockerfile, err := os.ReadFile(filepath.Join(docker, "Dockerfile.provisioner"))
	require.NoError(t, err)
	uid := regexp.MustCompile(`useradd --uid (\d+)`).FindSubmatch(dockerfile)
	require.NotNil(t, uid)
	user, err := strconv.Atoi(string(uid[1]))
	require.NoError(t, err)
	assert.Equal(t, user, pod.Get("securityContext", "runAsUser"), "the image's user")

	grace, err := time.ParseDuration(agent.StopGracePeriod)
	require.NoError(t, err)
	assert.Equal(t, int(grace.Seconds()), pod["terminationGracePeriodSeconds"], "stop time")
	assert.Equal(t, agent.NetworkMode == "host", pod["hostNetwork"])
	assert.Equal(t, agent.CapDrop, container.Get("securityContext", "capabilities", "drop"))
	assert.Contains(t, agent.SecurityOpt, "no-new-privileges:true")
	assert.Equal(t, false, container.Get("securityContext", "allowPrivilegeEscalation"))

	env := environment(t, container)
	for name, value := range agent.Environment {
		require.Contains(t, env, name)
		if !strings.Contains(value, "${") {
			assert.Equal(t, value, env[name], name)
		}
	}
	// The private CA is a commented line in the Compose file; the pod always has one.
	ca := regexp.MustCompile(`(?m)^\s*# SSL_CERT_FILE: (\S+)`).FindSubmatch(file)
	require.NotNil(t, ca)
	assert.Equal(t, string(ca[1]), env["SSL_CERT_FILE"])
	assert.Len(t, env, len(agent.Environment)+1, "a setting one of the two has and the other has not")

	volume := func(name string) Object {
		volumes, _ := pod["volumes"].([]any)
		for _, v := range volumes {
			if v.(map[string]any)["name"] == name {
				return Object(v.(map[string]any))
			}
		}
		require.FailNow(t, "no volume", name)
		return nil
	}
	require.Len(t, agent.Volumes, 1)
	host, inside, _ := strings.Cut(agent.Volumes[0], ":")
	assert.Equal(t, host, volume("dbus").Get("hostPath", "path"))
	assert.Equal(t, inside, container.Get("volumeMounts", 0, "mountPath"))

	require.NotEmpty(t, agent.Secrets)
	sources, _ := volume("secrets").Get("projected", "sources").([]any)
	for _, name := range agent.Secrets {
		var found bool
		for _, s := range sources {
			found = found || Object(s.(map[string]any)).Get("secret", "items", 0, "path") == name
		}
		assert.True(t, found, "no file %s", name)
		assert.Contains(t, env, envFor(agent.Environment, path.Join("/run/secrets", name)), "no setting reads %s", name)
	}
}

func envFor(environment map[string]string, value string) string {
	for name, v := range environment {
		if v == value {
			return name
		}
	}
	return ""
}
