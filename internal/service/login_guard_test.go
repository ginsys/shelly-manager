package service

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ginsys/shelly-manager#1220: only the two builders give a client a stored login, and both refuse a
// lost one. A new place that does so refuses it too, or goes through them.
func TestOnlyTheClientBuildersSetALogin(t *testing.T) {
	var found []string
	require.NoError(t, filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		source, err := os.ReadFile(path)
		if strings.Contains(string(source), "WithAuth(") && !strings.Contains(string(source), "func WithAuth(") {
			found = append(found, filepath.ToSlash(path))
		}
		return err
	}))

	assert.ElementsMatch(t, []string{"../configuration/service.go", "../service/service.go"}, found)
}
