package database

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// A step that older servers cannot work with runs only once no live row is older than it needs: it
// records that need in server_requirement, which refuses the older servers from then on, and ends
// the connections they still hold.

var errOlderServers = errors.New("servers too old for this step still run")

// shutOutOlderServers prepares a step that servers below step.needs cannot work with. It waits
// while such a server runs, then records the need, and ends the connections such servers still
// hold. SQLite has no other connections to end.
func shutOutOlderServers(conn *gorm.DB, wait *upgradeWait, step upgradeStep) error {
	var oldest int
	read := func(conn *gorm.DB) error {
		return conn.Raw("SELECT oldest_step FROM server_requirement WHERE id = 1").Scan(&oldest).Error
	}
	if err := wait.retry("the server list", func() error { return asking(conn, read) }); err != nil {
		return fmt.Errorf("failed to read which servers may use the database: %w", err)
	}
	if step.needs > oldest {
		if err := recordNeed(conn, wait, step.needs); err != nil {
			return err
		}
		oldest = step.needs
	}
	if conn.Name() == "sqlite" {
		return nil
	}
	return endOlderConnections(conn, wait, oldest)
}

func recordNeed(conn *gorm.DB, wait *upgradeWait, needs int) error {
	// The list is read after the lock is held. A PostgreSQL configured for repeatable read would
	// read it as it was before the wait for the lock, without a row committed meanwhile.
	var options []*sql.TxOptions
	if conn.Name() == "postgres" {
		options = append(options, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	}
	for {
		started := time.Now()
		var older []runningServer
		reached("before oldest step", conn)
		record := func(tx *gorm.DB) error {
			if tx.Name() != "sqlite" {
				if err := tx.Exec("SELECT oldest_step FROM server_requirement WHERE id = 1 FOR UPDATE").Error; err != nil {
					return err
				}
				running, err := runningServers(tx)
				if err != nil {
					return err
				}
				for _, server := range running {
					if server.Step < needs {
						older = append(older, server)
					}
				}
				if len(older) > 0 {
					return errOlderServers
				}
			}
			// Only raised: SQLite has no upgrade lock, and another start may have recorded more meanwhile.
			if err := tx.Exec("UPDATE server_requirement SET oldest_step = ? WHERE id = 1 AND oldest_step < ?",
				needs, needs).Error; err != nil {
				return err
			}
			reached("inside oldest step", tx)
			return nil
		}
		transaction := func(conn *gorm.DB) error { return upgradeTransaction(conn, record, options...) }
		var err error
		if conn.Name() == "sqlite" {
			err = transaction(conn)
		} else {
			err = bounded(conn, stepLimit, transaction)
		}
		var what string
		switch {
		case err == nil:
			reached("after oldest step", conn)
			return nil
		case errors.Is(err, errOlderServers):
			names := make([]string, len(older))
			for i, server := range older {
				names[i] = fmt.Sprintf("%s (version %s, step %d)", server.Host, server.Version, server.Step)
			}
			what = "these servers to stop, which are too old for the next step: " + strings.Join(names, ", ")
		case provider.IsLockTimeout(err):
			what = "a lock on the server list"
		default:
			return fmt.Errorf("failed to record which servers may use the database: %w", err)
		}
		if !wait.pause(what, time.Since(started), time.Second) {
			return fmt.Errorf("gave up after waiting %s for %s", wait.limit, what)
		}
	}
}

// olderConnections lists the connections to this database of servers that know less than oldest.
func olderConnections(conn *gorm.DB, oldest int) ([]int64, error) {
	var older []int64
	if conn.Name() == "mysql" {
		for step := provider.ServerListStep; step < oldest; step++ {
			var ids []int64
			// BINARY: MySQL compares names without their case, and two databases may differ in it only.
			if err := conn.Raw("SELECT ID FROM information_schema.processlist WHERE BINARY DB = BINARY DATABASE() " +
				"AND IS_USED_LOCK(" + provider.MySQLTagLock("ID", step) + ") = ID").Scan(&ids).Error; err != nil {
				return nil, err
			}
			older = append(older, ids...)
		}
		return older, nil
	}
	var connections []struct {
		ID  int64
		Tag string
	}
	err := conn.Raw("SELECT pid AS id, application_name AS tag FROM pg_stat_activity "+
		"WHERE datname = current_database() AND application_name LIKE ? AND pid <> pg_backend_pid()",
		provider.ServerTagPrefix+"%").Scan(&connections).Error
	for _, connection := range connections {
		step, parseErr := strconv.Atoi(strings.TrimPrefix(connection.Tag, provider.ServerTagPrefix))
		// A tag without a number is not from a server of this program.
		if parseErr == nil && step < oldest {
			older = append(older, connection.ID)
		}
	}
	return older, err
}

// endOlderConnections ends every connection of a server that knows less than oldest, and returns
// once none is listed.
func endOlderConnections(conn *gorm.DB, wait *upgradeWait, oldest int) error {
	end, right := "SELECT pg_terminate_backend(?)", "the role pg_signal_backend, or one database user for all servers"
	if conn.Name() == "mysql" {
		end, right = "KILL ?", "one database user for all servers"
	}
	for {
		started := time.Now()
		var older []int64
		err := bounded(conn, upgradeQueryLimit, func(conn *gorm.DB) (err error) {
			older, err = olderConnections(conn, oldest)
			return err
		})
		if err != nil {
			return fmt.Errorf("failed to list the connections of older servers: %w", err)
		}
		if len(older) == 0 {
			return nil
		}
		for _, id := range older {
			// A connection that ended by itself meanwhile is no failure; the next list shows it.
			err := bounded(conn, upgradeQueryLimit, func(conn *gorm.DB) error { return conn.Exec(end, id).Error })
			if err != nil && !provider.IsUnknownThread(err) {
				return fmt.Errorf("failed to end a connection of an older server (the database user needs %s): %w", right, err)
			}
		}
		if !wait.pause("the connections of older servers to end", time.Since(started), 200*time.Millisecond) {
			return fmt.Errorf("connections of older servers are still open after %s", wait.limit)
		}
	}
}
