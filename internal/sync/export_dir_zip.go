package sync

import (
	"archive/zip"
	"errors"
	"io"
	"io/fs"
	"os"
)

// OpenExportDir opens an export directory to be zipped. A stored path may have been repurposed since
// the export, so only a directory that is not itself a symlink and still holds the export marker is
// opened. The tree is read through the returned root, so a directory swapped for a symlink while the
// zip is built is never followed out of it.
func OpenExportDir(path string) (*os.Root, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("not an export directory")
	}
	root, err := openSameDir(path, info)
	if err != nil {
		return nil, err
	}
	if !hasExportMarker(root) {
		_ = root.Close()
		return nil, errors.New("not an export directory")
	}
	return root, nil
}

func hasExportMarker(root *os.Root) bool {
	marker, err := root.Lstat(ExportDirMarker)
	return err == nil && marker.Mode().IsRegular()
}

// openSameDir opens path as a root and keeps it only if it is the directory seen holds, so a path
// replaced by a symlink between the Lstat and the open is not followed to another directory.
func openSameDir(path string, seen os.FileInfo) (*os.Root, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(seen, opened) {
		_ = root.Close()
		return nil, errors.New("the export directory changed while it was opened")
	}
	return root, nil
}

// ZipExportDir writes the files of an opened export directory to w as a zip. Symlinks are skipped, and
// the marker and a top-level .git are left out. The archive is closed only when every file was added,
// so a failed one has no central directory and cannot pass for a whole one.
func ZipExportDir(w io.Writer, root *os.Root) error {
	zw := zip.NewWriter(w)
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == ExportDirGit {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() || name == ExportDirMarker {
			return nil
		}
		return addZipFile(zw, root, name, d)
	})
	if err != nil {
		return err
	}
	return zw.Close()
}

// addZipFile adds one regular file, opened through the root so a path that now leaves the tree is
// refused. It then checks that what it holds is still the entry the walk saw.
func addZipFile(zw *zip.Writer, root *os.Root, name string, d fs.DirEntry) error {
	seen, err := d.Info()
	if err != nil {
		return err
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(seen, opened) {
		return nil
	}
	hdr, err := zip.FileInfoHeader(opened)
	if err != nil {
		return err
	}
	hdr.Name = name
	hdr.Method = zip.Deflate
	out, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, f)
	return err
}
