package deploytest

// The route without Flux (docs/guides/kubernetes-without-flux.md): the folders that page shows, applied
// with "kubectl apply -k", must install what the ResourceSet installs for the same choice.

import (
	"cmp"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// directFolder is one folder of the page: the blocks it is made of, and the parameters of the same choice.
type directFolder struct {
	name    string
	blocks  []string
	storage bool // the page applies mine/storage too
	params  map[string]any
}

func directFolders() []directFolder {
	network := map[string]any{"adminKeySecret": "shelly-manager-keys", "encryptionKeySecret": "shelly-manager-encryption",
		"discovery": map[string]any{"networks": []any{"192.168.1.0/24"}}}
	with := func(extra ...map[string]any) map[string]any {
		params := merge(network, nil)
		for _, e := range extra {
			params = merge(params, e)
		}
		return params
	}
	two := map[string]any{"replicas": 2}
	postgres := map[string]any{"type": "postgresql", "host": "pg.example.org", "passwordSecret": "shelly-manager-database"}
	route := map[string]any{"hostname": "shelly.example.org", "internalTLSSecret": "shelly-manager-tls"}
	gateway := map[string]any{
		"internalTLSCAConfigMap": "shelly-manager-ca",
		"exposure": map[string]any{
			"type":    "httproute",
			"gateway": map[string]any{"name": "internal", "namespace": "gateway", "sectionName": "https"},
		},
	}
	ingress := map[string]any{"exposure": map[string]any{
		"type": "ingress", "tlsSecret": "shelly-manager-public-tls", "ingressClassName": "nginx",
		"annotations": map[string]any{"nginx.ingress.kubernetes.io/backend-protocol": "HTTPS"},
	}}
	agentPort := map[string]any{
		"internalTLSSecret": "shelly-manager-tls", "agentKeySecret": "shelly-agent-key",
		"agentPort": map[string]any{"enabled": true},
	}
	return []directFolder{
		{"sqlite", []string{"settings", "sqlite"}, true, with()},
		{"postgresql", []string{"settings", "database", "postgresql"}, false, with(db(postgres), two)},
		{
			"postgresql with its own CA",
			[]string{"settings", "database", "postgresql", "database-ca"}, false,
			with(db(postgres), two, map[string]any{"caBundleSecret": "shelly-manager-database-ca"}),
		},
		{
			"mysql", []string{"settings", "database", "mysql"}, false,
			with(db(map[string]any{"type": "mysql", "dsnSecret": "shelly-manager-database"}), two),
		},
		{"ingress", []string{"settings", "sqlite", "route", "ingress"}, true, with(route, ingress)},
		{"gateway", []string{"settings", "sqlite", "route", "gateway"}, true, with(route, gateway)},
		{
			"sqlite with an agent outside the cluster",
			[]string{"settings", "sqlite", "agent-key"}, true,
			with(map[string]any{"agentKeySecret": "shelly-agent-key"}),
		},
		{
			"postgresql behind a gateway",
			[]string{"settings", "database", "postgresql", "route", "gateway"}, false,
			with(db(postgres), two, route, gateway),
		},
		{
			"sqlite without an admin key",
			[]string{"settings", "sqlite", "no-key"}, true,
			without(with(map[string]any{"adminAuth": "none"}), "adminKeySecret"),
		},
		{
			"sqlite with the agent's own port",
			[]string{"settings", "sqlite", "agent-key", "pod-certificate", "agent-port"}, true,
			with(agentPort),
		},
		{
			"sqlite with the agent's own port, without an admin key",
			[]string{"settings", "sqlite", "agent-key", "pod-certificate", "agent-port", "no-key"}, true,
			without(with(agentPort, map[string]any{"adminAuth": "none"}), "adminKeySecret"),
		},
		{
			"gateway with the agent's own port",
			[]string{"settings", "sqlite", "route", "gateway", "agent-key", "agent-port"}, true,
			with(route, gateway, agentPort),
		},
	}
}

func TestDirectFolders(t *testing.T) {
	page := []byte(guide(t, "kubernetes-without-flux.md"))
	dir := schemas(t)
	release := filepath.Join(t.TempDir(), "release")
	output, err := releaseScript(t, "package-kubernetes.sh", nil, Dir(), release, releaseVersion, releaseServer, releaseAgent)
	require.NoError(t, err, output)

	for _, folder := range directFolders() {
		t.Run(folder.name, func(t *testing.T) {
			// The layout of the page: the release's files and the person's folder side by side.
			home := t.TempDir()
			require.NoError(t, os.CopyFS(filepath.Join(home, "release"), os.DirFS(release)))
			require.NoError(t, PageFolder(page, home, folder.blocks...))

			apply := []string{"mine"}
			if folder.storage {
				apply = append(apply, filepath.Join("mine", "storage"))
			}
			var direct []Object
			for _, path := range apply {
				out, stderr, err := run(t, "kustomize", "build", filepath.Join(home, path))
				require.NoError(t, err, stderr)
				assert.NotContains(t, string(out), "v0.0.0", path)
				direct = append(direct, Documents(t, out)...)
			}
			out, err := conform(t, dir, direct)
			assert.NoError(t, err, out)

			var flux []Object
			rendered := renderPackage(t, release, Namespace, folder.params)
			for _, part := range rendered.Parts {
				flux = append(flux, part...)
			}
			for _, o := range rendered.Flux {
				if o.Kind() == "ConfigMap" {
					flux = append(flux, o)
				}
			}
			want, wantSettings := comparable(t, flux)
			got, gotSettings := comparable(t, direct)
			assert.Equal(t, want, got)
			assert.Equal(t, wantSettings, gotSettings)
		})
	}

	// Nothing of the release is left to fill in by hand.
	require.NoError(t, filepath.WalkDir(release, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path) // #nosec G304 -- the package this test made
		assert.NotContains(t, string(data), "v0.0.0", path)
		return err
	}))
}

