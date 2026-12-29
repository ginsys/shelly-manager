package api

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// uploadServer serves the rig on a real connection, with the server timeouts of a release, and gives
// the upload route a short deadline.
func uploadServer(t *testing.T, rig *putBackRig, deadline time.Duration) net.Conn {
	t.Helper()
	previous := backupDeadline
	backupDeadline = deadline
	t.Cleanup(func() { backupDeadline = previous })
	server := httptest.NewUnstartedServer(rig.router)
	server.Config.ReadHeaderTimeout = 10 * time.Second
	server.Config.IdleTimeout = 2 * time.Minute
	server.Start()
	t.Cleanup(server.Close)
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() }) // before the server's Close, which waits for the request
	require.NoError(t, conn.SetDeadline(time.Now().Add(time.Minute)))
	return conn
}

// A client that stops in the middle of the file is cut off at the deadline of the route, and what the
// upload held is free again.
func TestUpload_AStalledClient(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	conn := uploadServer(t, rig, time.Second)

	_, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: example.com\r\nUser-Agent: upload-test\r\n"+
		"Authorization: Bearer admin-test-key\r\nContent-Type: multipart/form-data; boundary=x\r\n"+
		"Content-Length: 1000000\r\n\r\n"+
		"--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"house.sqlite\"\r\n\r\nmade up", uploadPath)
	require.NoError(t, err)
	entries := func() int {
		found, readErr := os.ReadDir(temporary)
		require.NoError(t, readErr)
		return len(found)
	}
	require.Eventually(t, func() bool { return entries() == 1 }, 10*time.Second, 10*time.Millisecond, "the upload started")

	assert.Eventually(t, func() bool {
		if !rig.handler.ImportHandlers.uploading.TryLock() {
			return false
		}
		rig.handler.ImportHandlers.uploading.Unlock()
		return true
	}, 10*time.Second, 50*time.Millisecond, "the lock is free")
	assert.Eventually(t, func() bool { return entries() == 0 }, 10*time.Second, 50*time.Millisecond, "no temporary directory")
	within, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	open, err := rig.handler.Gate().Close(within)
	if assert.NoError(t, err, "the request gate is free") {
		open()
	}
	assert.Empty(t, rig.backups(t))
}

// The deadline on the connection ends with its request: the next one on it is served.
func TestUpload_TheDeadlineDoesNotStay(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	const deadline = 2 * time.Second
	conn := uploadServer(t, rig, deadline)
	answers := bufio.NewReader(conn)
	exchange := func(req *http.Request) int {
		require.NoError(t, req.Write(conn))
		answer, err := http.ReadResponse(answers, req)
		require.NoError(t, err)
		_, err = io.Copy(io.Discard, answer.Body)
		require.NoError(t, err)
		require.NoError(t, answer.Body.Close())
		return answer.StatusCode
	}

	require.Equal(t, http.StatusUnprocessableEntity, exchange(uploadRequest(t, "house.sqlite", []byte("made up"))))
	time.Sleep(deadline + 500*time.Millisecond)

	list := uploadRequest(t, "house.sqlite", nil)
	list.Method, list.Body, list.ContentLength = http.MethodGet, http.NoBody, 0
	list.URL.Path, list.RequestURI = "/api/v1/export/backups", ""
	list.Header.Del("Content-Type")
	assert.Equal(t, http.StatusOK, exchange(list))
}

// The whole request is read before the file is stored, so a request that is refused or cut after the
// file adds nothing.
func TestUpload_ReadsToTheEnd(t *testing.T) {
	file := madeElsewhere(t)
	body := func(after func(form *multipart.Writer)) (*bytes.Buffer, string) {
		var sent bytes.Buffer
		form := multipart.NewWriter(&sent)
		part, err := form.CreateFormFile("file", "house.sqlite.gz")
		require.NoError(t, err)
		_, err = part.Write(file)
		require.NoError(t, err)
		after(form)
		return &sent, form.FormDataContentType()
	}
	cases := map[string]struct {
		after  func(form *multipart.Writer)
		status int
	}{
		"too large after the file": {func(form *multipart.Writer) {
			require.NoError(t, form.WriteField("other", strings.Repeat("a", 33<<20)))
			require.NoError(t, form.Close())
		}, http.StatusRequestEntityTooLarge},
		"too large after the form": {func(form *multipart.Writer) {
			require.NoError(t, form.Close())
			require.NoError(t, form.WriteField("epilogue", strings.Repeat("a", 33<<20)))
		}, http.StatusRequestEntityTooLarge},
		"cut after the file": {func(form *multipart.Writer) {
			require.NoError(t, form.WriteField("other", "half"))
		}, http.StatusBadRequest},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			rig := newPutBackRig(t, sqliteExportConfig(t), true)
			sent, contentType := body(c.after)
			req := uploadRequest(t, "house.sqlite", nil)
			req.Header.Set("Content-Type", contentType)
			req.Body = io.NopCloser(sent)
			req.ContentLength = -1
			rr := httptest.NewRecorder()

			rig.router.ServeHTTP(rr, req)

			assert.Equal(t, c.status, rr.Code, rr.Body.String())
			assert.Empty(t, rig.backups(t))
		})
	}
}

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }
func (fullDisk) Close() error              { return nil }

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// A disk that takes no more is the server's error, not a file that did not arrive.
func TestSavePart_SaysWhichSideFailed(t *testing.T) {
	_, err := savePart(fullDisk{}, strings.NewReader("made up"))
	require.ErrorContains(t, err, "no space left on device")
	assert.NotErrorIs(t, err, errNoFile)

	out, err := os.Create(t.TempDir() + "/received")
	require.NoError(t, err)
	_, err = savePart(out, brokenBody{})
	assert.ErrorIs(t, err, errNoFile)
}

// Only a server that restores into a file names the restore command: a SQLite database that is not a
// plain file cannot be restored by it.
func TestUpload_NamesTheCommandOnlyWhereItRestores(t *testing.T) {
	rig := newPutBackRig(t, sqliteExportConfig(t), true)
	rig.handler.ImportHandlers.SetRestoreDatabase(provider.DatabaseConfig{Provider: "sqlite", DSN: ":memory:"})

	rr := rig.upload(t, "house.sqlite", make([]byte, 32<<20+1))

	assert.Equal(t, "This file is larger than 32 MiB, the most the page takes. Nothing was added.", errorMessage(t, rr))
}
