// Package locktest makes a transaction fail as a lock of another connection does, for tests.
package locktest

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

// Commits counts what a failing db began and committed.
type Commits struct {
	began, tried, fail atomic.Int32
	// Between runs after a failed commit's rollback: what another server does before the next try.
	Between func()
}

// Began is how many transactions were begun.
func (c *Commits) Began() int { return int(c.began.Load()) }

// Tried is how many commits were asked for, the failed ones included.
func (c *Commits) Tried() int { return int(c.tried.Load()) }

// FailCommits makes the next n commits on db fail with MySQL's deadlock error, each after its
// transaction is rolled back, so a whole try ran and left nothing. It holds until the test ends.
func FailCommits(t testing.TB, db *gorm.DB, n int) *Commits {
	t.Helper()
	commits := &Commits{}
	commits.fail.Store(int32(n))
	// Both fields: db.ConnPool is that of the configuration, and a session copies the statement's.
	config, statement := db.ConnPool, db.Statement.ConnPool
	failing := &pool{ConnPool: statement, commits: commits}
	db.ConnPool, db.Statement.ConnPool = failing, failing
	t.Cleanup(func() { db.ConnPool, db.Statement.ConnPool = config, statement })
	return commits
}

type pool struct {
	gorm.ConnPool
	commits *Commits
}

func (p *pool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	var conn gorm.ConnPool
	var err error
	switch beginner := p.ConnPool.(type) {
	case gorm.TxBeginner:
		conn, err = beginner.BeginTx(ctx, opts)
	case gorm.ConnPoolBeginner:
		conn, err = beginner.BeginTx(ctx, opts)
	default:
		return nil, gorm.ErrInvalidTransaction
	}
	if err != nil {
		return nil, err
	}
	p.commits.began.Add(1)
	return &transaction{ConnPool: conn, commits: p.commits}, nil
}

type transaction struct {
	gorm.ConnPool
	commits *Commits
}

func (t *transaction) Commit() error {
	t.commits.tried.Add(1)
	if t.commits.fail.Add(-1) >= 0 {
		if err := t.Rollback(); err != nil {
			return err
		}
		if t.commits.Between != nil {
			t.commits.Between()
		}
		return &mysql.MySQLError{Number: 1213, Message: "Deadlock found when trying to get lock (injected by a test)"}
	}
	return t.ConnPool.(gorm.TxCommitter).Commit()
}

func (t *transaction) Rollback() error { return t.ConnPool.(gorm.TxCommitter).Rollback() }
