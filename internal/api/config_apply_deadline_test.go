package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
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
	configApplyBudget, configApplyDeadline = 500*time.Millisecond, 5*time.Second
	t.Cleanup(func() { configApplyBudget, configApplyDeadline = prevBudget, prevDeadline })

	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	var writes atomic.Int32
	id := deviceToSend(t, db, 1500*time.Millisecond, func() { writes.Add(1) })

	rr := sendThroughRouter(t, handler, id)

	require.Positive(t, writes.Load(), "the budget must end while the device is being written")
	require.Equal(t, http.StatusGatewayTimeout, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), `"code":"REQUEST_TIMEOUT"`)
	assert.Contains(t, rr.Body.String(), "it is not known whether it took the settings")
	assert.False(t, configApplied(t, db, id))
}

// The budget ends in the restart, after the writes: the apply returns an error, and the service marks
// it as one whose writes had begun.
func TestConfigApply_TheBudgetEndingInTheRestartIsNotKnown(t *testing.T) {
	prevBudget, prevDeadline := configApplyBudget, configApplyDeadline
	configApplyBudget, configApplyDeadline = time.Second, 5*time.Second
	t.Cleanup(func() { configApplyBudget, configApplyDeadline = prevBudget, prevDeadline })

	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	var restarts atomic.Int32
	id := deviceAt(t, db, settingsDevice(t, "A4CF12345600", nil, func() { restarts.Add(1) }), "A4:CF:12:34:56:00").ID
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ?, pending_reboot = ? WHERE id = ?",
		applyNamePatch, true, id).Error)

	rr := sendThroughRouter(t, handler, id)

	require.Equal(t, int32(1), restarts.Load(), "the budget must end after the restart was asked for")
	require.Equal(t, http.StatusGatewayTimeout, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), "it is not known whether it took the settings")
}

// lateDevice is a fake device that answers a read of one path only after the budget of the test, and
// counts the writes it is sent.
func lateDevice(t *testing.T, late string, writes *atomic.Int32) (addr string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writes.Add(1)
		} else if r.URL.Path == late {
			select {
			case <-time.After(time.Second):
			case <-r.Context().Done():
			}
		}
		_, _ = w.Write([]byte(`{"type":"SHPLG-S","mac":"A4CF12345600","auth":false,"fw":"1.14.0","name":""}`))
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

// A budget that ends before the first write sent nothing, so it keeps the send's own answer.
func TestConfigApply_TheBudgetEndingBeforeAWriteKeepsItsOwnAnswer(t *testing.T) {
	prevBudget, prevDeadline := configApplyBudget, configApplyDeadline
	configApplyBudget, configApplyDeadline = 300*time.Millisecond, 5*time.Second
	t.Cleanup(func() { configApplyBudget, configApplyDeadline = prevBudget, prevDeadline })

	for name, late := range map[string]string{"identity read": "/shelly", "settings read": "/settings"} {
		t.Run(name, func(t *testing.T) {
			db, cleanup := testutil.TestDatabase(t)
			defer cleanup()
			handler := exportHandler(t, db)
			var writes atomic.Int32
			id := deviceAt(t, db, lateDevice(t, late, &writes), "A4:CF:12:34:56:00").ID
			require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ?, config_applied = ? WHERE id = ?",
				applyNamePatch, true, id).Error)

			rr := sendThroughRouter(t, handler, id)

			assert.Zero(t, writes.Load())
			assert.NotEqual(t, http.StatusOK, rr.Code, rr.Body.String())
			assert.NotContains(t, rr.Body.String(), "it is not known", rr.Body.String())
			if late == "/shelly" {
				assert.True(t, configApplied(t, db, id), "nothing was marked before the identity was read")
			}
		})
	}
}

// The run also ends at the request's own deadline, so no write goes on after the answer of the
// request middleware.
func TestConfigApply_TheSendEndsAtTheRequestsDeadline(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := exportHandler(t, db)
	id := deviceToSend(t, db, 2*time.Second, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, sendPath(id), nil).WithContext(ctx)
	req = mux.SetURLVars(req, map[string]string{"id": strconv.Itoa(int(id))})
	rr := httptest.NewRecorder()
	start := time.Now()
	handler.ApplyDeviceNewConfig(rr, req)

	assert.Less(t, time.Since(start), 1500*time.Millisecond, "the send went on past the request's deadline")
	assert.Equal(t, http.StatusGatewayTimeout, rr.Code, rr.Body.String())
}

// When the budget has ended, only a send that had begun to write and was not read back leaves open
// what the device holds; every other one keeps its own answer.
func TestApplyOutcomeOpen(t *testing.T) {
	assert.False(t, applyOutcomeOpen(nil, context.DeadlineExceeded), "nothing was written")
	assert.False(t, applyOutcomeOpen(nil, fmt.Errorf("%w: details", configuration.ErrUnsupportedSettings)))
	begun := &configuration.WritesBegunError{Err: context.DeadlineExceeded}
	assert.True(t, applyOutcomeOpen(nil, fmt.Errorf("wrapped: %w", begun)), "the writes had begun")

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
	var restarts atomic.Int32
	const mac = "A4CF12345600"
	device := deviceAt(t, db, settingsDevice(t, mac, nil, func() { restarts.Add(1) }), "A4:CF:12:34:56:00")
	id := device.ID
	require.NoError(t, db.GetDB().Exec("UPDATE devices SET desired_config = ?, pending_reboot = ? WHERE id = ?",
		applyNamePatch, true, id).Error)

	rr := sendThroughRouter(t, handler, id)

	assert.Equal(t, int32(1), restarts.Load(), "the device must have been restarted")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), `"success":true`)
	assert.Contains(t, rr.Body.String(), `"requires_reboot":true`)
	assert.True(t, configApplied(t, db, id))
}
