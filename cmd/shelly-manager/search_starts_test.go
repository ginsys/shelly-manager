package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A server that a test or a developer starts has a new database, so it would search the network it
// runs on by itself (ginsys/shelly-manager#1126). Every such start turns that off. The starts are
// looked for, not listed, so that a new script is checked too.
func TestServerStartsNeverSearchByThemselves(t *testing.T) {
	const off = "SHELLY_DISCOVERY_AUTOMATIC=false"
	root := filepath.Join("..", "..")

	files := []string{filepath.Join(root, "Makefile")}
	require.NoError(t, filepath.WalkDir(filepath.Join(root, "scripts"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".sh") {
			files = append(files, path)
		}
		return err
	}))
	workflows, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yml"))
	require.NoError(t, err)
	files = append(files, workflows...)

	start := regexp.MustCompile(`(shelly-manager|BINARY_NAME\)|\$\{?BINARY\w*\}?)["']?(\s.*)?\sserver\b`)
	starts := 0
	for _, file := range files {
		content, readErr := os.ReadFile(file)
		require.NoError(t, readErr)
		for i, line := range strings.Split(string(content), "\n") {
			text := strings.TrimSpace(line)
			if strings.HasPrefix(text, "#") || strings.Contains(text, "pkill") || !start.MatchString(text) {
				continue
			}
			starts++
			assert.Contains(t, text, off, "%s:%d starts a server", file, i+1)
		}
	}
	require.GreaterOrEqual(t, starts, 6, "the pattern no longer finds the starts it is known to find")

	// A compose file starts the image's server. The production ones are for people.
	composes, err := filepath.Glob(filepath.Join(root, "deploy", "docker-compose", "*.yml"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(composes), 3)
	for _, file := range composes {
		if name := filepath.Base(file); name == "docker-compose.yml" || name == "docker-compose.prod.yml" {
			continue
		}
		content, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.Contains(t, string(content), off, "%s starts a server", file)
	}

	// The settings files for development turn it off too, for a start by hand.
	for _, name := range []string{"development.yaml", "testing.yaml"} {
		settings := viper.New()
		settings.SetConfigFile(filepath.Join(root, "configs", name))
		require.NoError(t, settings.ReadInConfig())
		assert.True(t, settings.IsSet("discovery.automatic"), "%s: discovery.automatic", name)
		assert.False(t, settings.GetBool("discovery.automatic"), "%s: discovery.automatic", name)
	}
}
