package deploytest

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every option renders, alone and combined, and gives the parts, pods, replacement method and volume it must.
func TestEveryOptionRenders(t *testing.T) {
	for _, c := range installations() {
		t.Run(c.name, func(t *testing.T) {
			r := Render(t, c.params)

			var parts []string
			for name := range r.Parts {
				parts = append(parts, strings.TrimPrefix(name, "shelly-manager-"))
			}
			slices.Sort(parts)
			assert.Equal(t, c.parts, parts)

			dep := r.Find("Deployment", "shelly-manager")
			require.NotNil(t, dep)
			assert.Equal(t, c.replicas, dep.Get("spec", "replicas"))
			want := map[string]any{"type": c.strategy}
			if c.strategy == rolling {
				want["rollingUpdate"] = map[string]any{"maxSurge": 1, "maxUnavailable": 0}
			}
			assert.Equal(t, want, dep.Get("spec", "strategy"))
			// "stopped" stops the server only: an agent keeps its one pod.
			if agent := r.Find("StatefulSet", "shelly-agent"); agent != nil {
				assert.Equal(t, 1, agent.Get("spec", "replicas"))
			}

			data := volume(t, dep, "data")
			if c.volume == "claim" {
				assert.Equal(t, map[string]any{"name": "data", "persistentVolumeClaim": map[string]any{"claimName": "shelly-manager-data"}}, data)
				assert.NotNil(t, r.Find("PersistentVolumeClaim", "shelly-manager-data"))
			} else {
				assert.Equal(t, map[string]any{"name": "data", "emptyDir": map[string]any{}}, data)
				assert.Nil(t, r.Find("PersistentVolumeClaim", ""))
			}
			assert.Equal(t, c.pdb, r.Find("PodDisruptionBudget", "") != nil, "PodDisruptionBudget")
			monitor := r.Find("ServiceMonitor", "")
			assert.Equal(t, c.monitor, monitor != nil, "ServiceMonitor")
			if monitor != nil {
				assert.Equal(t, []any{scrape(c.params)}, monitor.Get("spec", "endpoints"))
			}

			// Every pod mounts the settings file the ResourceSet made for this release.
			settings := settingsMap(t, r)
			assert.Equal(t, settings.Name(), volume(t, dep, "settings")["configMap"].(map[string]any)["name"])
		})
	}
}

// scrape is how Prometheus must reach the server: with the metrics key, and with a pod certificate over
// HTTPS that it checks.
func scrape(params map[string]any) map[string]any {
	endpoint := map[string]any{
		"port":          "http",
		"path":          "/api/v1/metrics/prometheus",
		"authorization": map[string]any{"credentials": map[string]any{"name": "metrics", "key": "metrics-api-key"}},
	}
	if params["internalTLSSecret"] != nil {
		endpoint["scheme"] = "https"
		endpoint["tlsConfig"] = map[string]any{
			"serverName": "shelly-manager." + Namespace + ".svc",
			"ca":         map[string]any{"configMap": map[string]any{"name": "pod-ca", "key": "ca.crt"}},
		}
	}
	return endpoint
}

// A namespace whose name YAML reads as another type stays text.
func TestNamespaceStaysText(t *testing.T) {
	r := RenderIn(t, "true", minimal(db(inCluster), gatewayRoute))
	for _, o := range r.Flux {
		assert.Equal(t, "true", o.Get("metadata", "namespace"), "%s %s", o.Kind(), o.Name())
		if o.Kind() == "Kustomization" {
			assert.Equal(t, "true", o.Get("spec", "targetNamespace"), o.Name())
		}
	}
}

func volume(t *testing.T, dep Object, name string) map[string]any {
	t.Helper()
	volumes, _ := dep.Get("spec", "template", "spec", "volumes").([]any)
	for _, v := range volumes {
		if m := v.(map[string]any); m["name"] == name {
			return m
		}
	}
	t.Fatalf("the Deployment has no volume %s", name)
	return nil
}

