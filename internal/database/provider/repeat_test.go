package provider

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var errDeadlock = &mysql.MySQLError{Number: 1213, Message: "Deadlock found"}

func TestRepeat(t *testing.T) {
	// failing returns a function that fails with err the first n times, and the count of its runs.
	failing := func(n int, err error) (func() error, *int) {
		runs := 0
		return func() error {
			runs++
			if runs <= n {
				return err
			}
			return nil
		}, &runs
	}

	t.Run("a lock error is repeated", func(t *testing.T) {
		do, runs := failing(2, errDeadlock)
		require.NoError(t, Repeat(context.Background(), do))
		assert.Equal(t, 3, *runs)
	})
	t.Run("a lock that stays ends with the database's error", func(t *testing.T) {
		do, runs := failing(100, errDeadlock)
		assert.Same(t, errDeadlock, Repeat(context.Background(), do))
		assert.Equal(t, 3, *runs)
	})
	t.Run("another error is not repeated", func(t *testing.T) {
		// A commit whose connection was lost carries no lock code: the write may have happened.
		lost := errors.New("invalid connection")
		do, runs := failing(100, lost)
		assert.Same(t, lost, Repeat(context.Background(), do))
		assert.Equal(t, 1, *runs)
	})
	t.Run("an ended context stops the pause", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		do, runs := failing(100, errDeadlock)
		assert.Same(t, errDeadlock, Repeat(ctx, do))
		assert.Equal(t, 1, *runs)
	})
}

func TestRepeatTransaction(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "repeat.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec("CREATE TABLE t (n integer)").Error)

	runs := 0
	require.NoError(t, RepeatTransaction(db.WithContext(context.Background()), func(tx *gorm.DB) error {
		runs++
		require.NoError(t, tx.Exec("INSERT INTO t VALUES (?)", runs).Error)
		if runs == 1 {
			return errDeadlock
		}
		return nil
	}))
	var rows []int
	require.NoError(t, db.Raw("SELECT n FROM t").Scan(&rows).Error)
	assert.Equal(t, []int{2}, rows, "the first try is rolled back, the second is kept")

	// A transaction inside another one runs once: the database may have ended the outer one.
	inner := 0
	err = db.Transaction(func(tx *gorm.DB) error {
		return RepeatTransaction(tx, func(*gorm.DB) error {
			inner++
			return errDeadlock
		})
	})
	assert.ErrorIs(t, err, errDeadlock)
	assert.Equal(t, 1, inner)
}
