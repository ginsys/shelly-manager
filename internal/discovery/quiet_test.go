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

// ginsys/shelly-manager#1126: a scan runs every 15 minutes, so it writes nothing at Info or above and
// nothing on the standard output, whatever it finds.
func TestScanNetwork_IsQuiet(t *testing.T) {
	dir := t.TempDir()
	logger, err := logging.New(logging.Config{Level: "info", Format: "json", Output: filepath.Join(dir, "scan.log")})
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	before := os.Stdout
	os.Stdout = stdout
	t.Cleanup(func() { os.Stdout = before })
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
