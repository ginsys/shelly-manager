package deploytest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Every rendered object fits its schema, unknown fields refused. testdata/schemas.sha256 names each schema
// file by a URL at a fixed commit or release tag and by its sha256. The files are too large to commit: the
// test downloads them once and keeps them by sha256.

// fetch returns the file with this sha256, from the cache or from url.
func fetch(t *testing.T, url, sum string) []byte {
	t.Helper()
	dir := filepath.Join(os.TempDir(), "shelly-manager-schemas")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	cached := filepath.Join(dir, sum)
	if data, err := os.ReadFile(cached); err == nil && digest(data) == sum { // #nosec G304 -- the test's own cache
		return data
	}
	client := &http.Client{Timeout: time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		Unavailable(t, "download %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		Unavailable(t, "download %s: status %d, %v", url, resp.StatusCode, err)
	}
	require.Equal(t, sum, digest(data), "%s is not the pinned file", url)
	tmp, err := os.CreateTemp(dir, "download-*")
	require.NoError(t, err)
	_, err = tmp.Write(data)
	require.NoError(t, err)
	require.NoError(t, tmp.Close())
	require.NoError(t, os.Rename(tmp.Name(), cached))
	return data
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// strict refuses unknown fields wherever the schema lists the fields, as the API server does.
func strict(node any) {
	switch n := node.(type) {
	case []any:
		for _, v := range n {
			strict(v)
		}
	case map[string]any:
		if n["x-kubernetes-int-or-string"] == true {
			delete(n, "type")
			n["anyOf"] = []any{map[string]any{"type": "integer"}, map[string]any{"type": "string"}}
		}
		_, lists := n["properties"]
		_, open := n["additionalProperties"]
		if lists && !open && n["x-kubernetes-preserve-unknown-fields"] != true {
			n["additionalProperties"] = false
		}
		for key, v := range n {
			// allOf, anyOf and the like constrain an object that another node describes in full.
			switch key {
			case "properties", "additionalProperties", "items":
			default:
				continue
			}
			if key == "properties" {
				for _, p := range v.(map[string]any) {
					strict(p)
				}
				continue
			}
			strict(v)
		}
	}
}

// customSchemas writes one JSON schema for each served version of a CustomResourceDefinition file, under
// the name kubeconform's {{.ResourceKind}}{{.KindSuffix}} gives.
func customSchemas(t *testing.T, dir string, data []byte) {
	t.Helper()
	for _, crd := range Documents(t, data) {
		if crd.Kind() != "CustomResourceDefinition" {
			continue
		}
		group, _ := crd.Get("spec", "group").(string)
		kind, _ := crd.Get("spec", "names", "kind").(string)
		versions, _ := crd.Get("spec", "versions").([]any)
		for _, v := range versions {
			version := Object(v.(map[string]any))
			schema, ok := version.Get("schema", "openAPIV3Schema").(map[string]any)
			require.True(t, ok, "%s has no schema", kind)
			strict(schema)
			out, err := json.Marshal(schema)
			require.NoError(t, err)
			name := fmt.Sprintf("%s-%s-%s.json", strings.ToLower(kind), strings.Split(group, ".")[0], version["name"])
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), out, 0o600))
		}
	}
}

func schemas(t *testing.T) string {
	t.Helper()
	list, err := os.ReadFile(filepath.Join("testdata", "schemas.sha256"))
	require.NoError(t, err)
	dir := t.TempDir()
	for _, line := range strings.Split(strings.TrimSpace(string(list)), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		require.Len(t, fields, 2, "schemas.sha256: %q", line)
		data := fetch(t, fields[1], fields[0])
		if strings.HasSuffix(fields[1], ".json") {
			require.NoError(t, os.WriteFile(filepath.Join(dir, path.Base(fields[1])), data, 0o600))
		} else {
			customSchemas(t, dir, data)
		}
	}
	return dir
}

// conform checks objects with kubeconform, and returns what it said when one does not fit.
func conform(t *testing.T, dir string, objects []Object) (string, error) {
	t.Helper()
	var stream bytes.Buffer
	for _, o := range objects {
		data, err := yaml.Marshal(o)
		require.NoError(t, err)
		stream.WriteString("---\n")
		stream.Write(data)
	}
	file := filepath.Join(t.TempDir(), "objects.yaml")
	require.NoError(t, os.WriteFile(file, stream.Bytes(), 0o600))
	out, stderr, err := run(t, "kubeconform", "-strict", "-summary",
		"-schema-location", filepath.Join(dir, "{{.ResourceKind}}{{.KindSuffix}}.json"), file)
	return string(out) + stderr, err
}

// plain is a directory of deploy/kubernetes that is applied as it is.
func plain(t *testing.T, name string) []Object {
	t.Helper()
	out, stderr, err := run(t, "kustomize", "build", filepath.Join(Dir(), name))
	require.NoError(t, err, stderr)
	return Documents(t, out)
}

func TestRenderedObjectsFitTheirSchemas(t *testing.T) {
	dir := schemas(t)

	for _, name := range []string{"prerequisites", "install"} {
		out, err := conform(t, dir, plain(t, name))
		assert.NoError(t, err, "%s: %s", name, out)
	}
	for _, c := range installations() {
		t.Run(c.name, func(t *testing.T) {
			objects := Render(t, c.params).All()
			out, err := conform(t, dir, objects)
			assert.NoError(t, err, out)
			assert.Contains(t, out, fmt.Sprintf("Valid: %d, Invalid: 0, Errors: 0, Skipped: 0", len(objects)))
		})
	}

	// The check refuses a misspelled field, in a built-in kind and in a custom one.
	r := Render(t, minimal(db(inCluster)))
	for _, kind := range []string{"Deployment", "Cluster", "Kustomization"} {
		o := r.Find(kind, "")
		require.NotNil(t, o, kind)
		o["spec"].(map[string]any)["replica"] = 1
		out, err := conform(t, dir, []Object{o})
		assert.Error(t, err, "%s with an unknown field passed: %s", kind, out)
		assert.Contains(t, out, "replica", kind)
	}
}
