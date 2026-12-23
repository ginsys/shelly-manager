package database_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// proxy stands between a server and its database. While it is cut, nothing passes and no
// connection ends; what was held arrives when it returns.
type proxy struct {
	mu   sync.Mutex
	held chan struct{} // closed when the proxy passes again; nil while it does

	losing atomic.Bool
	lost   atomic.Int32 // the commits it has dropped
	ended  chan struct{}
}

// loseCommits makes the proxy drop each COMMIT from now on, with all that follows on its connection,
// and keep that connection open towards the database: a network cut just before the commit.
func (p *proxy) loseCommits() { p.losing.Store(true) }

// isCommit is true for the COMMIT of the MySQL driver and of the PostgreSQL one.
func isCommit(sent []byte) bool {
	return bytes.Contains(sent, []byte("\x03COMMIT")) || bytes.Contains(sent, []byte("commit\x00"))
}

func (p *proxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held == nil {
		p.held = make(chan struct{})
	}
}

func (p *proxy) restore() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held != nil {
		close(p.held)
		p.held = nil
	}
}

func (p *proxy) wait() {
	p.mu.Lock()
	held := p.held
	p.mu.Unlock()
	if held != nil {
		<-held
	}
}

func (p *proxy) pass(to, from net.Conn) {
	defer func() { _ = to.Close() }()
	buf := make([]byte, 32*1024)
	for {
		n, err := from.Read(buf)
		p.wait()
		if p.losing.Load() && isCommit(buf[:n]) {
			p.lost.Add(1)
			<-p.ended
			return
		}
		if n > 0 {
			if _, werr := to.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// through returns cfg with the database reached over a proxy.
func through(t *testing.T, cfg provider.DatabaseConfig) (*proxy, provider.DatabaseConfig) {
	t.Helper()
	var address string
	if cfg.Provider == "postgresql" {
		parsed, err := url.Parse(cfg.DSN)
		require.NoError(t, err)
		address = parsed.Host
	} else {
		_, rest, _ := strings.Cut(cfg.DSN, "tcp(")
		address, _, _ = strings.Cut(rest, ")")
	}
	require.NotEmpty(t, address)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	p := &proxy{ended: make(chan struct{})}
	t.Cleanup(func() { close(p.ended) })
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				p.wait()
				server, err := net.Dial("tcp", address)
				if err != nil {
					_ = client.Close()
					return
				}
				go p.pass(server, client)
				p.pass(client, server)
			}()
		}
	}()
	cfg.DSN = strings.Replace(cfg.DSN, address, listener.Addr().String(), 1)
	return p, cfg
}

// deviceRows is what a server's apply writes to.
func deviceRows(t *testing.T, db *database.Manager) []map[string]any {
	t.Helper()
	var all []map[string]any
	for _, table := range []string{"devices", "device_configs", "desired_config_history"} {
		var rows []map[string]any
		require.NoError(t, db.GetDB().Raw("SELECT * FROM "+table+" ORDER BY id").Scan(&rows).Error)
		all = append(all, rows...)
	}
	require.NotEmpty(t, all)
	return all
}

func createProbe(db *gorm.DB) error { return db.Exec("CREATE TABLE probe_step (id integer)").Error }

// A server that is cut off between what a renewal writes and its commit holds no lock: a step still
// runs once the row of that server has expired.
func TestUpgradeProviders_ACutBeforeACommitHoldsNothing(t *testing.T) {
	for _, target := range database.ServerTargets() {
		t.Run(target.Name, func(t *testing.T) {
			database.ShortServerTimes(t)
			direct := target.Open(t)
			link, cfg := through(t, direct)
			server := startServer(t, cfg)
			t.Cleanup(link.restore) // runs before the server closes
			link.loseCommits()
			watcher := startServer(t, direct)
			before := database.LastRenewal(t, server.db)
			time.Sleep(2 * time.Second) // some renewals
			require.Greater(t, database.LastRenewal(t, watcher.db), before, "control: rows are renewed meanwhile")
			require.NoError(t, watcher.db.Close())
			// Control: the proxy does drop a commit.
			go func() {
				_ = server.db.GetDB().Transaction(func(tx *gorm.DB) error { return tx.Exec("SELECT 1").Error })
			}()
			require.Eventually(t, func() bool { return link.lost.Load() > 0 }, 10*time.Second, 10*time.Millisecond,
				"the proxy lets a commit pass")
			link.cut()

			database.AddStep(t, database.HighestStep()+1, createProbe)
			logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
			require.NoError(t, err)
			direct.LogLevel = "silent"
			started := make(chan error, 1)
			go func() {
				db, err := database.NewManagerWithLogger(direct, logger)
				if err == nil {
					err = db.Close()
				}
				started <- err
			}()
			select {
			case err := <-started:
				require.NoError(t, err)
			case <-time.After(time.Minute):
				t.Fatal("the step did not run: the cut-off server still holds a lock")
			}
		})
	}
}

// A server that was cut off while it applied writes nothing once a newer server has upgraded, is not
// ready and gets no new connection.
func TestUpgradeProviders_ACutOffServerWritesNothing(t *testing.T) {
	for _, target := range database.ServerTargets() {
		t.Run(target.Name, func(t *testing.T) {
			database.ShortServerTimes(t)
			direct := target.Open(t)
			link, cfg := through(t, direct)
			old := startServer(t, cfg)

			writing, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			addr := standInDevice(t, func() {
				once.Do(func() { close(writing); <-release })
			})
			var free sync.Once
			unblock := func() { free.Do(func() { close(release) }); link.restore() }
			t.Cleanup(unblock) // runs before the servers close
			id := addStandIn(t, old, addr)

			answered := make(chan struct{})
			go func() {
				defer close(answered)
				old.apply(id, "written-by-the-old-server")
			}()
			select {
			case <-writing:
			case <-time.After(30 * time.Second):
				t.Fatal("the old server never wrote to the device")
			}
			link.cut()

			database.AddStep(t, database.HighestStep()+1, createProbe)
			newer := startServer(t, direct)
			before := deviceRows(t, newer.db)

			unblock()
			select {
			case <-answered:
			case <-time.After(2 * time.Minute):
				t.Fatal("the old server's apply did not end")
			}
			time.Sleep(time.Second) // what the proxy held has arrived
			assert.Equal(t, before, deviceRows(t, newer.db), "the old server wrote")
			status, body := old.call(http.MethodGet, "/readyz", "")
			assert.Equal(t, http.StatusServiceUnavailable, status, body)
			assert.ErrorContains(t, old.db.Ready(context.Background()), "newer version")
		})
	}
}
