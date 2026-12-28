package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The three packages of a run. All have the manifests of the working tree; they differ in the server image.
const (
	previous = "v0.0.1" // the server of previousCommit: its database has no upgrade step 4
	next     = "v0.0.2" // the server of the working tree
	refusing = "v0.0.3" // next, with a ResourceSet that refuses every parameter file
)

// previousCommit is the last commit before upgrade step 4 (websocket keys).
const previousCommit = "f7d836785b4bf4093e32cc5c9930c9b1804cc03e"

func serverImage(registry, version string) string {
	if version == refusing {
		version = next
	}
	return registry + "/shelly-manager:" + version
}

func (e *environment) setupSteps() []proof {
	step := func(name string, limit time.Duration, do func(context.Context) error) proof {
		return proof{name: "setup: " + name, limit: limit, run: func(ctx context.Context) (string, error) {
			return "", do(ctx)
		}}
	}
	return []proof{
		step("cluster", 15*time.Minute, e.createCluster),
		step("registry", 5*time.Minute, e.startRegistry),
		step("images", 30*time.Minute, e.buildImages),
		step("platform", 15*time.Minute, e.installPlatform),
		step("packages", 5*time.Minute, e.pushPackages),
	}
}

// authority is the CA of one run.
type authority struct {
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
	pem         []byte
}

func newAuthority(name string) (*authority, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name + " test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	return &authority{certificate: ca, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}, nil
}

// issue makes the certificate and the key of one server.
func (a *authority) issue(name string, dns []string, ips []net.IP) (certificate, key []byte, err error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name},
		NotBefore: a.certificate.NotBefore, NotAfter: a.certificate.NotAfter, DNSNames: dns, IPAddresses: ips,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, a.certificate, &private.PublicKey, a.key)
	if err != nil {
		return nil, nil, err
	}
	encoded, err := x509.MarshalECPrivateKey(private)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: encoded}), nil
}

