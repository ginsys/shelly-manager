package provider

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A transaction of a running server goes through RepeatTransaction: an upgrade step that alters a
// table ends a transaction on MySQL, and only the helper runs it again. These are the places that
// open one by themselves, with how many times each does.
var ownTransactions = map[string]int{
	"database/upgrade_lock.go":                 1, // the upgrade, which repeats by itself
	"database/upgrade.go":                      2, // the upgrade's steps
	"database/pass.go":                         1, // SQLite, before the server is listed: a busy file fails the start unchanged
	"database/copy.go":                         2, // a read that takes no lock, into a private file
	"database/remove_passwords.go":             1, // a private copy that nobody else opens
	"sync/keep_passwords.go":                   1, // the same: the unpacked backup
	"database/provisioner_store.go":            1, // a savepoint inside a repeated transaction
	"database/session_store.go":                1, // a savepoint inside a repeated transaction
	"database/provider/repeat.go":              2, // the helper
	"database/provider/locktest/locktest.go":   2, // the test double of a commit
	"database/provider/sqlite_provider.go":     1, // BeginTransaction of the provider interface
	"database/provider/postgresql_provider.go": 1, // the same
	"database/provider/mysql_provider.go":      1, // the same
}

var opensTransaction = regexp.MustCompile(`\.(Transaction|Begin|BeginTx)\(`)

func TestEveryTransactionIsRepeated(t *testing.T) {
	found := map[string]int{}
	root := filepath.Join("..", "..")
	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		source, err := os.ReadFile(path) // #nosec G304 -- a source file of this module
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(source), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "//") && opensTransaction.MatchString(line) {
				found[filepath.ToSlash(name)]++
			}
		}
		return nil
	}))
	assert.Equal(t, ownTransactions, found,
		"open a transaction with provider.RepeatTransaction, or add it here with the reason it needs no repeat")
}
