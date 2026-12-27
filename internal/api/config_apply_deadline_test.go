package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/shelly"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// A send to one device writes, can restart the device and reads it back, so it outlasts the 30 s
// that every other protected route is given (ginsys/shelly-manager#1092). These tests give the whole
// chain a short default deadline and a fake device that is slow to take a write.

// deviceToSend adds a fake device that takes delay for every write and whose desired configuration
// renames it.
func deviceToSend(t *testing.T, db *database.Manager, delay time.Duration, onWrite func()) uint {
	t.Helper()
	id := slowFleet(t, db, 1, delay, func(int) {
		if onWrite != nil {
			onWrite()
		}
	})[0]
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ? WHERE id = ?", applyNamePatch, id).Error)
	return id
}

func configApplied(t *testing.T, db *database.Manager, id uint) bool {
	t.Helper()
	device, err := db.GetDevice(id)
	require.NoError(t, err)
	return device.ConfigApplied
}

func sendPath(id uint) string {
	return "/api/v1/devices/" + strconv.Itoa(int(id)) + "/config/new/apply"
}

// sendThroughRouter posts the send through the whole production chain, with a general request
// deadline of 150 ms.
func sendThroughRouter(t *testing.T, handler *Handler, id uint) *httptest.ResponseRecorder {
	t.Helper()
	t.Setenv(testModeEnv, "")
	secCfg := middleware.DefaultSecurityConfig()
	secCfg.RequestTimeout = 150 * time.Millisecond
	router := SetupRoutesWithSecurity(handler, handler.logger, secCfg, middleware.DefaultValidationConfig())

	req := httptest.NewRequest(http.MethodPost, sendPath(id), nil)
	req.Header.Set("User-Agent", "TestAgent/1.0")
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	return rr
}

// On main the middleware cut the send at the general deadline and answered 408.
func TestConfigApply_ASendPastTheGeneralDeadlineAnswersItsResult(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	id := deviceToSend(t, db, 300*time.Millisecond, nil)

	rr := sendThroughRouter(t, handler, id)

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), `"success":true`)
	assert.True(t, configApplied(t, db, id))
}

// The client leaves while the device is being written. On main the cancelled request cut the send.
func TestConfigApply_AClientThatLeavesDoesNotCutTheSend(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id := deviceToSend(t, db, 100*time.Millisecond, cancel)

	req := httptest.NewRequest(http.MethodPost, sendPath(id), nil).WithContext(ctx)
	req = mux.SetURLVars(req, map[string]string{"id": strconv.Itoa(int(id))})
	rr := httptest.NewRecorder()
	handler.ApplyDeviceNewConfig(rr, req)

	require.Error(t, ctx.Err(), "the client must have left during the write")
	assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.True(t, configApplied(t, db, id))
}

// The budget ends before the deadline, so the answer is the send's own and not the middleware's 408.
// On main the answer was 408.
func TestConfigApply_TheBudgetAnswersThatTheOutcomeIsNotKnown(t *testing.T) {
	prevBudget, prevDeadline := configApplyBudget, configApplyDeadline
	configApplyBudget, configApplyDeadline = 150*time.Millisecond, 2*time.Second
	t.Cleanup(func() { configApplyBudget, configApplyDeadline = prevBudget, prevDeadline })

	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	id := deviceToSend(t, db, 600*time.Millisecond, nil)

	rr := sendThroughRouter(t, handler, id)

	require.Equal(t, http.StatusGatewayTimeout, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), `"code":"REQUEST_TIMEOUT"`)
	assert.Contains(t, rr.Body.String(), "it is not known whether it took the settings")
	assert.False(t, configApplied(t, db, id))
}

// When the budget has ended, a certain refusal and a send that was read back keep their own answer;
// only an end that leaves open what the device holds is answered as not known.
func TestApplyOutcomeOpen(t *testing.T) {
	refused := func(sentinel error) error { return fmt.Errorf("%w: details", sentinel) }
	for name, err := range map[string]error{
		"unsupported generation": refused(configuration.ErrUnsupportedGeneration),
		"unsupported settings":   refused(configuration.ErrUnsupportedSettings),
		"another device":         refused(configuration.ErrDeviceIdentity),
		"another send running":   configuration.ErrApplyInProgress,
		"lock lost":              refused(configuration.ErrApplyLockLost),
		"rejected login":         refused(shelly.ErrAuthRequired),
	} {
		assert.False(t, applyOutcomeOpen(nil, err), name)
	}
	assert.True(t, applyOutcomeOpen(nil, context.DeadlineExceeded))

	failed := &configuration.ApplyResult{FailedCount: 1}
	assert.True(t, applyOutcomeOpen(&configuration.ApplyVerifyResult{ApplyResult: failed}, nil),
		"a write that failed and was not read back")
	assert.False(t, applyOutcomeOpen(&configuration.ApplyVerifyResult{
		ApplyResult: failed, VerifyResult: &configuration.VerifyResult{},
	}, nil), "read back")
	assert.False(t, applyOutcomeOpen(&configuration.ApplyVerifyResult{
		ApplyResult: &configuration.ApplyResult{Unconfirmed: true},
	}, nil), "unconfirmed has its own answer")
}

// A device that owes a restart is restarted and read back, which takes the fixed 2 s pause of the
// restart wait: longer than the general deadline. On main the answer was 408.
func TestConfigApply_ARestartPastTheGeneralDeadlineIsReadBack(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	id := deviceToSend(t, db, 0, nil)
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET pending_reboot = ? WHERE id = ?", true, id).Error)

	rr := sendThroughRouter(t, handler, id)

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), `"success":true`)
	assert.Contains(t, rr.Body.String(), `"requires_reboot":true`)
	assert.True(t, configApplied(t, db, id))
}
