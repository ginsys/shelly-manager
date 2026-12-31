package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/redact"
)

// ginsys/shelly-manager#1220: an earlier task with a lost or still encrypted value is handed to no
// agent. It fails with the sentence, keeps its value, and another task still goes out.
func checkLostTaskIsNotHandedOut(t *testing.T, manager *Manager) {
	t.Helper()
	s := NewProvisionerStore(manager.GetDB())
	ctx := provisionerCtx(t)
	now := time.Now().UTC()
	register(t, s, adminActor, "lost-agent", "tok-lost", now)

	lost := newTask("lost-1", "pending", "lost-agent", 1, now)
	lost.Config = map[string]interface{}{"password": "enc:lost", "auth_password": "made-up-login"}
	require.NoError(t, s.CreateTask(ctx, lost))
	// The text of an earlier outcome is dropped at the hand-out, so a lost one stops nothing.
	fine := newTask("fine-1", "pending", "lost-agent", 0, now)
	fine.Config = map[string]interface{}{"password": "made-up", "_error": "enc:lost"}
	require.NoError(t, s.CreateTask(ctx, fine))

	claimed, err := s.ClaimTasks(ctx, tokenActor("tok-lost"), "lost-agent", now)

	require.NoError(t, err)
	assert.Equal(t, []string{"fine-1"}, taskIDs(claimed))
	stored, err := s.GetTask(ctx, "lost-1")
	require.NoError(t, err)
	assert.Equal(t, "failed", stored.Status)
	assert.Equal(t, "password: This password was lost with the old key. Type it again.", stored.Config["_error"])
	assert.Equal(t, "enc:lost", stored.Config["password"])
	assert.Equal(t, redact.Placeholder, stored.Config["auth_password"], "an ended task keeps no usable password")
}

func TestProvisionerStore_ALostValueIsNotHandedOut(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()
	checkLostTaskIsNotHandedOut(t, manager)
}