// certificates makes the CA of this run and the registry's certificate.
func (e *environment) certificates() error {
	var err error
	if e.ca, err = newAuthority(e.name); err != nil {
		return err
	}
	certificate, key, err := e.ca.issue("registry", nil, []net.IP{net.ParseIP(registryIP), net.ParseIP("127.0.0.1")})
	if err != nil {
		return err
	}
	if err = os.MkdirAll(e.cert, 0o700); err != nil {
		return err
	}
	for name, content := range map[string][]byte{"ca.crt": e.ca.pem, "tls.crt": certificate, "tls.key": key} {
		if err = os.WriteFile(filepath.Join(e.cert, name), content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// createCluster makes one control plane and one worker, and allows no write before the guard passed.
func (e *environment) createCluster(ctx context.Context) error {
	if err := e.certificates(); err != nil {
		return err
	}
	ca, err := os.ReadFile(filepath.Join(e.cert, "ca.crt"))
	if err != nil {
		return err
	}
	patch := filepath.Join(e.dir, "talos-patch.yaml")
	// The directory volume is where local-path keeps its volumes: /var/mnt/local-path-provisioner, which the
	// kubelet may write.
	text := `apiVersion: v1alpha1
kind: UserVolumeConfig
name: local-path-provisioner
volumeType: directory
---
apiVersion: v1alpha1
kind: RegistryTLSConfig
name: ` + inCluster + `
ca: |-
  ` + strings.ReplaceAll(strings.TrimSpace(string(ca)), "\n", "\n  ") + "\n"
	if err = os.WriteFile(patch, []byte(text), 0o600); err != nil {
		return err
	}
	if err = e.remember(ctx, talosImage); err != nil {
		return err
	}
	e.cluster = true // from here on there can be something to remove
	if _, err = e.tool(ctx, talosctlTool, "talosctl", command{args: []string{
		"cluster", "create", "docker", "--name", e.name, "--state", e.state,
		"--talosconfig-destination", e.talosconfig, "--image", talosImage, "--kubernetes-version", kubernetesVersion,
		"--subnet", subnet, "--host-ip", "127.0.0.1", "--workers", "1",
		"--memory-controlplanes", "2GiB", "--memory-workers", "6GiB", "--cpus-workers", "4",
		"--config-patch", "@" + patch,
	}}); err != nil {
		return err
	}
	for _, node := range []string{e.name + "-controlplane-1", e.name + "-worker-1"} {
		if err = e.recordVolumes(ctx, node); err != nil {
			return err
		}
	}
	e.kube, err = e.guardedKube(ctx)
	return err
}

func (e *environment) startRegistry(ctx context.Context) error {
	name := e.name + "-registry"
	if err := e.remember(ctx, registryImage); err != nil {
		return err
	}
	if _, err := e.docker(ctx, "run", "--detach", "--name", name, "--network", e.name, "--ip", registryIP,
		"--publish", "127.0.0.1::5000", "--volume", e.cert+":/certs:ro",
		"--env", "REGISTRY_HTTP_TLS_CERTIFICATE=/certs/tls.crt", "--env", "REGISTRY_HTTP_TLS_KEY=/certs/tls.key",
		registryImage); err != nil {
		return err
	}
	if err := e.recordVolumes(ctx, name); err != nil {
		return err
	}
	published, err := e.docker(ctx, "port", name, "5000/tcp")
	if err != nil {
		return err
	}
	e.registry = published
	ca, err := os.ReadFile(filepath.Join(e.cert, "ca.crt"))
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return fmt.Errorf("the CA of the run is not readable")
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	return waitFor(ctx, time.Minute, "the registry answers", func(ctx context.Context) error {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+e.registry+"/v2/", http.NoBody)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err != nil {
			return err
		}
		if err = response.Body.Close(); err == nil && response.StatusCode != http.StatusOK {
			err = fmt.Errorf("the registry answers %s", response.Status)
		}
		return err
	})
}

// envFiles returns, from the names of an archive, one a line, those that are env files or lie in one.
func envFiles(names string) []string {
	var found []string
	for name := range strings.SplitSeq(names, "\n") {
		if slices.ContainsFunc(strings.Split(name, "/"), func(part string) bool { return strings.HasPrefix(part, ".env") }) {
			found = append(found, name)
		}
	}
	return found
}

// buildImages builds with a builder of this run, so that its cache goes away with it.
func (e *environment) buildImages(ctx context.Context) error {
	if err := e.remember(ctx, buildkitImage); err != nil {
		return err
	}
	e.builder = true
	if _, err := e.docker(ctx, "buildx", "create", "--name", e.name, "--driver", "docker-container",
		"--driver-opt", "image="+buildkitImage); err != nil {
		return err
	}
	old := filepath.Join(e.dir, "previous")
	if err := os.MkdirAll(old, 0o700); err != nil {
		return err
	}
	// No env file is unpacked, the tracked examples included.
	archive, err := e.execute(ctx, command{name: "git", args: []string{"archive", "--format=tar", previousCommit,
		"--", ".", ":(exclude,glob)**/.env*"}})
	if err != nil {
		return err
	}
	names, err := e.execute(ctx, command{name: "tar", args: []string{"-t"}, stdin: []byte(archive)})
	if err != nil {
		return err
	}
	if found := envFiles(names); len(found) > 0 {
		return fmt.Errorf("the archive holds env files: %s", strings.Join(found, " "))
	}
	if _, err = e.execute(ctx, command{name: "tar", args: []string{"-x", "-C", old}, stdin: []byte(archive)}); err != nil {
		return err
	}
	builds := []struct{ image, version, dockerfile, context string }{
		{serverImage(e.registry, previous), previous, filepath.Join(old, "deploy/docker/Dockerfile.manager"), old},
		{serverImage(e.registry, next), next, "deploy/docker/Dockerfile.manager", e.repo},
		{e.registry + "/helper:test", "test", "test/cluster/helper/Dockerfile", e.repo},
	}
	if e.startsAgent() {
		builds = append(builds, struct{ image, version, dockerfile, context string }{
			e.registry + agentImage, next, "deploy/docker/Dockerfile.provisioner", e.repo})
	}
	for _, build := range builds {
		if err = e.claim(ctx, build.image); err != nil {
			return err
		}
		if _, err = e.docker(ctx, "buildx", "build", "--builder", e.name, "--load", "--build-arg", "VERSION="+build.version,
			"--file", build.dockerfile, "--tag", build.image, build.context); err != nil {
			return err
		}
		if _, err = e.docker(ctx, "push", build.image); err != nil {
			return err
		}
	}
	return nil
}

// installPlatform installs what an administrator has before Shelly Manager: storage, Flux and the Flux
// Operator. Talos has no storage class of its own.
func (e *environment) installPlatform(ctx context.Context) error {
	dir := filepath.Join(e.dir, "platform")
	for _, sub := range []string{"local-path", "flux"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return err
		}
	}
	if _, err := download(ctx, localPathURL, localPathSum, filepath.Join(dir, "local-path")); err != nil {
		return err
	}
	operator, err := download(ctx, fluxOperatorURL, fluxOperatorSum, dir)
	if err != nil {
		return err
	}
	flux, err := e.tool(ctx, fluxTool, "flux", command{args: []string{
		"install", "--components=source-controller,kustomize-controller", "--export",
	}})
	if err != nil {
		return err
	}
	ca, err := os.ReadFile(filepath.Join(e.cert, "ca.crt"))
	if err != nil {
		return err
	}
	files := map[string]string{
		"local-path/kustomization.yaml": strings.ReplaceAll(localPathKustomization, "BUSYBOX", busyboxImage),
		"flux/kustomization.yaml":       fluxKustomization,
		"flux/flux.yaml":                flux,
		"flux/ca.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: test-registry-ca\n  namespace: flux-system\ndata:\n  ca.crt: |\n    " +
			strings.ReplaceAll(strings.TrimSpace(string(ca)), "\n", "\n    ") + "\n",
	}
	for name, content := range files {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			return err
		}
	}
	for _, args := range [][]string{
		{"apply", "--kustomize", filepath.Join(dir, "local-path")},
		{"apply", "--kustomize", filepath.Join(dir, "flux")},
		{"apply", "--server-side", "--filename", operator},
		{"wait", "--for=condition=Available", "--timeout=8m", "--namespace", "local-path-storage", "deployment", "--all"},
		{"wait", "--for=condition=Available", "--timeout=8m", "--namespace", "flux-system", "deployment", "--all"},
	} {
		if _, err = e.kube.ctl(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

// pushPackages makes and pushes the three packages with the script the release run uses. The images have no
// digest, which the script takes for a test. Only the run that starts the Wi-Fi agent builds its image.
func (e *environment) pushPackages(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Join(e.dir, "packages"), 0o700); err != nil {
		return err
	}
	for _, version := range []string{previous, next, refusing} {
		dir := filepath.Join(e.dir, "packages", version)
		image := serverImage(inCluster, version)
		if _, err := e.execute(ctx, command{name: "scripts/release/package-kubernetes.sh", env: []string{"PACKAGE_STAND_IN=1"},
			args: []string{"deploy/kubernetes", dir, version, image, inCluster + agentImage}}); err != nil {
			return err
		}
		if version == refusing {
			line := `<<- $serverImage := "` + image + `" >>`
			if err := replaceOnce(filepath.Join(dir, "install/resourceset.yaml"), line,
				line+"\n        <<- fail \"test: this release refuses your parameters\" >>"); err != nil {
				return err
			}
		}
		if _, err := e.flux(ctx, "push", "artifact", "oci://"+e.registry+"/shelly-manager/deploy:"+version,
			"--path", dir, "--source", "test", "--revision", version); err != nil {
			return err
		}
	}
	return nil
}

// flux runs the Flux CLI, which trusts the test registry through the CA of this run.
func (e *environment) flux(ctx context.Context, args ...string) (string, error) {
	return e.tool(ctx, fluxTool, "flux", command{args: args, env: []string{"SSL_CERT_FILE=" + filepath.Join(e.cert, "ca.crt")}})
}

// pull is the guide's "flux pull artifact".
func (e *environment) pull(ctx context.Context, version string) (string, error) {
	dir := filepath.Join(e.dir, "pulled", version)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	_, err := e.flux(ctx, "pull", "artifact", "oci://"+e.registry+"/shelly-manager/deploy:"+version, "--output", dir)
	return dir, err
}

// replaceOnce fails where the text is not there exactly once: a package that was not changed would prove
// nothing.
func replaceOnce(path, old, replacement string) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if count := strings.Count(string(content), old); count != 1 {
		return fmt.Errorf("%s holds %q %d times, not once", path, old, count)
	}
	return os.WriteFile(path, []byte(strings.Replace(string(content), old, replacement, 1)), 0o600)
}

const localPathKustomization = `resources:
  - local-path-storage.yaml
patches:
  - patch: |-
      apiVersion: v1
      kind: Namespace
      metadata:
        name: local-path-storage
        labels:
          pod-security.kubernetes.io/enforce: privileged
  - patch: |-
      apiVersion: storage.k8s.io/v1
      kind: StorageClass
      metadata:
        name: local-path
        annotations:
          storageclass.kubernetes.io/is-default-class: "true"
  - target: {kind: ConfigMap, name: local-path-config}
    patch: |-
      - op: replace
        path: /data/config.json
        value: '{"nodePathMap":[{"node":"DEFAULT_PATH_FOR_NON_LISTED_NODES","paths":["/var/mnt/local-path-provisioner"]}]}'
      - op: replace
        path: /data/helperPod.yaml
        value: |
          apiVersion: v1
          kind: Pod
          metadata:
            name: helper-pod
          spec:
            priorityClassName: system-node-critical
            containers:
              - name: helper-pod
                image: BUSYBOX
                imagePullPolicy: IfNotPresent
`

// The feature gate is what the guide asks for. The CA lets source-controller read the test registry: the
// second OCIRepository of the ResourceSet has no field for one.
const fluxKustomization = `resources:
  - flux.yaml
  - ca.yaml
patches:
  - target: {kind: Deployment, name: kustomize-controller}
    patch: |-
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: --feature-gates=CancelHealthCheckOnNewRevision=true
  - target: {kind: Deployment, name: source-controller}
    patch: |-
      - op: add
        path: /spec/template/spec/containers/0/env/-
        value: {name: SSL_CERT_DIR, value: /etc/test-ca}
      - op: add
        path: /spec/template/spec/volumes/-
        value: {name: test-ca, configMap: {name: test-registry-ca}}
      - op: add
        path: /spec/template/spec/containers/0/volumeMounts/-
        value: {name: test-ca, mountPath: /etc/test-ca, readOnly: true}
`
