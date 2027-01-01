package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// A lost key stops the server, and ends it even where the stop hangs.
func TestStopOnLostKey(t *testing.T) {
	lost, stopped, status := make(chan struct{}), make(chan struct{}), make(chan int, 1)
	close(lost)
	// The stop never returns, as one that writes to a log nobody reads.
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	go stopOnLostKey(lost, func() { close(stopped); <-hang }, time.Millisecond, func(code int) { status <- code })
	select {
	case code := <-status:
		assert.Equal(t, 1, code)
	case <-time.After(10 * time.Second):
		t.Fatal("the program goes on")
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the server was not stopped")
	}
}

// The built program: its exit status and what it says, when the key does not fit the database.
func TestServerProcess_EncryptionKey(t *testing.T) {
	binary := buildTestBinary(t)
	// Made-up keys.
	mine, other := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	mineID, err := seal.NewKey(mine)
	require.NoError(t, err)
	otherKey, err := seal.NewKey(other)
	require.NoError(t, err)
	env := func(cmd *exec.Cmd, raw []byte) {
		cmd.Env = append(cmd.Env, "SHELLY_SECURITY_ENCRYPTION_KEY="+base64.StdEncoding.EncodeToString(raw))
	}
	wrong := "This database was encrypted with key " + otherKey.ID() + ", and the key that is set is " + mineID.ID()

	ended := func(t *testing.T, p *process) {
		t.Helper()
		select {
		case <-p.done:
		case <-time.After(30 * time.Second):
			t.Fatalf("the server goes on:\n%s", p.output.String())
		}
		var exit *exec.ExitError
		require.True(t, errors.As(p.err, &exit), "exit: %v\n%s", p.err, p.output.String())
		assert.Equal(t, 1, exit.ExitCode())
		assert.Contains(t, p.output.String(), wrong)
		assert.NotContains(t, p.output.String(), base64.StdEncoding.EncodeToString(mine))
	}

	addr := freeAddr(t)
	cmd, output := serverCommand(t, binary, addr, "")
	env(cmd, mine)
	running := startProcess(t, cmd, output)
	running.waitListens(t, addr, 30*time.Second)
	assert.Contains(t, output.String(), "Stored passwords are now encrypted with key "+mineID.ID())

	// Another server replaces the key, under the running one.
	quiet, err := logging.New(logging.Config{Level: "error", Format: "text", Output: "stderr"})
	require.NoError(t, err)
	db := provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(cmd.Dir, "server.db"), LogLevel: "silent", Key: mineID}
	m, err := database.NewManagerKeepingRestore(db, quiet)
	require.NoError(t, err)
	require.NoError(t, m.GetDB().AutoMigrate(&database.EncryptionKey{}))
	require.NoError(t, database.WriteEncryptionKey(m.GetDB(), otherKey))
	require.NoError(t, m.Close())
	ended(t, running)

	// And the start on the same database.
	again := exec.Command(binary, cmd.Args[1:]...)
	again.Dir, again.Env = cmd.Dir, cmd.Env
	said := &lockedBuffer{}
	again.Stdout, again.Stderr = said, said
	ended(t, startProcess(t, again, said))

	t.Run("a log nobody reads", func(t *testing.T) {
		addr := freeAddr(t)
		cmd, _ := serverCommand(t, binary, addr, "")
		env(cmd, mine)
		unread, log, err := os.Pipe()
		require.NoError(t, err)
		cmd.Stdout, cmd.Stderr = log, log
		p := startProcess(t, cmd, nil)
		t.Cleanup(func() {
			_ = unread.Close()
			_ = log.Close()
		})
		require.NoError(t, p.listens(addr, 30*time.Second))
		fillPipe(t, log)
		m, err := database.NewManagerKeepingRestore(provider.DatabaseConfig{Provider: "sqlite",
			DSN: filepath.Join(cmd.Dir, "server.db"), LogLevel: "silent", Key: mineID}, quiet)
		require.NoError(t, err)
		require.NoError(t, m.GetDB().AutoMigrate(&database.EncryptionKey{}))
		require.NoError(t, database.WriteEncryptionKey(m.GetDB(), otherKey))
		require.NoError(t, m.Close())
		waitForClosed(t, addr, 30*time.Second)
	})

	t.Run("no base64", func(t *testing.T) {
		cmd, output := serverCommand(t, binary, freeAddr(t), "")
		cmd.Env = append(cmd.Env, "SHELLY_SECURITY_ENCRYPTION_KEY=made-up words")
		p := startProcess(t, cmd, output)
		select {
		case <-p.done:
		case <-time.After(30 * time.Second):
			t.Fatal("the server goes on")
		}
		assert.Error(t, p.err)
		assert.Contains(t, output.String(), "security.encryption_key is not 32 random bytes in base64")
		assert.NotContains(t, output.String(), "made-up words")
	})

	// A lost key's id with nothing to remove cannot stay in the settings.
	t.Run("an old key", func(t *testing.T) {
		cmd, output := serverCommand(t, binary, freeAddr(t), "")
		cmd.Env = append(cmd.Env, "SHELLY_SECURITY_ENCRYPTION_KEY_OLD=lost:0123abcd")
		p := startProcess(t, cmd, output)
		select {
		case <-p.done:
		case <-time.After(30 * time.Second):
			t.Fatal("the server goes on")
		}
		assert.Error(t, p.err)
		assert.Contains(t, output.String(), "Remove SHELLY_SECURITY_ENCRYPTION_KEY_OLD and start again.")
	})
}
