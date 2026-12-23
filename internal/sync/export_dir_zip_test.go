package sync

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The walk and the open are two steps. A directory swapped for a symlink in between must not be
// followed out of the tree: the open goes through the root, which refuses it.
func TestAddZipFileRefusesAPathThatNowLeavesTheTree(t *testing.T) {
	tree, outside := t.TempDir(), t.TempDir()
	secretPath := filepath.Join(outside, "secret.txt")
	require.NoError(t, os.WriteFile(secretPath, []byte("outside-secret-4711"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(tree, "sub")))
	root, err := os.OpenRoot(tree)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	info, err := os.Lstat(secretPath)
	require.NoError(t, err)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	// The walk saw sub/secret.txt as a regular file; by the time of the open, sub is the link.
	require.Error(t, addZipFile(zw, root, "sub/secret.txt", fs.FileInfoToDirEntry(info)))
	require.NoError(t, zw.Close())
	require.NotContains(t, buf.String(), "outside-secret-4711")
}

// The Lstat and the open are two steps too: a path replaced in between by a link to another directory
// is not the directory that was seen, and is refused.
func TestOpenSameDirRefusesADirectoryOtherThanTheOneSeen(t *testing.T) {
	seenDir, other := t.TempDir(), t.TempDir()
	seen, err := os.Lstat(seenDir)
	require.NoError(t, err)

	root, err := openSameDir(seenDir, seen)
	require.NoError(t, err)
	require.NoError(t, root.Close())

	_, err = openSameDir(other, seen)
	require.Error(t, err)
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(other, link))
	_, err = openSameDir(link, seen)
	require.Error(t, err)
}

// .git belongs to the person who keeps the directory in git, not to the export.
func TestZipExportDirLeavesOutTheMarkerAndGit(t *testing.T) {
	for name, gitIsDir := range map[string]bool{"a git directory": true, "a worktree's git file": false} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(path, content string) {
				full := filepath.Join(dir, path)
				require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o700))
				require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
			}
			write(ExportDirMarker, "")
			write("devices/one.yaml", "a: 1")
			// Only the top level is the person's repository.
			write("devices/.git", "kept")
			if gitIsDir {
				write(".git/config", "[core]")
			} else {
				write(".git", "gitdir: /elsewhere")
			}

			root, err := OpenExportDir(dir)
			require.NoError(t, err)
			defer func() { _ = root.Close() }()
			var buf bytes.Buffer
			require.NoError(t, ZipExportDir(&buf, root))

			archive, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
			require.NoError(t, err)
			var names []string
			for _, file := range archive.File {
				names = append(names, file.Name)
			}
			require.ElementsMatch(t, []string{"devices/one.yaml", "devices/.git"}, names)
		})
	}
}
