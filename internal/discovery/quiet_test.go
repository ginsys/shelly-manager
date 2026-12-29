package discovery

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// roundTrip answers the scan's requests without a network.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// endless is an answer that does not end; it fails after 1 MiB so that a read without a limit ends.
type endless struct{ read int }

func (e *endless) Read(p []byte) (int, error) {
	if e.read >= 1<<20 {
		return 0, io.ErrUnexpectedEOF
	}
	for i := range p {
		p[i] = 'x'
		if e.read+i < len(`{"id":"`) {
			p[i] = `{"id":"`[e.read+i]
		}
	}
	e.read += len(p)
	return len(p), nil
}

// ginsys/shelly-manager#1126: the scan reads every address by itself, so it reads no more than 64 KiB.
func TestCheckDevice_ReadsALimitedAnswer(t *testing.T) {
	scanner := NewScanner(time.Second, 1)
	answer := &endless{}
	scanner.httpClient.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(answer)}, nil
	})
	if device := scanner.checkDevice(context.Background(), "192.0.2.1"); device != nil {
		t.Errorf("an answer that does not end gave a device")
	}
	if answer.read == 0 || answer.read > 64<<10 {
		t.Errorf("read %d bytes", answer.read)
	}
}

// ginsys/shelly-manager#1126: a scan runs every 15 minutes, so it writes nothing at Info or above and
// nothing on the standard output, whatever it finds.
func TestScanNetwork_IsQuiet(t *testing.T) {
	dir := t.TempDir()
	logger, err := logging.New(logging.Config{Level: "info", Format: "json", Output: filepath.Join(dir, "scan.log")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logger.Close() })
	stdout, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	before := os.Stdout
	os.Stdout = stdout
	t.Cleanup(func() {
		os.Stdout = before
		_ = stdout.Close()
	})
	scanner := NewScannerWithLogger(time.Second, 2, logger)
	scanner.httpClient.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK,
			Body: io.NopCloser(strings.NewReader(`{"type":"SHPLG-S","mac":"68C63A000001","auth":false}`))}, nil
	})

	found, err := scanner.ScanNetwork(context.Background(), "192.0.2.0/30")

	os.Stdout = before
	if err != nil || len(found) != 4 {
		t.Fatalf("control: the scan found %d devices: %v", len(found), err)
	}
	for _, name := range []string{"scan.log", "stdout"} {
		written, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if len(written) != 0 {
			t.Errorf("%s:\n%s", name, written)
		}
	}
}
