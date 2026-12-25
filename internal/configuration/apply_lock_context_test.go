package configuration

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// cutServer stands for a MySQL server with no network: it fails a connect or a query the way a test
// case asks. Where end is set it ends the caller's context first, from inside the driver call, as
// when the end of the wait cuts the connection. No timer takes part.
type cutServer struct {
	connectErr error
	queryErr   error
	end        context.CancelFunc
	failed     bool // a connect or a query of this server ran and failed
}

func (s *cutServer) fail(err error) error {
	s.failed = true
	if s.end != nil {
		s.end()
	}
	return err
}

func (s *cutServer) Connect(context.Context) (driver.Conn, error) {
	if s.connectErr != nil {
		return nil, s.fail(s.connectErr)
	}
	return cutConn{s}, nil
}

func (s *cutServer) Driver() driver.Driver { return nil }

type cutConn struct{ server *cutServer }

func (c cutConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c cutConn) Close() error                        { return nil }
func (c cutConn) Begin() (driver.Tx, error)           { return nil, errors.New("not used") }

func (c cutConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return nil, c.server.fail(c.server.queryErr)
}

// cutRepository is the repository on such a server. Its pool keeps no idle connection, so that each
// lock attempt connects again.
func cutRepository(t *testing.T, server *cutServer) applyLocker {
	t.Helper()
	sqlDB := sql.OpenDB(server)
	sqlDB.SetMaxIdleConns(0)
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	return NewGormConfigRepository(db, nil)
}

// The error of a wait that ended is the context's, also where the driver reports the cut connection
// instead. MySQL does that, and the lock test against a real server failed on it now and then.
func TestApplyLock_AnEndedWaitReturnsTheContextError(t *testing.T) {
	cut := errors.New("connection cut")
	cases := map[string]*cutServer{
		"query":   {queryErr: driver.ErrBadConn},
		"connect": {connectErr: cut},
	}
	for name, server := range cases {
		t.Run(name, func(t *testing.T) {
			repo := cutRepository(t, server)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			server.end = cancel

			lock, err := repo.LockDeviceApply(ctx, 1)

			assert.Nil(t, lock)
			assert.True(t, server.failed, "the driver was not reached")
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

// A fault while the context still runs stays what it was. Driver text is sealed; the lost
// connection keeps its identity.
func TestApplyLock_AFaultDuringTheWaitIsNotTheContextError(t *testing.T) {
	cases := map[string]struct {
		server *cutServer
		want   string
	}{
		"query":   {&cutServer{queryErr: driver.ErrBadConn}, driver.ErrBadConn.Error()},
		"connect": {&cutServer{connectErr: errors.New("connection cut")}, "database operation failed: unclassified error"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			repo := cutRepository(t, tc.server)

			lock, err := repo.LockDeviceApply(context.Background(), 1)

			assert.Nil(t, lock)
			assert.True(t, tc.server.failed, "the driver was not reached")
			require.EqualError(t, err, "could not take the apply lock: "+tc.want)
			if name == "query" {
				require.ErrorIs(t, err, driver.ErrBadConn)
			}
		})
	}
}
