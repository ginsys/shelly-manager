package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// serveExportPath serves what an export wrote at path: a file as it is, a directory as a zip.
// The caller has already checked that path lies inside the export base directory.
func (eh *SyncHandlers) serveExportPath(w http.ResponseWriter, r *http.Request, path string) {
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		eh.serveDirZip(w, r, path)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", filepath.Base(path)))
	setContentTypeForPath(w, path)
	http.ServeFile(w, r, path)
}

// serveDirZip streams a zip of an export directory, built as it is sent (see sync.OpenExportDir for
// what counts as one).
func (eh *SyncHandlers) serveDirZip(w http.ResponseWriter, r *http.Request, path string) {
	rw := apiresp.NewResponseWriter(eh.logger)
	root, err := sync.OpenExportDir(path)
	if err != nil {
		rw.WriteError(w, r, http.StatusForbidden, apiresp.ErrCodeForbidden, "Download path is not an export directory", nil)
		return
	}
	defer func() { _ = root.Close() }()

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.zip\"", filepath.Base(path)))
	sent := &countingWriter{w: w}
	err = sync.ZipExportDir(sent, root)
	if err == nil {
		return
	}
	eh.logger.Error("GitOps export download failed", "path", path, "error", err)
	if sent.n == 0 {
		// Nothing has reached the client: answer with the normal error instead of an empty zip.
		w.Header().Del("Content-Disposition")
		rw.WriteInternalError(w, r, errors.New("could not build the export archive"))
		return
	}
	// The status is sent and a normal return would end the response 200: abort, so the client sees a
	// failed transfer and not an archive with no central directory that was saved without an error.
	panic(http.ErrAbortHandler)
}

// countingWriter counts what reached the client, to tell a failure before the first byte from one after.
type countingWriter struct {
	w http.ResponseWriter
	n int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += n
	return n, err
}