// comparable is an installation by "Kind/name", and its settings file as data. Two differences are left
// out: the settings ConfigMap's name, which each route derives from the content in its own way, and the
// order of lists whose entries have names. Of that ConfigMap the namespace is compared too: a pod mounts one of
// its own namespace only.
func comparable(t *testing.T, objects []Object) (map[string]any, map[string]any) {
	t.Helper()
	byName, settings, settingsName := map[string]any{}, map[string]any{}, ""
	for _, o := range objects {
		if o.Kind() == "ConfigMap" {
			require.Empty(t, settingsName, "more than one ConfigMap")
			file, _ := o.Get("data", "shelly-manager.yaml").(string)
			require.NotEmpty(t, file, "the ConfigMap holds no settings file")
			require.NoError(t, yaml.Unmarshal([]byte(file), &settings))
			settingsName = o.Name()
			byName["ConfigMap/the settings"] = o.Get("metadata", "namespace")
		}
	}
	require.NotEmpty(t, settingsName, "no settings ConfigMap")
	for _, o := range objects {
		if o.Kind() != "ConfigMap" {
			byName[o.Kind()+"/"+o.Name()] = sorted(map[string]any(o), settingsName)
		}
	}
	return byName, settings
}

// sorted copies v with every list of named entries in the order of the names, and with the name of the
// settings ConfigMap replaced.
func sorted(v any, settingsName string) any {
	switch value := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, child := range value {
			out[key] = sorted(child, settingsName)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, child := range value {
			out[i] = sorted(child, settingsName)
		}
		slices.SortStableFunc(out, func(a, b any) int {
			left, _ := a.(map[string]any)
			right, _ := b.(map[string]any)
			one, _ := left["name"].(string)
			other, _ := right["name"].(string)
			return cmp.Compare(one, other)
		})
		return out
	case string:
		if value == settingsName {
			return "the settings"
		}
		return value
	default:
		return value
	}
}
