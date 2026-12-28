package deploytest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func repoFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(Dir(), "..", "..", path))
	require.NoError(t, err)
	return string(data)
}

// The image keeps backups and exports on its volume, so that they survive a new container, and no
// Compose file takes that away with an empty value.
func TestDockerExportFolderIsOnTheVolume(t *testing.T) {
	image := repoFile(t, "deploy/docker/Dockerfile.manager")
	assert.Contains(t, image, "\nVOLUME [\"/data\"]\n")
	assert.Contains(t, image, "\nENV SHELLY_EXPORT_OUTPUT_DIRECTORY=/data/exports\n")

	for _, name := range []string{"docker-compose.yml", "docker-compose.prod.yml", "docker-compose.dev.yml"} {
		file := repoFile(t, "deploy/docker-compose/"+name)
		assert.Contains(t, file, "- SHELLY_EXPORT_OUTPUT_DIRECTORY=${EXPORT_OUTPUT_DIR:-/data/exports}\n", name)
	}
}

// The Compose file for people who install needs no copy of the repository, starts with no version or
// admin key that nobody chose, and names its project, so that a renamed folder keeps the data volume.
// The key has no default: the managed server refuses to start without one, unless .env says that there
// is none (SHELLY_SECURITY_ADMIN_AUTH=none).
func TestDockerServerCompose(t *testing.T) {
	text := repoFile(t, "deploy/docker/server/compose.yaml")
	assert.NotContains(t, text, "latest")
	assert.NotContains(t, text, "../")

	var file struct {
		Name     string                    `yaml:"name"`
		Services map[string]map[string]any `yaml:"services"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(text), &file))
	assert.Equal(t, "shelly-manager", file.Name)
	require.Len(t, file.Services, 1)
	server := file.Services["shelly-manager"]

	assert.NotContains(t, server, "build")
	assert.Regexp(t, `^ghcr\.io/ginsys/shelly-manager:\$\{TAG:\?[^}]+\}$`, server["image"])
	assert.Equal(t, []any{map[string]any{"path": ".env", "required": false}}, server["env_file"])
	assert.Equal(t, []any{"data:/data"}, server["volumes"])

	environment, _ := server["environment"].(map[string]any)
	// "?" without a colon: an unset key is refused, an empty one is the owner's word that there is none.
	assert.Regexp(t, `^\$\{SHELLY_SECURITY_ADMIN_API_KEY\?[^}]+\}$`, environment["SHELLY_SECURITY_ADMIN_API_KEY"])
	assert.Equal(t, "true", environment["SHELLY_SECURITY_MANAGED_DEPLOYMENT"])
	assert.Equal(t, "8080", environment["SHELLY_SERVER_PORT"])
	assert.Equal(t, "/data/exports", environment["SHELLY_EXPORT_OUTPUT_DIRECTORY"])
}

// An installation that names no key and no "none" does not come up, whatever image TAG names.
func TestDockerServerComposeAsksForAKeyOrNone(t *testing.T) {
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("docker compose is not installed")
	}
	// A folder of its own, so that no .env file is read.
	dir := t.TempDir()
	file := filepath.Join(dir, "compose.yaml")
	require.NoError(t, os.WriteFile(file, []byte(repoFile(t, "deploy/docker/server/compose.yaml")), 0o600))

	for name, c := range map[string]struct {
		env    []string
		starts bool
	}{
		"nothing":            {},
		"none, no key line":  {env: []string{"SHELLY_SECURITY_ADMIN_AUTH=none"}},
		"none and empty key": {env: []string{"SHELLY_SECURITY_ADMIN_AUTH=none", "SHELLY_SECURITY_ADMIN_API_KEY="}, starts: true},
		"a key":              {env: []string{"SHELLY_SECURITY_ADMIN_API_KEY=made-up-test-key"}, starts: true},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("docker", "compose", "--file", file, "config", "--quiet")
			cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TAG=v0.0.0"}, c.env...)
			out, err := cmd.CombinedOutput()
			if c.starts {
				assert.NoError(t, err, string(out))
				return
			}
			assert.Error(t, err)
			assert.Contains(t, string(out), "SHELLY_SECURITY_ADMIN_AUTH=none")
		})
	}
}
