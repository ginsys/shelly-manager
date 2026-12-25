package provisioning

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"sync"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// caTransport sends each request with the certificate authorities Go read at start and those the file of
// SSL_CERT_FILE holds now. Go itself reads that file once, so without this an agent that keeps running does not
// reach a manager whose CA was renewed. A file that cannot be used changes nothing.
type caTransport struct {
	file   string
	start  *x509.CertPool
	logger *logging.Logger

	mu       sync.Mutex
	content  []byte          // the last good read of the file
	next     *http.Transport // sends with that read
	reported string          // the fault already logged, empty after a good read
}

func newCATransport(file string, logger *logging.Logger) *caTransport {
	start, err := x509.SystemCertPool()
	if err != nil {
		start = x509.NewCertPool()
	}
	return &caTransport{file: file, start: start, logger: logger, next: transportTrusting(start)}
}

// transportTrusting is Go's default transport, with its proxy settings and HTTP/2, and these authorities.
func transportTrusting(roots *x509.CertPool) *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	transport.TLSClientConfig.RootCAs = roots
	return transport
}

// RoundTrip implements http.RoundTripper.
func (c *caTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return c.current().RoundTrip(req)
}

// current reads the file and returns the transport for what it holds.
func (c *caTransport) current() *http.Transport {
	c.mu.Lock()
	defer c.mu.Unlock()

	content, err := os.ReadFile(c.file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c.report("the file does not exist")
	case err != nil:
		c.report("the file cannot be read")
	case len(content) > 0 && bytes.Equal(content, c.content):
		c.reported = ""
	default:
		roots := c.start.Clone()
		if !roots.AppendCertsFromPEM(content) {
			c.report("the file holds no certificate")
			break
		}
		c.next.CloseIdleConnections()
		c.content, c.next, c.reported = content, transportTrusting(roots), ""
	}
	return c.next
}

// report logs a fault of the file once, not at every request.
func (c *caTransport) report(reason string) {
	if reason == c.reported {
		return
	}
	c.reported = reason
	c.logger.WithFields(map[string]any{
		"component": "api_client",
		"ca_file":   c.file,
		"reason":    reason,
	}).Warn("Cannot use the CA file, keeping the certificate authorities in use")
}
