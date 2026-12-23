package provider

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"
)

// Which servers may use a database. The upgrade step ServerListStep makes the tables, and a later
// step that an older server cannot work with records the lowest step a server must know.

// ServerListStep is the number of that upgrade step.
const ServerListStep = 3

const oldestStepQuery = "SELECT oldest_step FROM server_requirement WHERE id = 1"

var listMadeQuery = "SELECT COUNT(*) FROM schema_steps WHERE number = " + strconv.Itoa(ServerListStep)

const (
	kindNewerNeeded = "the database needs a newer version of shelly-manager"
	kindRecordLost  = "the database has lost the record of which servers may use it (table server_requirement)"
)

// ServerTagPrefix starts PostgreSQL's application_name of every connection of a server; the highest
// step the server knows follows it.
const ServerTagPrefix = "shelly-manager/"

func serverTag(step int) string { return ServerTagPrefix + strconv.Itoa(step) }

// MySQLTagLock is the SQL name of the lock that tags a connection of a server on MySQL, where a
// client host cannot read the attributes of another host's connections; id is the SQL of the
// connection's id. The name is a contract between versions: a newer server finds the connections of
// an older one by it.
func MySQLTagLock(id string, step int) string {
	return "CONCAT('sm-conn:', " + id + ", ':" + strconv.Itoa(step) + "')"
}

// ReadInt runs a query that answers one number; found is false where it answers no row.
type ReadInt func(query string) (value int, found bool, err error)

// CheckServerStep returns nil where a server that knows the step known may use the database.
func CheckServerStep(known int, read ReadInt) error {
	oldest, found, err := read(oldestStepQuery)
	if err == nil && !found {
		// An interrupted list step leaves the table without its row. Once the step is recorded the row
		// belongs there; it is read again, since another server may just have finished the step.
		made, _, madeErr := read(listMadeQuery)
		if IsMissingTable(madeErr) || (madeErr == nil && made == 0) {
			return nil
		}
		if madeErr != nil {
			return sealError(madeErr)
		}
		if oldest, found, err = read(oldestStepQuery); err == nil && !found {
			return &connectFailure{kind: kindRecordLost}
		}
	}
	switch {
	case IsMissingTable(err):
		return nil
	case err != nil:
		return sealError(err)
	case oldest > known:
		return &connectFailure{kind: kindNewerNeeded,
			detail: fmt.Sprintf("upgrade step %d; this program knows %d", oldest, known)}
	}
	return nil
}

// serverCheckLimit bounds the check of a new connection.
const serverCheckLimit = 5 * time.Second

// stepConnector refuses a new connection to a server that the database no longer admits.
type stepConnector struct {
	driver.Connector
	known int
	// mysql: the connection gets autocommit switched on and takes the lock that tags it.
	mysql bool
}

// checkServerStep returns inner with that check, or inner itself for a server without a step.
func checkServerStep(inner driver.Connector, known int, mysql bool) driver.Connector {
	if known == 0 {
		return inner
	}
	return stepConnector{Connector: inner, known: known, mysql: mysql}
}

func (c stepConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, serverCheckLimit)
	defer cancel()
	read := readOn(ctx, conn)
	// The tag comes first: a connection that read the requirement before a step raised it then holds
	// its tag when that step lists the connections.
	if c.mysql {
		if err = autocommitOn(ctx, conn); err == nil {
			err = takeTagLock(read, c.known)
		}
	}
	if err == nil {
		err = CheckServerStep(c.known, read)
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// autocommitOn overrides a DSN or a server that switches autocommit off or chains transactions: a
// statement outside a transaction would stay uncommitted with its locks held, and a later BEGIN
// would commit it.
func autocommitOn(ctx context.Context, conn driver.Conn) error {
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		return errors.New("the driver cannot run a statement on a new connection")
	}
	if _, err := execer.ExecContext(ctx, "SET autocommit = 1, completion_type = 'NO_CHAIN'", nil); err != nil {
		return sealError(err)
	}
	return nil
}

func takeTagLock(read ReadInt, known int) error {
	taken, _, err := read("SELECT GET_LOCK(" + MySQLTagLock("CONNECTION_ID()", known) + ", 0)")
	switch {
	case err != nil:
		return sealError(err)
	case taken != 1:
		return &connectFailure{kind: "the database did not grant the lock that tags a connection"}
	}
	return nil
}

func readOn(ctx context.Context, conn driver.Conn) ReadInt {
	return func(query string) (int, bool, error) {
		queryer, ok := conn.(driver.QueryerContext)
		if !ok {
			return 0, false, errors.New("the driver cannot query a new connection")
		}
		rows, err := queryer.QueryContext(ctx, query, nil)
		if err != nil {
			return 0, false, err
		}
		defer func() { _ = rows.Close() }()
		row := make([]driver.Value, 1)
		if err = rows.Next(row); err != nil {
			if errors.Is(err, io.EOF) {
				return 0, false, nil
			}
			return 0, false, err
		}
		text, ok := row[0].([]byte)
		if !ok {
			text = fmt.Append(nil, row[0])
		}
		value, err := strconv.Atoi(string(text))
		return value, true, err
	}
}
