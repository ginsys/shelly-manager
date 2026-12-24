package deploytest

// Tests of the scripts the release run makes and publishes the package with (scripts/release).

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	releaseVersion = "v1.2.3-rc.1"
	releaseServer  = "ghcr.io/ginsys/shelly-manager:v1.2.3-rc.1@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	releaseAgent   = "ghcr.io/ginsys/shelly-provisioner:v1.2.3-rc.1@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	zeroDigest     = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
)

func releaseScript(t *testing.T, name string, env []string, args ...string) (string, error) {
	t.Helper()
	script := filepath.Join(Dir(), "..", "..", "scripts", "release", name)
	cmd := exec.Command(Tool(t, "bash"), append([]string{script}, args...)...) // #nosec G204 -- a script of this repository
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestReleasePackage(t *testing.T) {
	out := filepath.Join(t.TempDir(), "package")
	output, err := releaseScript(t, "package-kubernetes.sh", nil, Dir(), out, releaseVersion, releaseServer, releaseAgent)
	require.NoError(t, err, output)

	require.NoError(t, filepath.WalkDir(out, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		assert.NotContains(t, string(data), "v0.0.0", path)
		return err
	}))
	resources, err := os.ReadFile(filepath.Join(out, "install", "resourceset.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(resources), `$agentImage := "`+releaseAgent+`"`)
	job, err := os.ReadFile(filepath.Join(out, "restore-job.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(job), "image: "+releaseServer+"\n")

	for _, c := range installations() {
		t.Run(c.name, func(t *testing.T) {
			r := renderPackage(t, out, Namespace, c.params)
			image := releaseServer
			if images, ok := c.params["images"].(map[string]any); ok && images["server"] != nil {
				image, _ = images["server"].(string)
			}
			dep := r.Find("Deployment", "shelly-manager")
			require.NotNil(t, dep)
			assert.Equal(t, image, dep.Get("spec", "template", "spec", "containers", 0, "image"))
			source := r.Find("OCIRepository", "shelly-manager-"+releaseVersion)
			require.NotNil(t, source)
			assert.Equal(t, releaseVersion, source.Get("spec", "ref", "tag"))
		})
	}
}

func TestReleasePackageRefusals(t *testing.T) {
	left := filepath.Join(t.TempDir(), "kubernetes")
	require.NoError(t, os.CopyFS(left, os.DirFS(Dir())))
	require.NoError(t, os.WriteFile(filepath.Join(left, "options", "left.yaml"), []byte("tag: v0.0.0\n"), 0o600))

	twice := filepath.Join(t.TempDir(), "kubernetes")
	require.NoError(t, os.CopyFS(twice, os.DirFS(Dir())))
	deployment := filepath.Join(twice, "base", "deployment.yaml")
	data, readErr := os.ReadFile(deployment)
	require.NoError(t, readErr)
	require.NoError(t, os.WriteFile(deployment, append(data, "# image: ghcr.io/ginsys/shelly-manager:v0.0.0\n"...), 0o600))

	standIn := "ghcr.io/ginsys/shelly-manager:" + releaseVersion + "@" + zeroDigest
	for _, c := range []struct {
		name, source, version, server, want string
	}{
		{"placeholder left", left, releaseVersion, releaseServer, "options/left.yaml:1:tag: v0.0.0"},
		{"placeholder twice", twice, releaseVersion, releaseServer, "2 times, not once"},
		{"version", Dir(), "1.2.3", releaseServer, "version must be"},
		{"tag alone", Dir(), releaseVersion, "ghcr.io/ginsys/shelly-manager:v1.2.3", "no digest"},
		{"empty digest", Dir(), releaseVersion, "ghcr.io/ginsys/shelly-manager:v1.2.3@", "not a whole sha256 digest"},
		{"false for a digest", Dir(), releaseVersion, "ghcr.io/ginsys/shelly-manager:v1.2.3@false", "not a whole sha256 digest"},
		{"stand-in", Dir(), releaseVersion, standIn, "stand-in digest outside a dry run"},
		{"quote", Dir(), releaseVersion, `x" >>`, "not an image reference"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "package")
			output, err := releaseScript(t, "package-kubernetes.sh", []string{"PACKAGE_STAND_IN="},
				c.source, out, c.version, c.server, releaseAgent)
			require.Error(t, err, output)
			assert.Contains(t, output, c.want)
		})
	}

	for _, server := range []string{standIn, "registry.local:5000/shelly-manager:v1.2.3"} {
		out := filepath.Join(t.TempDir(), "package")
		output, err := releaseScript(t, "package-kubernetes.sh", []string{"PACKAGE_STAND_IN=1"},
			Dir(), out, releaseVersion, server, releaseAgent)
		require.NoError(t, err, output)
	}
}

// Stand-ins for flux and gh: the decision to push is what is tested, without a registry.
const fakeFlux = `#!/usr/bin/env bash
echo "flux $1" >>"$CALLS"
if [ "$1" = push ]; then
  echo '{"digest":"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}'
elif [ -n "$PUBLISHED" ]; then
  cp -R "$PUBLISHED"/. "${@: -1}"
  echo "✔ digest ghcr.io/o/r/deploy@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
else
  echo "✗ $PULL_ERROR"
  exit 1
fi
`

const fakeGH = `#!/usr/bin/env bash
echo "gh $2" >>"$CALLS"
echo "$GH_ANSWER"
exit "$GH_STATUS"
`

func TestPublishPushesOnlyAMissingVersion(t *testing.T) {
	Tool(t, "jq")
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "flux"), []byte(fakeFlux), 0o700)) // #nosec G306 -- a test program
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(fakeGH), 0o700))     // #nosec G306 -- a test program

	dir, same, other := t.TempDir(), t.TempDir(), t.TempDir()
	for path, content := range map[string]string{dir: "a: 1\n", same: "a: 1\n", other: "a: 2\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(path, "a.yaml"), []byte(content), 0o600))
	}
	pushed := "ghcr.io/o/r/deploy@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	kept := "ghcr.io/o/r/deploy@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	for _, c := range []struct {
		name, published, pullError, ghAnswer, ghStatus, reference, refusal string
	}{
		{name: "missing tag", pullError: "MANIFEST_UNKNOWN: manifest unknown", reference: pushed},
		{name: "missing repository", pullError: "NAME_UNKNOWN: repository name not known", reference: pushed},
		{name: "denied and no such package", pullError: "DENIED: denied", ghAnswer: "gh: Not Found (HTTP 404)", ghStatus: "1", reference: pushed},
		{name: "denied for a package that exists", pullError: "DENIED: denied", ghAnswer: "{}", ghStatus: "0", refusal: "nothing is pushed"},
		{name: "denied and no answer", pullError: "DENIED: denied", ghAnswer: "gh: Forbidden (HTTP 403)", ghStatus: "1", refusal: "nothing is pushed"},
		{name: "network fault", pullError: "connection reset by peer", refusal: "nothing is pushed"},
		{name: "same files", published: same, reference: kept},
		{name: "other files", published: other, refusal: "never replaced"},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls := filepath.Join(t.TempDir(), "calls")
			output, err := releaseScript(t, "publish-package.sh", []string{
				"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"CALLS=" + calls, "PUBLISHED=" + c.published, "PULL_ERROR=" + c.pullError,
				"GH_ANSWER=" + c.ghAnswer, "GH_STATUS=" + c.ghStatus,
			}, dir, "oci://ghcr.io/o/r/deploy", releaseVersion, "0123abc", "https://example.org/r")
			made, readErr := os.ReadFile(calls)
			require.NoError(t, readErr, output)
			assert.Equal(t, c.reference == pushed, strings.Contains(string(made), "flux push"), string(made))
			if c.refusal != "" {
				require.Error(t, err, output)
				assert.Contains(t, output, c.refusal)
				return
			}
			require.NoError(t, err, output)
			lines := strings.Split(strings.TrimSpace(output), "\n")
			assert.Equal(t, c.reference, lines[len(lines)-1])
		})
	}
}
