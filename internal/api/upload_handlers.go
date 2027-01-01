package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/sync"
)

const backupUploadRouteName = "backup-upload"

// uploadForm is the room that multipart/form-data takes around the file.
const uploadForm = 64 << 10

// errUploadTooLarge is a file above the limit, as sent.
var errUploadTooLarge = errors.New("the upload is too large")

// UploadBackup takes a backup file a person has and adds it to the list of backups. It restores
// nothing: the entry is put back or staged as any other. The file is checked before it is stored, so
// the list never holds one that cannot be opened. The route has no body limit of the middleware: the
// limit is here, and nothing is read without the admin key.
func (ih *ImportHandlers) UploadBackup(w http.ResponseWriter, r *http.Request) {
	if !ih.requireAdmin(w, r) {
		return
	}
	// One at a time: each one holds up to 1 GiB of disk while it is checked.
	if !ih.uploading.TryLock() {
		ih.refuseUpload(w, r, http.StatusConflict, "Another file is being uploaded. Try again when it is done.")
		return
	}
	defer ih.uploading.Unlock()

	limit := ih.syncEngine.UploadLimit()
	if r.ContentLength > limit+uploadForm {
		ih.refuseUploadError(w, r, errUploadTooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+uploadForm)
	dir, err := os.MkdirTemp("", "shelly-upload-")
	if err != nil {
		ih.refuseUploadError(w, r, fmt.Errorf("%w: %w", errNotReceived, err))
		return
	}
	defer func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			ih.logger.Warn("A temporary upload directory was not removed", "path", dir, "error", removeErr)
		}
	}()

	upload, err := receiveUpload(r, dir, limit)
	if err != nil {
		ih.refuseUploadError(w, r, fmt.Errorf("%w: %w", errNotReceived, err))
		return
	}
	var other string
	if upload.Devices, other, err = ih.checkUploaded(r.Context(), upload.Path, dir); err != nil {
		// Nothing is stored yet, so whatever failed, nothing was added.
		ih.refuseUploadError(w, r, fmt.Errorf("%w: %w", errNotOpened, err))
		return
	}
	upload.RequestedBy = requesterFrom(r)
	id, err := ih.syncEngine.StoreUpload(r.Context(), upload)
	if err != nil {
		ih.refuseUploadError(w, r, err)
		return
	}
	answer := map[string]any{"backup_id": id, "name": upload.Name}
	if other != "" {
		answer["other_key"] = other
	}
	apiresp.NewResponseWriter(ih.logger).WriteCreated(w, r, answer)
}

var (
	// errNoFile is a request that holds no file, or not all of it.
	errNoFile = errors.New("the file did not arrive")
	// errNotOpened is a file that could not be opened as a backup, whatever the reason.
	errNotOpened = errors.New("the file could not be opened")
	// errNotReceived is a file that the server could not take in.
	errNotReceived = errors.New("the file could not be received")
)

// notOpenedWords answers a failure of the server with a file that is not stored yet.
const notOpenedWords = "The server could not open this file as a backup; its log says why."

// receiveUpload writes the file of the request to dir, under a name that says how it is packed.
func receiveUpload(r *http.Request, dir string, limit int64) (sync.Upload, error) {
	upload := sync.Upload{Path: filepath.Join(dir, "received")}
	parts, err := r.MultipartReader()
	if err != nil {
		return upload, errNoFile
	}
	// The whole request is read before anything is kept of it: the limit is on all of it, and a
	// request that was cut adds nothing.
	received := false
	for {
		part, partErr := parts.NextPart()
		// Not errors.Is: a form that stops inside a delimiter wraps io.EOF. One that stops after a
		// delimiter line or a part header answers io.EOF itself and is taken as closed: the file
		// before it is whole, and a request that was cut fails in the reads below or before this.
		if received && partErr == io.EOF {
			break
		}
		if partErr != nil {
			return upload, readFailure(partErr)
		}
		if received || part.FormName() != "file" {
			continue
		}
		upload.Name = uploadName(part.FileName())
		out, openErr := os.OpenFile(upload.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if openErr != nil {
			return upload, openErr
		}
		n, copyErr := savePart(out, io.LimitReader(part, limit+1))
		if copyErr != nil {
			return upload, copyErr
		}
		if n > limit {
			return upload, errUploadTooLarge
		}
		received = true
	}
	if _, err = io.Copy(io.Discard, r.Body); err != nil { // what follows the form
		return upload, readFailure(err)
	}
	// The name the file is sent under decides nothing: its first bytes say how it is packed.
	head := make([]byte, 4)
	file, err := os.Open(upload.Path)
	if err != nil {
		return upload, err
	}
	n, _ := io.ReadFull(file, head)
	_ = file.Close()
	switch {
	case bytes.HasPrefix(head[:n], []byte{0x1f, 0x8b}):
		upload.Packing = ".gz"
	case bytes.HasPrefix(head[:n], []byte("PK\x03\x04")):
		upload.Packing = ".zip"
	}
	packed := upload.Path + ".sqlite" + upload.Packing
	err = os.Rename(upload.Path, packed)
	upload.Path = packed
	return upload, err
}

// savePart writes a part of the request to out and closes it. An error of the request is a file that
// did not arrive or is too large; an error of out is the server's.
func savePart(out io.WriteCloser, part io.Reader) (int64, error) {
	sent := &notingReader{from: part}
	n, err := io.Copy(out, sent)
	err = errors.Join(err, out.Close())
	if sent.failed != nil {
		return n, readFailure(sent.failed)
	}
	return n, err
}

// notingReader keeps the error that from answered with.
type notingReader struct {
	from   io.Reader
	failed error
}

func (r *notingReader) Read(p []byte) (int, error) {
	n, err := r.from.Read(p)
	if err != nil && err != io.EOF {
		r.failed = err
	}
	return n, err
}

// readFailure tells a body above the limit from one that did not arrive.
func readFailure(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return errUploadTooLarge
	}
	return fmt.Errorf("%w: %w", errNoFile, err)
}

