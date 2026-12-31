package database

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/version"
)

// Every running server has a row in running_servers that it renews, and server_requirement holds
// the lowest step a server must know to use the database (provider.CheckServerStep). Times are the
// database's, so the clocks and time zones of the servers do not count.

var (
	// serverRenewEvery is how often a server renews its row; serverGoneAfter is how long a row counts
	// without a renewal. Both are variables for the tests.
	serverRenewEvery = 5 * time.Second
	serverGoneAfter  = 60 * time.Second
)

// serverRenewLimit bounds one renewal. A variable for the tests.
var serverRenewLimit = 10 * time.Second

func createServerList(db *gorm.DB, _ *logging.Logger) error {
	for _, statement := range []string{
		"CREATE TABLE IF NOT EXISTS server_requirement (id integer PRIMARY KEY, oldest_step integer NOT NULL)",
		"CREATE TABLE IF NOT EXISTS running_servers (id varchar(36) PRIMARY KEY, step integer NOT NULL, " +
			"version varchar(100) NOT NULL, host varchar(255) NOT NULL, renewed_at bigint NOT NULL)",
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	reached("inside server list", db)
	insert := "INSERT INTO server_requirement (id, oldest_step) VALUES (1, 0) ON CONFLICT (id) DO NOTHING"
	if db.Name() == "mysql" {
		insert = "INSERT IGNORE INTO server_requirement (id, oldest_step) VALUES (1, 0)"
	}
	return db.Exec(insert).Error
}

// databaseNow is the database's clock in whole seconds since 1970.
func databaseNow(db *gorm.DB) string {
	switch db.Name() {
	case "postgres":
		return "CAST(EXTRACT(EPOCH FROM clock_timestamp()) AS bigint)"
	case "mysql":
		return "UNIX_TIMESTAMP()"
	default:
		return "CAST(strftime('%s','now') AS integer)"
	}
}

func goneAfterSeconds() int { return int(serverGoneAfter / time.Second) }

// readInt reads one number on db, for provider.CheckServerStep.
func readInt(db *gorm.DB) provider.ReadInt {
	return func(query string) (int, bool, error) {
		var values []int
		err := db.Session(&gorm.Session{NewDB: true}).Raw(query).Scan(&values).Error
		if err != nil || len(values) == 0 {
			return 0, false, err
		}
		return values[0], true, nil
	}
}

// runningServer is a row of running_servers that is still renewed.
type runningServer struct {
	ID      string
	Step    int
	Version string
	Host    string
}

func runningServers(db *gorm.DB) ([]runningServer, error) {
	var servers []runningServer
	err := db.Raw("SELECT id, step, version, host FROM running_servers WHERE renewed_at > "+databaseNow(db)+" - ? ORDER BY id",
		goneAfterSeconds()).Scan(&servers).Error
	return servers, err
}

// serving keeps the row of this server renewed until stop.
type serving struct {
	id     string
	cancel context.CancelFunc
	done   chan struct{}
}

// stop ends the renewal and removes the row, so that a step does not wait for a server that is gone.
// A row that cannot be removed expires by itself.
func (s *serving) stop(db *gorm.DB) error {
	s.cancel()
	<-s.done
	return removeServer(db, s.id)
}

// removeServer takes a server off the list, also one whose key is lost.
func removeServer(db *gorm.DB, id string) error {
	limited, done := context.WithTimeout(context.WithValue(context.Background(), passRefusal{}, true), serverRenewLimit)
	defer done()
	return db.WithContext(limited).Exec("DELETE FROM running_servers WHERE id = ?", id).Error
}

// startServing writes the row of this server, which knows step, and starts renewing it. With each
// renewal it reads the key row: a key that no longer fits takes the server off the list.
func startServing(db *gorm.DB, logger *logging.Logger, step int, key *keyWatch) (*serving, error) {
	log := logger.WithFields(map[string]any{"component": "database"})
	// Both statements are bounded: a locked table ends the start instead of hanging it.
	limited, done := context.WithTimeout(context.Background(), serverRenewLimit)
	err := db.WithContext(limited).Exec("DELETE FROM running_servers WHERE renewed_at <= "+databaseNow(db)+" - ?",
		goneAfterSeconds()).Error
	done()
	if err != nil {
		log.WithFields(map[string]any{"error": err.Error()}).Warn("Failed to remove the rows of stopped servers")
	}
	id := uuid.NewString()
	wait := &upgradeWait{logger: logger, limit: upgradeWaitLimit}
	if err := wait.retry("the server list", func() error {
		limited, done := context.WithTimeout(context.Background(), serverRenewLimit)
		defer done()
		return renewServer(limited, db, id, step)
	}); err != nil {
		return nil, fmt.Errorf("failed to enter this server in the server list: %w", err)
	}

	// Read again now that the server is listed: the key can have changed before.
	reached("listed", db)
	unfit := key.atStart(db)
	if unfit == nil {
		unfit = key.refuseWrites(db)
	}
	if unfit != nil {
		if removeErr := removeServer(db, id); removeErr != nil {
			log.WithFields(map[string]any{"error": removeErr.Error()}).Warn("Failed to remove this server from the server list; its row expires by itself")
		}
		return nil, unfit
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &serving{id: id, cancel: cancel, done: make(chan struct{})}
	every := serverRenewEvery
	go func() {
		defer close(s.done)
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		failing := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			limited, done := context.WithTimeout(ctx, serverRenewLimit)
			err := renewServer(limited, db, id, step)
			done()
			switch {
			case ctx.Err() != nil:
				return
			case err != nil && !failing:
				log.WithFields(map[string]any{"error": err.Error()}).Error("Failed to renew this server in the server list")
			case err == nil && failing:
				log.Info("Renewed this server in the server list again")
			}
			failing = err != nil

			limited, done = context.WithTimeout(ctx, serverRenewLimit)
			why := key.atRenewal(limited, db)
			done()
			// A mismatch that was read counts also when a stop arrived meanwhile.
			if why != nil {
				// Writes are refused first, then the server leaves the list, then the caller hears of it.
				key.refused.Store(&why)
				removeErr := removeServer(db, id)
				// Logged aside: a log nobody reads must not hold up the stop.
				go func() {
					if removeErr != nil {
						log.WithFields(map[string]any{"error": removeErr.Error()}).Warn("Failed to remove this server from the server list; its row expires by itself")
					}
					log.Error(why.Error())
				}()
				close(key.lost)
				return
			}
		}
	}()
	return s, nil
}

// renewServer writes the row where the database still admits this server, and says why where it does
// not. One statement that commits by itself locks the requirement, checks it and writes: a server cut
// off from the network leaves no lock behind that would hold back a step.
func renewServer(ctx context.Context, db *gorm.DB, id string, step int) error {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	db = db.WithContext(ctx)
	share, renew := "", "ON CONFLICT (id) DO UPDATE SET renewed_at = "
	switch db.Name() {
	case "postgres":
		share = " FOR SHARE"
	case "mysql":
		share = " LOCK IN SHARE MODE" // MariaDB and MySQL 5.7 have no FOR SHARE
		renew = "ON DUPLICATE KEY UPDATE renewed_at = "
	}
	if err := db.Exec("INSERT INTO running_servers (id, step, version, host, renewed_at) SELECT ?, ?, ?, ?, "+
		databaseNow(db)+" FROM server_requirement WHERE id = 1 AND oldest_step <= ?"+share+" "+
		renew+databaseNow(db), id, step, version.Version, host, step).Error; err != nil {
		return err
	}
	// MySQL counts no row where the time did not change, so the check reads the requirement.
	return provider.CheckServerStep(step, readInt(db))
}
