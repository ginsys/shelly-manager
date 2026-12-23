package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// certCheckInterval is how often, at most, the certificate files are read again.
const certCheckInterval = 10 * time.Second

// serverTLS is the TLS configuration of server.tls.cert_file and key_file: nil when neither is set,
// an error that names the setting when only one is, or when the pair cannot be used. warn gets each
// new fault of a later read.
func serverTLS(certFile, keyFile string, warn func(error)) (*tls.Config, error) {
	switch {
	case certFile == "" && keyFile == "":
		return nil, nil
	case certFile == "":
		return nil, errors.New("server.tls.cert_file is not set: HTTPS needs it and server.tls.key_file, or neither")
	case keyFile == "":
		return nil, errors.New("server.tls.key_file is not set: HTTPS needs it and server.tls.cert_file, or neither")
	}
	reloader, err := newCertReloader(certFile, keyFile, certCheckInterval, warn)
	if err != nil {
		return nil, err
	}
	return reloader.tlsConfig(), nil
}

// certReloader serves a certificate and key from two files and picks up a renewed pair without a
// restart: a handshake reads the files again once per interval. It reads by path, so it follows the
// symlink swap that replaces a Kubernetes Secret. A pair it cannot use leaves the previous one in
// place. Safe for concurrent use.
type certReloader struct {
	certFile, keyFile string
	interval          time.Duration
	warn              func(error)

	mu              sync.Mutex
	pair            *tls.Certificate
	certPEM, keyPEM []byte // the files pair was made from
	checked         time.Time
	reported        [sha256.Size]byte // the fault already reported, zero after a good read
}

func newCertReloader(certFile, keyFile string, interval time.Duration, warn func(error)) (*certReloader, error) {
	r := &certReloader{certFile: certFile, keyFile: keyFile, interval: interval, warn: warn}
	if _, err := r.load(); err != nil {
		return nil, err
	}
	r.checked = time.Now()
	return r, nil
}

func (r *certReloader) tlsConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: r.certificate}
}

func (r *certReloader) certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := time.Now(); now.Sub(r.checked) >= r.interval {
		r.checked = now
		seen, err := r.load()
		switch {
		case err == nil:
			r.reported = [sha256.Size]byte{}
		case seen != r.reported:
			r.reported = seen
			r.warn(err)
		}
	}
	return r.pair, nil
}

// load reads both files and takes their pair when they changed. With an error, seen stands for what
// was found, so that an unchanged fault is reported once. The caller holds mu, or owns r alone.
func (r *certReloader) load() (seen [sha256.Size]byte, err error) {
	certPEM, err := os.ReadFile(r.certFile)
	if err != nil {
		err = fmt.Errorf("server.tls.cert_file: %w", err)
		return sha256.Sum256([]byte(err.Error())), err
	}
	keyPEM, err := os.ReadFile(r.keyFile)
	if err != nil {
		err = fmt.Errorf("server.tls.key_file: %w", err)
		return sha256.Sum256([]byte(err.Error())), err
	}
	if bytes.Equal(certPEM, r.certPEM) && bytes.Equal(keyPEM, r.keyPEM) {
		return seen, nil
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		// The parse error says what is wrong and quotes nothing from the files.
		err = fmt.Errorf("server.tls.cert_file and server.tls.key_file: %w", err)
		return sha256.Sum256(bytes.Join([][]byte{certPEM, keyPEM}, []byte{0})), err
	}
	r.pair, r.certPEM, r.keyPEM = &pair, certPEM, keyPEM
	return seen, nil
}
