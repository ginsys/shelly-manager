// Package deploytest renders deploy/kubernetes the way Flux does, for tests: the ResourceSet with
// flux-operator, then each Flux Kustomization it made with kustomize and that Kustomization's patches.
// Nothing here reaches a cluster.
package deploytest

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"gopkg.in/yaml.v3"
)

// Namespace is the namespace every render uses.
const Namespace = "shelly-manager"

// Object is one rendered Kubernetes object.
type Object map[string]any

// Kind is the object's kind.
func (o Object) Kind() string { s, _ := o["kind"].(string); return s }

// Name is the object's metadata.name.
func (o Object) Name() string { s, _ := o.Get("metadata", "name").(string); return s }

// Get walks maps by string keys and lists by int indexes, and returns nil when the path is not there.
func (o Object) Get(path ...any) any {
	var v any = map[string]any(o)
	for _, step := range path {
		switch key := step.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[key]
		case int:
			l, ok := v.([]any)
			if !ok || key >= len(l) {
				return nil
			}
			v = l[key]
		}
	}
	return v
}

// Rendered is one installation: what the ResourceSet made, and what each of its Flux Kustomizations makes.
type Rendered struct {
	Flux  []Object
	Parts map[string][]Object // by Flux Kustomization name
}

// All is every object of the installation.
func (r Rendered) All() []Object {
	all := append([]Object{}, r.Flux...)
	for _, part := range r.Parts {
		all = append(all, part...)
	}
	return all
}

// Find returns the first object of a kind and name, or nil. An empty name matches any.
func (r Rendered) Find(kind, name string) Object {
	for _, o := range r.All() {
		if o.Kind() == kind && (name == "" || o.Name() == name) {
			return o
		}
	}
	return nil
}

// Unavailable ends a test that lacks a tool or a download: it skips, and with CI=true it fails.
func Unavailable(t testing.TB, format string, args ...any) {
	t.Helper()
	if os.Getenv("CI") == "true" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

// Tool returns the path of a tool mise.toml pins.
func Tool(t testing.TB, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		Unavailable(t, "%s is not installed: run mise install", name)
	}
	return path
}

// Dir is deploy/kubernetes, the content of the published package.
func Dir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "deploy", "kubernetes")
}

// Documents decodes a YAML stream, without its empty documents.
func Documents(t testing.TB, data []byte) []Object {
	t.Helper()
	var out []Object
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			return out
		} else if err != nil {
			t.Fatalf("parse rendered YAML: %v", err)
		}
		if doc != nil {
			out = append(out, doc)
		}
	}
}

func run(t testing.TB, name string, args ...string) (stdout []byte, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := exec.Command(Tool(t, name), args...) // #nosec G204 -- a pinned tool on files of this repository
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.Bytes(), errOut.String(), err
}

func write(t testing.TB, path string, v any) {
	t.Helper()
	data, err := yaml.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// resourceSet renders install/resourceset.yaml with params as the input provider's defaultValues.
func resourceSet(t testing.TB, namespace string, params map[string]any) ([]byte, string, error) {
	t.Helper()
	return resourceSetIn(t, Dir(), namespace, params)
}

// resourceSetIn is resourceSet for the package in dir.
func resourceSetIn(t testing.TB, dir, namespace string, params map[string]any) ([]byte, string, error) {
	t.Helper()
	provider := filepath.Join(t.TempDir(), "provider.yaml")
	write(t, provider, map[string]any{
		"apiVersion": "fluxcd.controlplane.io/v1",
		"kind":       "ResourceSetInputProvider",
		"metadata":   map[string]any{"name": "shelly-manager", "namespace": namespace},
		"spec":       map[string]any{"type": "Static", "defaultValues": params},
	})
	return run(t, "flux-operator", "build", "resourceset", "-n", namespace,
		"-f", filepath.Join(dir, "install", "resourceset.yaml"), "--inputs-from-provider", provider)
}

// Refusal renders params that the ResourceSet must refuse, and returns what it said.
func Refusal(t testing.TB, params map[string]any) string {
	t.Helper()
	out, stderr, err := resourceSet(t, Namespace, params)
	if err == nil {
		t.Fatalf("the parameters were accepted:\n%s", out)
	}
	return stderr
}

// Render renders a whole installation in Namespace.
func Render(t testing.TB, params map[string]any) Rendered {
	t.Helper()
	return RenderIn(t, Namespace, params)
}

// RenderIn renders a whole installation in the given namespace.
func RenderIn(t testing.TB, namespace string, params map[string]any) Rendered {
	t.Helper()
	return renderPackage(t, Dir(), namespace, params)
}

// renderPackage renders a whole installation from the package in dir.
func renderPackage(t testing.TB, dir, namespace string, params map[string]any) Rendered {
	t.Helper()
	out, stderr, err := resourceSetIn(t, dir, namespace, params)
	if err != nil {
		t.Fatalf("flux-operator build: %v\n%s", err, stderr)
	}
	r := Rendered{Flux: Documents(t, out), Parts: map[string][]Object{}}

	tmp := t.TempDir()
	if err := os.CopyFS(filepath.Join(tmp, "kubernetes"), os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	for _, o := range r.Flux {
		if o.Kind() != "Kustomization" {
			continue
		}
		path, _ := o.Get("spec", "path").(string)
		overlay := filepath.Join(tmp, "overlay-"+o.Name())
		if err := os.Mkdir(overlay, 0o700); err != nil {
			t.Fatal(err)
		}
		kustomization := map[string]any{
			"apiVersion": "kustomize.config.k8s.io/v1beta1",
			"kind":       "Kustomization",
			"namespace":  o.Get("spec", "targetNamespace"),
			"resources":  []string{filepath.Join("..", "kubernetes", path)},
		}
		if patches := o.Get("spec", "patches"); patches != nil {
			kustomization["patches"] = patches
		}
		write(t, filepath.Join(overlay, "kustomization.yaml"), kustomization)
		built, stderr, err := run(t, "kustomize", "build", overlay)
		if err != nil {
			t.Fatalf("kustomize build of %s: %v\n%s", o.Name(), err, stderr)
		}
		r.Parts[o.Name()] = Documents(t, built)
	}
	return r
}
