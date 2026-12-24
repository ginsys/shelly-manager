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

			data := volume(t, dep, "data")
			if c.volume == "claim" {
				assert.Equal(t, map[string]any{"name": "data", "persistentVolumeClaim": map[string]any{"claimName": "shelly-manager-data"}}, data)
				assert.NotNil(t, r.Find("PersistentVolumeClaim", "shelly-manager-data"))
			} else {
				assert.Equal(t, map[string]any{"name": "data", "emptyDir": map[string]any{}}, data)
				assert.Nil(t, r.Find("PersistentVolumeClaim", ""))
			}
			assert.Equal(t, c.pdb, r.Find("PodDisruptionBudget", "") != nil, "PodDisruptionBudget")
			assert.Equal(t, c.monitor, r.Find("ServiceMonitor", "") != nil, "ServiceMonitor")

			// Every pod mounts the settings file the ResourceSet made for this release.
			settings := settingsMap(t, r)
			assert.Equal(t, settings.Name(), volume(t, dep, "settings")["configMap"].(map[string]any)["name"])
		})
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
	r := Render(t, minimal(db(inCluster), gatewayRoute))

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
	}
	assert.Equal(t, map[string][]string{
		"shelly-manager-app":   {"shelly-manager-database"},
		"shelly-manager-route": {"shelly-manager-app"},
	}, needs)

	sqlite := Render(t, minimal())
	storage := sqlite.Find("Kustomization", "shelly-manager-storage")
	require.NotNil(t, storage)
	assert.Equal(t, false, storage.Get("spec", "wait"), "a volume bound on first use must not block the app")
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
