package configuration

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// cutServer stands for a MySQL server with no network: it fails a connect or a query the way a test
// case asks. With waitForEnd it fails only after the caller's context has ended, as a driver does
// whose connection the deadline cut.
type cutServer struct {
	connectErr error
	queryErr   error
	waitForEnd bool
}

func (s *cutServer) fail(ctx context.Context, err error) error {
	if s.waitForEnd {
		<-ctx.Done()
	}
	return err
}

func (s *cutServer) Connect(ctx context.Context) (driver.Conn, error) {
	if s.connectErr != nil {
		return nil, s.fail(ctx, s.connectErr)
	}
	return cutConn{s}, nil
}

func (s *cutServer) Driver() driver.Driver { return nil }

type cutConn struct{ server *cutServer }

func (c cutConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c cutConn) Close() error                        { return nil }
func (c cutConn) Begin() (driver.Tx, error)           { return nil, errors.New("not used") }

func (c cutConn) QueryContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	return nil, c.server.fail(ctx, c.server.queryErr)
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
		"query":   {queryErr: driver.ErrBadConn, waitForEnd: true},
		"connect": {connectErr: cut, waitForEnd: true},
	}
	for name, server := range cases {
		t.Run(name, func(t *testing.T) {
			repo := cutRepository(t, server)
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()

			lock, err := repo.LockDeviceApply(ctx, 1)

			assert.Nil(t, lock)
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})
	}
}

// A fault while the context still runs stays what it was.
func TestApplyLock_AFaultDuringTheWaitIsNotTheContextError(t *testing.T) {
	cases := map[string]*cutServer{
		"query":   {queryErr: driver.ErrBadConn},
		"connect": {connectErr: errors.New("connection cut")},
	}
	for name, server := range cases {
		t.Run(name, func(t *testing.T) {
			repo := cutRepository(t, server)

			lock, err := repo.LockDeviceApply(lockProbeContext(t), 1)

			assert.Nil(t, lock)
			require.Error(t, err)
			assert.NotErrorIs(t, err, context.DeadlineExceeded)
			assert.NotErrorIs(t, err, context.Canceled)
		})
	}
}
