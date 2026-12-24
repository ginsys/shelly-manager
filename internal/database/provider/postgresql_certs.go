package provider

import (
	"cmp"
	"context"
	"crypto/x509"
	"database/sql/driver"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// connector is what the pool opens each PostgreSQL connection with. Where the DSN
// names a CA file, the certificate files are read again for each new connection,
// so a renewed CA is used without a restart. Not with a service: its file can
// change any setting between two reads.
func (p *PostgreSQLProvider) connector(dsn string, connConfig *pgx.ConnConfig, serverStep int) driver.Connector {
	var options []stdlib.OptionOpenDB
	query := dsnQuery(dsn)
	caFile := query["sslrootcert"]
	_, service := query["service"]
	if caFile != "" && caFile != "system" && !service && os.Getenv("PGSERVICE") == "" {
		files := &certificateFiles{
			dsn:      dsn,
			caFile:   caFile,
			certFile: cmp.Or(query["sslcert"], os.Getenv("PGSSLCERT")),
			keyFile:  cmp.Or(query["sslkey"], os.Getenv("PGSSLKEY")),
			logger:   p.logger,
			good:     connConfig.Config.Copy(),
		}
		options = append(options, stdlib.OptionBeforeConnect(files.apply))
	}
	return sealConnector(checkServerStep(stdlib.GetConnector(*connConfig, options...), serverStep, false))
}

// dsnQuery reads the query of the DSN as the driver does, the last of a repeated
// key winning. Not net/url: it keeps the blanks around a key, drops a pair that
// holds ";" and reads "+" as a blank.
func dsnQuery(dsn string) map[string]string {
	decode := func(raw string) string {
		// A broken escape yields "": pgx.ParseConfig has refused such a DSN before.
		text, _ := url.PathUnescape(strings.Trim(raw, " "))
		return text
	}
	_, query, _ := strings.Cut(dsn, "?")
	values := map[string]string{}
	for _, pair := range strings.Split(query, "&") {
		key, value, _ := strings.Cut(pair, "=")
		values[decode(key)] = decode(value)
	}
	return values
}

// certificateFiles keeps the settings of the last read of the certificate files
// that worked. The pool opens connections at the same time, so mu guards it.
type certificateFiles struct {
	dsn, caFile, certFile, keyFile string
	logger                         *logging.Logger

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

	if fresh, err := pgx.ParseConfig(f.dsn); err != nil {
		f.report(f.reason())
	} else {
		f.good, f.reported = &fresh.Config, ""
	}

	// The DSN and the environment are those of the start. What else can differ is
	// the password file, and the runtime parameters were set after the parse.
	next := f.good.Copy()
	next.Password, next.RuntimeParams = connConfig.Password, connConfig.RuntimeParams
	connConfig.Config = *next
	return nil
}

// reason says why the files were not read, in words of our own: the error of the
// driver's parser quotes the DSN.
func (f *certificateFiles) reason() string {
	for _, file := range []struct{ name, path string }{
		{"CA", f.caFile}, {"client certificate", f.certFile}, {"client key", f.keyFile},
	} {
		if file.path == "" {
			continue
		}
		data, err := os.ReadFile(file.path) // #nosec G304 -- a certificate file the DSN names
		switch {
		case errors.Is(err, os.ErrNotExist):
			return "the " + file.name + " file does not exist"
		case err != nil:
			return "the " + file.name + " file cannot be read"
		case file.name == "CA" && !x509.NewCertPool().AppendCertsFromPEM(data):
			return "the CA file holds no certificate"
		}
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
	}).Warn("Cannot use the database certificate files, keeping the previous CA")
}