// checkUploaded opens the file as a put back does, with the further checks of an upload, and returns
// how many devices it holds and the id of its key, where that is not this server's.
func (ih *ImportHandlers) checkUploaded(ctx context.Context, path, dir string) (int, string, error) {
	opened, err := database.OpenUpload(ctx, path, dir, ih.logger)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = opened.Close() }()
	var devices int64
	if err = opened.GetDB().WithContext(ctx).Model(&database.Device{}).Count(&devices).Error; err != nil {
		return 0, "", err
	}
	keys, err := ih.restoreKeys(ctx, database.RestoreKeys{})
	if err != nil {
		return 0, "", err
	}
	other, err := keys.OtherKeyOf(ctx, opened.GetDB())
	return int(devices), other, err
}

// refuseUpload answers an upload that added nothing.
func (ih *ImportHandlers) refuseUpload(w http.ResponseWriter, r *http.Request, status int, reason string) {
	apiresp.NewResponseWriter(ih.logger).WriteError(w, r, status, apiresp.ErrCodeBadRequest, reason+" Nothing was added.", nil)
}

// refuseUploadError says why the file was not taken, in words for the person who sent it.
func (ih *ImportHandlers) refuseUploadError(w http.ResponseWriter, r *http.Request, err error) {
	var refused *restore.CheckError
	status := http.StatusUnprocessableEntity
	var reason string
	switch {
	case errors.Is(err, errUploadTooLarge), errors.Is(err, sync.ErrExportTooLarge):
		reason = fmt.Sprintf("This file is larger than %d MiB, the most the page takes. Nothing was added.", ih.syncEngine.UploadLimit()>>20)
		if ih.restoreLive != "" {
			reason += " To put it back, stop the server and run this on the server itself: shelly-manager restore <file>"
		}
		apiresp.NewResponseWriter(ih.logger).WriteError(w, r, http.StatusRequestEntityTooLarge, apiresp.ErrCodeRequestTooLarge, reason, nil)
		return
	case errors.Is(err, errNoFile):
		status, reason = http.StatusBadRequest, "The file did not arrive."
	case errors.Is(err, database.ErrNewerDatabase):
		reason = "This file is from a newer version of Shelly Manager."
	case errors.Is(err, database.ErrNotWholeBackup):
		reason = "This file is not a whole backup, or it is from a version before 0.7.0-beta.0."
	case errors.Is(err, database.ErrForeignObject):
		reason = "This file holds something a backup never holds."
	case errors.As(err, &refused) && refused.TooLarge:
		reason = "This file unpacks to more than 1 GiB."
	case errors.As(err, &refused):
		reason = "This file is damaged or is no backup."
	case errors.Is(err, errNotOpened): // after the reasons that say more
		reason = notOpenedWords
	case errors.Is(err, errNotReceived): // also after them: what the request did is not the server's
		ih.logger.Error("Upload: the file was not received", "error", err)
		ih.refuseUpload(w, r, http.StatusInternalServerError, notOpenedWords)
		return
	default:
		ih.logger.Error("Upload: the file was not taken", "error", err)
		apiresp.NewResponseWriter(ih.logger).WriteInternalError(w, r, err)
		return
	}
	ih.logger.Warn("Upload: file refused", "error", err)
	ih.refuseUpload(w, r, status, reason)
}

// uploadName is the name an uploaded file has in the list: its own, without folders, the endings of a
// backup and characters that do not print, and at most 100 long. It never becomes a path.
func uploadName(sent string) string {
	name := sent[strings.LastIndexAny(sent, `/\`)+1:]
	name = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return -1
		}
		return c
	}, strings.ToValidUTF8(name, ""))
	for _, ending := range []string{".gz", ".zip", ".sqlite", ".db"} {
		if len(name) >= len(ending) && strings.EqualFold(name[len(name)-len(ending):], ending) {
			name = name[:len(name)-len(ending)]
		}
	}
	if runes := []rune(name); len(runes) > 100 {
		name = string(runes[:100])
	}
	if name = strings.TrimSpace(name); name == "" {
		return "Uploaded backup"
	}
	return name
}