func settingsMap(t *testing.T, r Rendered) Object {
	t.Helper()
	cm := r.Find("ConfigMap", "")
	require.NotNil(t, cm, "settings ConfigMap")
	require.Regexp(t, `^shelly-manager-settings-v[0-9]+\.[0-9]+\.[0-9]+-[0-9a-f]{10}$`, cm.Name())
	return cm
}

// The ResourceSet waits for the whole installation before it removes old objects: everything is in the
// first step, and the last step renders nothing. The parts wait for each other.
func TestStepsAndOrder(t *testing.T) {
	r := Render(t, minimal(db(inCluster), gatewayRoute, agentOn))

	needs := map[string][]string{}
	for _, o := range r.Flux {
		if o.Kind() != "Kustomization" {
			continue
		}
		deps, _ := o.Get("spec", "dependsOn").([]any)
		for _, d := range deps {
			needs[o.Name()] = append(needs[o.Name()], d.(map[string]any)["name"].(string))
		}
		assert.Equal(t, "shelly-manager-v0.0.0", o.Get("spec", "sourceRef", "name"), o.Name())
		assert.Equal(t, "shelly-manager-reconciler", o.Get("spec", "serviceAccountName"), o.Name())
		assert.Equal(t, Namespace, o.Get("spec", "targetNamespace"), o.Name())
		kept := o.Name() == "shelly-manager-storage" || o.Name() == "shelly-manager-database"
		assert.Equal(t, !kept, o.Get("spec", "prune"), "%s: prune", o.Name())
		// The kept parts are not waited for: the volume binds late, and the Cluster is named instead. Nor is the
		// agent: its node may be without what it needs.
		assert.Equal(t, !kept && o.Name() != "shelly-manager-agent", o.Get("spec", "wait"), "%s: wait", o.Name())
	}
	assert.Equal(t, map[string][]string{
		"shelly-manager-agent": {"shelly-manager-app"},
		"shelly-manager-app":   {"shelly-manager-database"},
		"shelly-manager-route": {"shelly-manager-app"},
	}, needs)

	sqlite := Render(t, minimal())
	storage := sqlite.Find("Kustomization", "shelly-manager-storage")
	require.NotNil(t, storage)
	assert.Equal(t, false, storage.Get("spec", "wait"), "a volume bound on first use must not block the app")
	assert.Equal(t, false, storage.Get("spec", "prune"), "Flux must never delete the volume")

	set := Rendered{Flux: plain(t, "install")}.Find("ResourceSet", "")
	require.NotNil(t, set)
	assert.Equal(t, true, set.Get("spec", "wait"))
	steps, _ := set.Get("spec", "steps").([]any)
	require.Len(t, steps, 2)
	assert.Equal(t, "install", Object(steps[0].(map[string]any)).Get("name"))
	assert.Equal(t, "done", Object(steps[1].(map[string]any)).Get("name"))
	last, _ := Object(steps[1].(map[string]any)).Get("resourcesTemplate").(string)
	assert.Empty(t, Documents(t, []byte(last)), "the last step makes nothing")
}

// The version stands in one place, and both downloads are checked for the release workflow's signature.
func TestSecondSource(t *testing.T) {
	src := Render(t, minimal()).Find("OCIRepository", "shelly-manager-v0.0.0")
	require.NotNil(t, src)
	assert.Equal(t, "oci://ghcr.io/ginsys/shelly-manager/deploy", src.Get("spec", "url"))
	assert.Equal(t, "v0.0.0", src.Get("spec", "ref", "tag"))
	assert.Equal(t, "cosign", src.Get("spec", "verify", "provider"))
	assert.Equal(t, `^https://github\.com/ginsys/shelly-manager/\.github/workflows/release\.yml@refs/heads/main$`,
		src.Get("spec", "verify", "matchOIDCIdentity", 0, "subject"))

	off := Render(t, minimal(map[string]any{"source": map[string]any{"verify": false}, "imagePullSecret": "registry"}))
	src = off.Find("OCIRepository", "shelly-manager-v0.0.0")
	require.NotNil(t, src)
	assert.Nil(t, src.Get("spec", "verify"))
	assert.Equal(t, "registry", src.Get("spec", "secretRef", "name"))
}
