package provider

import (
	"context"
	"crypto/x509"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// connector is what the pool opens each PostgreSQL connection with. Where the DSN
// names a CA file, the certificate files are read again for each new connection,
// so a renewed CA is used without a restart.
func (p *PostgreSQLProvider) connector(dsn string, connConfig *pgx.ConnConfig, serverStep int) driver.Connector {
	var options []stdlib.OptionOpenDB
	if parsed, err := url.Parse(dsn); err == nil {
		if caFile := parsed.Query().Get("sslrootcert"); caFile != "" && caFile != "system" {
			files := &certificateFiles{dsn: dsn, caFile: caFile, logger: p.logger, start: &connConfig.Config, good: connConfig.Config.Copy()}
			options = append(options, stdlib.OptionBeforeConnect(files.apply))
		}
	}
	return sealConnector(checkServerStep(stdlib.GetConnector(*connConfig, options...), serverStep, false))
}

// certificateFiles keeps the settings of the last read of the certificate files
// that worked. The pool opens connections at the same time, so mu guards it.
type certificateFiles struct {
	dsn, caFile string
	logger      *logging.Logger
	start       *pgconn.Config // as read at the start, never written

	mu       sync.Mutex
	good     *pgconn.Config
	reported string // the fault already logged, empty after a good read
}

// apply gives the settings of one new connection the certificate files as they
// are now. It takes the whole driver configuration, not only its TLS settings:
// the loader of the client certificate sits in an unexported map keyed by the
// TLS config, so a TLS config moved alone silently drops the client certificate.
func (f *certificateFiles) apply(_ context.Context, connConfig *pgx.ConnConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	fresh, err := pgx.ParseConfig(f.dsn)
	switch {
	case err != nil:
		f.report(f.reason())
	case !slices.Equal(servers(&fresh.Config), servers(f.start)):
		f.report("the settings name another server now")
	default:
		f.good, f.reported = &fresh.Config, ""
	}

	next := f.good.Copy()
	next.Host, next.Port, next.Database = f.start.Host, f.start.Port, f.start.Database
	next.User, next.Password = f.start.User, f.start.Password
	next.RuntimeParams = f.start.RuntimeParams
	connConfig.Config = *next
	return nil
}

// reason says why the files were not read, in words of our own: the error of the
// driver's parser quotes the DSN.
func (f *certificateFiles) reason() string {
	data, err := os.ReadFile(f.caFile) // #nosec G304 -- the CA file the DSN names
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "the CA file does not exist"
	case err != nil:
		return "the CA file cannot be read"
	case !x509.NewCertPool().AppendCertsFromPEM(data):
		return "the CA file holds no certificate"
	}
	return "the certificate files cannot be used"
}

func (f *certificateFiles) report(reason string) {
	if reason == f.reported {
		return
	}
	f.reported = reason
	f.logger.WithFields(map[string]any{
		"ca_file":   f.caFile,
		"reason":    reason,
		"component": "database",
	}).Warn("Cannot use the database certificate files, keeping the previous ones")
}

// servers lists the addresses a configuration connects to, in the order it tries them.
func servers(c *pgconn.Config) []string {
	list := []string{fmt.Sprintf("%s:%d", c.Host, c.Port)}
	for _, fallback := range c.Fallbacks {
		list = append(list, fmt.Sprintf("%s:%d", fallback.Host, fallback.Port))
	}
	return list
}
