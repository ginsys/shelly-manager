package database

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A task that another server takes between the read of the waiting tasks and the write that would
// fail it stays as that server left it.
func TestProvisionerStore_ALostTaskThatWasTakenStaysAsItIs(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()
	s := NewProvisionerStore(manager.GetDB())
	ctx := provisionerCtx(t)
	now := time.Now().UTC()
	register(t, s, adminActor, "lost-agent", "tok-lost", now)
	lost := newTask("lost-1", "pending", "lost-agent", 0, now)
	lost.Config = map[string]interface{}{"password": "enc:lost"}
	require.NoError(t, s.CreateTask(ctx, lost))
	require.NoError(t, manager.GetDB().Callback().Query().After("gorm:query").Register("take", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "priority DESC") {
			_ = tx.AddError(tx.Session(&gorm.Session{NewDB: true}).
				Exec("UPDATE provisioning_tasks SET status = 'completed' WHERE task_id = 'lost-1'").Error)
		}
	}))

	claimed, err := s.ClaimTasks(ctx, tokenActor("tok-lost"), "lost-agent", now)

	require.NoError(t, err)
	assert.Empty(t, claimed)
	stored, err := s.GetTask(ctx, "lost-1")
	require.NoError(t, err)
	assert.Equal(t, "completed", stored.Status)
}
