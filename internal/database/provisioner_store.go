package database

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// Errors a handler maps to a response. None of them carries a token or a hash.
var (
	ErrAgentInUse = errors.New("agent id in use")
	// ErrAgentEnrolled is a keyless register of an id whose row is not legacy. Only an enrolled key may
	// replace such a row, so no actor can, the admin key included.
	ErrAgentEnrolled = errors.New("agent id belongs to an enrolled key")
	// ErrAgentIDInvalid is a keyless register that would create a row for an id that is not printable ASCII
	// without a space and does not start with "provisioner-".
	ErrAgentIDInvalid  = errors.New("agent id must be printable ASCII without a space")
	ErrUnauthorized    = errors.New("agent token required")
	ErrForbidden       = errors.New("the agent token does not belong to this agent")
	ErrAgentNotFound   = errors.New("agent not found")
	ErrTaskNotFound    = errors.New("task not found")
	ErrAgentIDRequired = errors.New("agent id required")
	ErrNoDevices       = errors.New("at least one device is required")
	// ErrSecretRemoved refuses to make a task pending again after its secrets were removed: an agent would
	// send the placeholder to a device.
	ErrSecretRemoved = errors.New("the task's password was removed when it ended")
	// ErrStatusTooLong is a status longer than the status column holds. It is returned after the caller is
	// authorized, so a refused caller never learns it from this answer.
	ErrStatusTooLong = errors.New("task status is too long")
	// ErrTaskNotClaimed refuses an agent's report on a task that waits: nothing runs it.
	ErrTaskNotClaimed = errors.New("the task waits to be claimed")
	// ErrTaskEnded refuses an agent's report of a run under way on a task that ended.
	ErrTaskEnded = errors.New("the task has ended")
	// ErrAgentIDUnroutable is a keyless register that would create a row for an id that a per-agent route
	// cannot reach cleanly, or that the request validator refuses in the agent_id query value of the
	// discovered-devices route.
	ErrAgentIDUnroutable = errors.New("agent id must not hold an empty segment, a dot segment or two dots in a row")
)

// MaxProvisionerValueLen is the longest id, type or status, in characters, that the registry columns hold.
const MaxProvisionerValueLen = 191

// What an agent reports about a task is stored with it, within these bounds.
const (
	MaxTaskErrorLen    = 1000 // characters; a longer error is cut
	MaxTaskResultBytes = 4096 // as JSON; a larger result is not stored
)

// legacyAgentIDPrefix starts the id the shipped agent derives from its hostname, which may hold any byte.
const legacyAgentIDPrefix = "provisioner-"

// checkNewAgentID is the rule for an id that creates a row. It returns ErrAgentIDInvalid unless the id is
// bytes 0x21 to 0x7E only, or starts with the exact bytes "provisioner-". On every server measured, a
// folding collation equates two such bytes only when they are one letter in its two cases, so the folded
// lookup of a register cannot meet another id. It returns ErrAgentIDUnroutable for every id, that prefix
// included, that no route can reach cleanly: the id is a segment of every per-agent route, so an empty,
// "." or ".." segment ("a//b", "/a", "a/./b", "..") is rewritten by the path clean (only a DELETE for an
// id that ends in a slash still arrives), and ".." anywhere is refused because the request validator
// refuses "../" in the agent_id query value of GET /provisioner/discovered-devices, which would leave
// an id such as "a../b" unreadable there; refusing every ".." keeps the rule one line.
func checkNewAgentID(id string) error {
	if !strings.HasPrefix(id, legacyAgentIDPrefix) {
		for i := 0; i < len(id); i++ {
			if id[i] < 0x21 || id[i] > 0x7e {
				return ErrAgentIDInvalid
			}
		}
	}
	if strings.Contains(id, "..") {
		return ErrAgentIDUnroutable
	}
	for _, segment := range strings.Split(id, "/") {
		if segment == "" || segment == "." {
			return ErrAgentIDUnroutable
		}
	}
	return nil
}

// ProvisionerActor is who calls: the admin key (Privileged), or the holder of an agent token. TokenHash
// is HashAgentToken of the presented token, and is empty when none was presented.
type ProvisionerActor struct {
	Privileged bool
	TokenHash  string
}

// ProvisionerStore keeps the provisioner registry (agents, their hashed tokens and their tasks) in
// the database, so that every replica and every restart sees one registry.
//
// Locking: each operation that authorizes an agent runs in one transaction that locks the agent row
// (SELECT ... FOR UPDATE) before it reads or writes anything of that agent, so a register that replaces
// a token waits for the requests already in flight under the old one. Register is the one operation
// whose first statement is an INSERT, see RegisterAgent. A task row is locked after the agent row, never
// before it, so the two kinds of row cannot be locked in opposite orders. SQLite has one connection and
// drops the lock clause, so there a transaction is the lock.
//
// One cycle remains on MySQL: a register that replaces a token locks the agent row by its id, and a
// request that presents the old token locks the same row through the token's index entry, which the
// register then needs to replace. InnoDB detects the cycle and aborts one of the two with a deadlock
// error. The aborted transaction rolls back: nothing is authorized or written by it, and it is run again
// from the start. A caller gets the database error only when every try lost; the provisioning agent logs
// a failed task status update and does not retry it.
//
// Never call the database through another handle while a store transaction is open, and never from
// inside one: on SQLite that call waits for the one connection for ever. Resolve everything the store
// needs first, and pass a context with a deadline, so that a mistake fails instead of hanging.
type ProvisionerStore struct {
	db *gorm.DB
	// strict is the manager's strict enrolment mode: the token of a row that is not approved authorizes nothing.
	strict bool
	// afterLock is a test hook, called once the agent row is locked.
	afterLock func()
	// held is told the tasks a poll left waiting for a poll that carries the agent's token.
	held func(taskIDs []string)
}

// NewProvisionerStore returns a store over db.
func NewProvisionerStore(db *gorm.DB) *ProvisionerStore { return &ProvisionerStore{db: db} }

// WithStrictEnrolment returns a store over the same database that, when strict is true, accepts the token of an
// approved row only (see agentByToken). A legacy row, a NULL state and every other state hold a token that
// authorizes nothing, whatever its age.
func (s *ProvisionerStore) WithStrictEnrolment(strict bool) *ProvisionerStore {
	c := *s
	c.strict = strict
	return &c
}

// OnHeldTasks returns a store over the same database that tells fn which tasks a poll left waiting.
func (s *ProvisionerStore) OnHeldTasks(fn func(taskIDs []string)) *ProvisionerStore {
	c := *s
	c.held = fn
	return &c
}

// HashAgentToken is the form in which a token is stored: lowercase hex SHA-256. An empty token has no hash.
func HashAgentToken(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// tx runs fn in a transaction, and again from the start when the database ended it for a lock, so fn
// sets everything it hands out in each run.
func (s *ProvisionerStore) tx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return provider.RepeatTransaction(s.db.WithContext(ctx), fn)
}

func forUpdate() clause.Locking { return clause.Locking{Strength: "UPDATE"} }

// holdsToken compares two token hashes in constant time. An empty presented hash never matches.
func holdsToken(presented, stored string) bool {
	return presented != "" && subtle.ConstantTimeCompare([]byte(presented), []byte(stored)) == 1
}

// agentByToken locks the agent that holds the presented token. No agent holds it: ErrUnauthorized. In strict
// mode a row that is not approved is ErrUnauthorized as well, so a keyless agent from before the mode keeps no
// way to poll, claim or report; poll, task status and report all reach here through lockAgent or directly.
func (s *ProvisionerStore) agentByToken(tx *gorm.DB, actor ProvisionerActor) (*ProvisionerAgent, error) {
	if actor.TokenHash == "" {
		return nil, ErrUnauthorized
	}
	var agent ProvisionerAgent
	err := tx.Clauses(forUpdate()).Where("token_hash = ?", actor.TokenHash).First(&agent).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if s.afterLock != nil {
		s.afterLock()
	}
	if s.strict && agent.State() != EnrolmentApproved {
		return nil, ErrUnauthorized
	}
	return &agent, nil
}

// lockAgent decides whether the actor may act for the agent want and locks that agent's row. The admin
// key may act for any agent and gets the row, or nil when want is not registered. Anyone else needs
// the token issued to want: no agent holds it is ErrUnauthorized, another agent's token ErrForbidden.
func (s *ProvisionerStore) lockAgent(tx *gorm.DB, actor ProvisionerActor, want string) (*ProvisionerAgent, error) {
	if !actor.Privileged {
		agent, err := s.agentByToken(tx, actor)
		if err != nil {
			return nil, err
		}
		if agent.AgentID != want {
			return nil, ErrForbidden
		}
		return agent, nil
	}
	if want == "" {
		return nil, nil
	}
	var agent ProvisionerAgent
	err := tx.Clauses(forUpdate()).Where("agent_id = ?", want).First(&agent).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if s.afterLock != nil {
		s.afterLock()
	}
	return &agent, nil
}

// insertThenLock writes row unless a row already has its id, and returns the row that holds the id, locked,
// and whether this call wrote it. Insert first: a SELECT ... FOR UPDATE of a missing key takes a gap lock on
// InnoDB, and two replicas registering one new id would deadlock on it. Whether the insert took is read from
// the locked row and not from the affected-row count, which MySQL reports as 1 for the no-op of an existing
// id when the DSN sets clientFoundRows: the token hash is new and random, so the row holds row's hash only if
// this insert wrote it. When the insert did nothing because another unique index holds a value of row, and
// no row has the id, the read is gorm.ErrRecordNotFound.
func (s *ProvisionerStore) insertThenLock(tx *gorm.DB, row *ProvisionerAgent) (ProvisionerAgent, bool, error) {
	var cur ProvisionerAgent
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error; err != nil {
		return cur, false, err
	}
	if err := tx.Clauses(forUpdate()).Where("agent_id = ?", row.AgentID).First(&cur).Error; err != nil {
		return cur, false, err
	}
	if s.afterLock != nil {
		s.afterLock()
	}
	return cur, cur.TokenHash == row.TokenHash, nil
}

// RegisterAgent stores agent (its AgentID, TokenHash, LastSeen and RegisteredAt set by the caller), or
// replaces the token and details of the agent that holds the id. An id that is online belongs to the
// agent that holds its token: unless the actor is privileged, or holds the current token, or the agent
// was last seen more than offlineAfter ago, the id is in use. A row whose state is not legacy is never
// replaced by this keyless register, by any actor (ErrAgentEnrolled), whatever its age. It reports
// whether the agent is new.
func (s *ProvisionerStore) RegisterAgent(ctx context.Context, actor ProvisionerActor, agent ProvisionerAgent, offlineAfter time.Duration) (ProvisionerAgent, bool, error) {
	var out ProvisionerAgent
	created := false
	err := s.tx(ctx, func(tx *gorm.DB) error {
		out, created = ProvisionerAgent{}, false
		// A keyless register writes a legacy row, whatever the caller put in the state.
		row, legacy := agent, EnrolmentLegacy
		row.EnrolmentState = &legacy
		cur, wrote, err := s.insertThenLock(tx, &row)
		if err != nil {
			return err
		}
		if wrote {
			// A new row is checked here, inside the transaction, so a refusal rolls the insert back.
			if err = checkNewAgentID(agent.AgentID); err != nil {
				return err
			}
			out, created = cur, true
			return nil
		}
		// A row with a key, or waiting for one, is replaced by a signed register and by nothing else: no
		// token, no silence and no admin key lets a keyless register take it.
		if cur.State() != EnrolmentLegacy {
			return ErrAgentEnrolled
		}
		if !actor.Privileged && agent.LastSeen.Sub(cur.LastSeen) <= offlineAfter && !holdsToken(actor.TokenHash, cur.TokenHash) {
			return ErrAgentInUse
		}
		cur.TokenHash, cur.Hostname, cur.IP, cur.Version = agent.TokenHash, agent.Hostname, agent.IP, agent.Version
		cur.Capabilities, cur.Metadata, cur.Status, cur.LastSeen = agent.Capabilities, agent.Metadata, agent.Status, agent.LastSeen
		out = cur
		return tx.Save(&cur).Error
	})
	return out, created, err
}

// ClaimTasks marks the agent online and claims every pending task that is unassigned or its own,
// highest priority first. Each claim is one conditional UPDATE, so two agents polling one unassigned
// task cannot both get it. A task that holds a secret is claimed only by a caller that presents the
// agent's own token, not by the admin key alone; otherwise it stays pending.
func (s *ProvisionerStore) ClaimTasks(ctx context.Context, actor ProvisionerActor, agentID string, now time.Time) ([]ProvisioningTask, error) {
	claimed, _, err := s.ClaimWork(ctx, actor, agentID, now, nil)
	return claimed, err
}

// ClaimWork is ClaimTasks with the running session: where the poll hands out no other task, the agent of the
// session gets its next device as a task, or the scan to make (see sessionWork). A nil session gives neither.
func (s *ProvisionerStore) ClaimWork(ctx context.Context, actor ProvisionerActor, agentID string, now time.Time,
	session *SessionTemplate,
) ([]ProvisioningTask, *named.SessionWork, error) {
	var claimed []ProvisioningTask
	var waiting []string
	var work *named.SessionWork
	err := s.tx(ctx, func(tx *gorm.DB) error {
		claimed, waiting, work = []ProvisioningTask{}, nil, nil
		agent, err := s.lockAgent(tx, actor, agentID)
		if err != nil {
			return err
		}
		if agent == nil {
			return ErrAgentNotFound
		}
		if err := tx.Model(agent).Updates(map[string]interface{}{"last_seen": now, "status": "online"}).Error; err != nil {
			return err
		}
		reads := slices.Contains(agent.Capabilities, named.CapabilityReportsDevice)
		ownToken := holdsToken(actor.TokenHash, agent.TokenHash)
		// Only the agent's own poll says that it left a task: the admin key may poll while the agent works.
		if ownToken {
			if err := endLeftTasks(tx, agentID, now); err != nil {
				return err
			}
		}
		var candidates []ProvisioningTask
		if err := tx.Where("status = ? AND (agent_id = ? OR agent_id = ?)", "pending", "", agentID).
			Order("priority DESC, created_at, id").Find(&candidates).Error; err != nil {
			return err
		}
		var won []uint
		for _, candidate := range candidates {
			// A task that holds a lost or still encrypted value fails with the sentence and goes to nobody.
			// An earlier run left it; the value stays as it is.
			// What an earlier outcome said is dropped at the hand-out, so it is not checked.
			checked := ProvisioningTask{Config: maps.Clone(candidate.Config)}
			dropOutcome(&checked)
			values, err := json.Marshal(checked.Config)
			if err != nil {
				return err
			}
			if text := seal.Refusal(seal.CheckJSON("task", values)); text != "" {
				removeReadableSecrets(&candidate)
				candidate.Config["_error"] = text
				candidate.Status, candidate.UpdatedAt = "failed", now
				// Another server can have taken the task since the read, so only a waiting one is failed.
				if err := tx.Model(&candidate).Where("status = ?", "pending").Select("Status", "Config", "UpdatedAt").
					UpdateColumns(&candidate).Error; err != nil {
					return err
				}
				continue
			}
			// A named task waits for an agent that reports the device before it writes to it.
			isNamed := candidate.Type == named.TaskType
			if isNamed && !reads {
				continue
			}
			// A task with a password, and a named task, go only to the agent's own poll.
			if held, _ := secretsOf(candidate.Config); (held || isNamed) && !ownToken {
				waiting = append(waiting, candidate.TaskID)
				continue
			}
			id := candidate.ID
			res := tx.Model(&ProvisioningTask{}).Where("id = ? AND status = ? AND (agent_id = ? OR agent_id = ?)", id, "pending", "", agentID).
				Updates(map[string]interface{}{"status": "assigned", "agent_id": agentID, "updated_at": now})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 1 {
				won = append(won, id)
			}
		}
		if len(won) == 0 {
			if session == nil || !reads || !ownToken || !slices.Contains(agent.Capabilities, named.CapabilitySession) {
				return nil
			}
			task, look, err := sessionWork(tx, agentID, *session, now)
			if task != nil {
				claimed = append(claimed, *task)
			}
			work = look
			return err
		}
		if err := tx.Where("id IN ?", won).Order("priority DESC, created_at, id").Find(&claimed).Error; err != nil {
			return err
		}
		// A report left by an earlier run is not this run's, so a claimed task starts without one.
		for i := range claimed {
			before := len(claimed[i].Config)
			dropOutcome(&claimed[i])
			delete(claimed[i].Config, TaskDeviceReport)
			if len(claimed[i].Config) == before {
				continue
			}
			if err := tx.Model(&claimed[i]).Select("Config").UpdateColumns(&claimed[i]).Error; err != nil {
				return err
			}
		}
		return nil
	})
	// A rolled-back claim is no claim: the tasks are still pending in the database.
	if err != nil {
		return nil, nil, err
	}
	if len(waiting) > 0 && s.held != nil {
		s.held(waiting)
	}
	return claimed, work, nil
}

// TaskDeviceReport is the config key of a named task for what its device said, before the first write. It
// stays through later reports, and a new claim removes it.
const TaskDeviceReport = "_device"

// endLeftTasks fails the named tasks that the agent took and did not end. An agent runs its tasks one after
// the other before it asks for more, so one that asks again has left them. Each may have sent the Wi-Fi
// settings: an agent from before the device report writes while its task reads assigned. A result that the
// agent still holds replaces this one.
func endLeftTasks(tx *gorm.DB, agentID string, now time.Time) error {
	return endNamedTasks(tx, now, "agent_id = ?", agentID)
}

// endNamedTasks fails the named tasks the condition picks that are under way, as not known.
func endNamedTasks(tx *gorm.DB, now time.Time, condition string, value any) error {
	underWay := func(q *gorm.DB) *gorm.DB {
		return q.Where(condition, value).Where("type = ? AND status IN ?", named.TaskType,
			[]string{"assigned", "in_progress", "running"})
	}
	// A plain read first, then a lock by id: on MySQL a locking read that finds nothing holds the gap a new
	// task goes into, and two polls deadlock. The lock asks again, as a task may have ended in between.
	var ids []uint
	if err := underWay(tx.Model(&ProvisioningTask{})).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return err
	}
	var left []ProvisioningTask
	if err := underWay(tx.Clauses(forUpdate()).Where("id IN ?", ids)).Find(&left).Error; err != nil {
		return err
	}
	for i := range left {
		dropOutcome(&left[i])
		if left[i].Config == nil {
			left[i].Config = map[string]interface{}{}
		}
		left[i].Config["_result"] = named.NotKnownResult()
		left[i].Status, left[i].UpdatedAt = "failed", now
		removeSecrets(&left[i])
		if err := tx.Model(&left[i]).Select("Status", "Config", "UpdatedAt").UpdateColumns(&left[i]).Error; err != nil {
			return err
		}
	}
	return nil
}

// UpdateTaskStatus sets a task's status. An agent may update only a task assigned to it: an unassigned
// or unknown task is nobody's, so an agent gets ErrForbidden for both and learns nothing about which
// ids exist. The admin key gets ErrTaskNotFound for an unknown task. A non-nil report replaces what an
// earlier one left in config["_result"] and config["_error"]; a nil one leaves both. A canceled task stays
// canceled, with a late result kept beside the cancel, unless the admin key sets it to pending. A pending task
// takes no other status from a request that carries an agent token (ErrTaskNotClaimed): it is the report of
// an earlier run, which must not end the next one. An ended task takes no status of a run under way from such
// a request (ErrTaskEnded).
func (s *ProvisionerStore) UpdateTaskStatus(ctx context.Context, actor ProvisionerActor, taskID, status string, report map[string]interface{}, now time.Time) (ProvisioningTask, error) {
	var task ProvisioningTask
	err := s.tx(ctx, func(tx *gorm.DB) error {
		task = ProvisioningTask{}
		agentID := ""
		if actor.Privileged && status == "pending" {
			// A task the admin sets back to pending keeps its agent from a purge: lock that agent first, as Purge does.
			var owner string
			if err := tx.Model(&ProvisioningTask{}).Where("task_id = ?", taskID).Select("agent_id").Scan(&owner).Error; err != nil {
				return err
			}
			if owner != "" {
				if _, err := s.lockAgent(tx, actor, owner); err != nil {
					return err
				}
			}
		}
		if !actor.Privileged {
			agent, err := s.agentByToken(tx, actor)
			if err != nil {
				return err
			}
			agentID = agent.AgentID
		}
		// The task row is locked too, so the agent it belongs to cannot change between this read and the write.
		found := tx.Clauses(forUpdate()).Where("task_id = ?", taskID).First(&task)
		switch {
		case errors.Is(found.Error, gorm.ErrRecordNotFound) && actor.Privileged:
			return ErrTaskNotFound
		case errors.Is(found.Error, gorm.ErrRecordNotFound):
			return ErrForbidden
		case found.Error != nil:
			return found.Error
		case !actor.Privileged && task.AgentID != agentID:
			return ErrForbidden
		}
		if utf8.RuneCountInString(status) > MaxProvisionerValueLen {
			return ErrStatusTooLong
		}
		// The token and not Privileged says that an agent reports: with no admin key every caller is privileged.
		byAgent := actor.TokenHash != ""
		was, wasConfig := task.Status, configText(task)
		switch {
		// An agent's report of a run under way may arrive after the run's result. It opens nothing again and
		// replaces no late result of a canceled task, which keeps an agent's "pending" as one.
		case byAgent && ended(task.Status) && !ended(status) &&
			(actor.Privileged || status != "pending" || !canceled(task)):
			return ErrTaskEnded
		case canceled(task) && (!actor.Privileged || status != "pending"):
			keepLateReport(&task, status, report)
		case byAgent && task.Status == "pending" && status != "pending":
			return ErrTaskNotClaimed
		// The list ended this setup at the device report. The agent's failure report after it says less.
		case byAgent && status == "failed" && task.Status == "failed" && task.Config["_error"] == alreadyInList:
		default:
			// The outcome belongs to the status it came with: a new report or a new status replaces it. It
			// goes before the check below, so that a secret of the outcome blocks no rerun.
			if report != nil || status != task.Status {
				dropOutcome(&task)
			}
			if status == "pending" {
				var ofSession int64
				if err := tx.Model(&ProvisioningSessionDevice{}).Where("task_id = ?", task.TaskID).Count(&ofSession).Error; err != nil {
					return err
				}
				if ofSession > 0 {
					return ErrSessionTask
				}
				if _, removed := secretsOf(task.Config); removed {
					return ErrSecretRemoved
				}
				delete(task.Config, TaskDeviceReport) // the page shows no device of the run before
			}
			if report != nil {
				if task.Config == nil {
					task.Config = map[string]interface{}{}
				}
				maps.Copy(task.Config, report)
			}
			task.Status = status
			if said, ok := report[TaskDeviceReport].(map[string]interface{}); ok && task.Type == named.TaskType {
				if err := takeSessionReport(tx, &task, said, now); err != nil {
					return err
				}
			}
		}
		if !taskCanRun(task.Status) {
			removeSecrets(&task)
		}
		// A result an agent sends again is no news: the task keeps the time of the first one.
		if !byAgent || !ended(was) || task.Status != was || configText(task) != wasConfig {
			task.UpdatedAt = now
		}
		// UpdateColumns: Updates would replace the caller's time with its own.
		return tx.Model(&task).Select("Status", "Config", "UpdatedAt").UpdateColumns(&task).Error
	})
	return task, err
}

// configText is the config of a task in one comparable form.
func configText(task ProvisioningTask) string {
	raw, _ := json.Marshal(task.Config) // it was read from JSON or checked as such
	return string(raw)
}

// dropOutcome removes the result and error of an earlier status from a task in memory.
func dropOutcome(task *ProvisioningTask) {
	delete(task.Config, "_result")
	delete(task.Config, "_error")
}

// ended says whether a task of that status has its result.
func ended(status string) bool {
	return status == "completed" || status == "failed"
}

// canceled says whether CancelTask ended the task.
func canceled(task ProvisioningTask) bool {
	return task.Status == "failed" && task.Config["_error"] == "canceled"
}

// keepLateReport puts a report on a canceled task in config["_result"] and leaves the cancel as it is. A
// later report replaces it. It stays within the bounds of a report: where the agent's result and text do not
// fit, only what it reported is kept.
func keepLateReport(task *ProvisioningTask, status string, report map[string]interface{}) {
	said := "The task was canceled. The agent reported afterwards: " + status + "."
	message := said
	late := map[string]interface{}{}
	result, _ := report["_result"].(map[string]interface{})
	maps.Copy(late, result)
	if text, ok := result["message"].(string); ok {
		message += " " + text
	}
	if text, ok := report["_error"].(string); ok {
		late["error"] = text
		message += " " + text
	}
	if runes := []rune(message); len(runes) > MaxTaskErrorLen {
		message = string(runes[:MaxTaskErrorLen])
	}
	late["late_status"], late["message"] = status, message
	// Masked before it is measured: the mask can be longer than what it hides.
	redact.Mask(late, redact.Placeholder)
	if raw, err := json.Marshal(late); err != nil || len(raw) > MaxTaskResultBytes {
		late = map[string]interface{}{"late_status": status, "message": said}
	}
	task.Config["_result"] = late
}

// completeTask completes the task of that id which the actor may complete; none is no error. A setup task
// and a canceled one stay as they are: a discovery report cannot have done them. So does a pending task when
// the report carries an agent token: it is the scan of an earlier run.
func completeTask(tx *gorm.DB, actor ProvisionerActor, agentID, taskID string, now time.Time) error {
	named := tx.Clauses(forUpdate()).Where("task_id = ?", taskID)
	if !actor.Privileged {
		named = named.Where("agent_id = ?", agentID)
	}
	var task ProvisioningTask
	if found := named.Limit(1).Find(&task); found.Error != nil || found.RowsAffected == 0 {
		return found.Error
	}
	if task.Type == "provision_device" || task.Type == "provision_named_device" || canceled(task) {
		return nil
	}
	if actor.TokenHash != "" && task.Status == "pending" {
		return nil
	}
	if task.Status != "completed" {
		dropOutcome(&task)
	}
	task.Status, task.UpdatedAt = "completed", now
	removeSecrets(&task)
	return tx.Model(&task).Select("Status", "Config", "UpdatedAt").UpdateColumns(&task).Error
}

// ReportDiscovered records the devices an agent found and completes the task it names, if that task is
// assigned to the reporting agent (the admin key may complete any) and is neither a setup task nor
// canceled, nor pending when the report carries an agent token. It returns how many devices were stored and
// why the others were not; a device that fails is rolled back alone.
func (s *ProvisionerStore) ReportDiscovered(ctx context.Context, actor ProvisionerActor, agentID, taskID string, devices []DiscoveredDevice, now time.Time) (int, []error, error) {
	persisted := 0
	var failures []error
	err := s.tx(ctx, func(tx *gorm.DB) error {
		persisted, failures = 0, nil
		// Identity first: a refused caller learns nothing from the validation answers below.
		agent, err := s.lockAgent(tx, actor, agentID)
		if err != nil {
			return err
		}
		switch {
		case agentID == "":
			return ErrAgentIDRequired
		case len(devices) == 0:
			return ErrNoDevices
		case agent == nil:
			return ErrAgentNotFound
		}
		if err := tx.Model(agent).Update("last_seen", now).Error; err != nil {
			return err
		}
		for i := range devices {
			device := devices[i]     // a copy: the upsert sets the row's id, which a repeat must not reuse
			device.AgentID = agentID // a device belongs to the agent that reported it
			// A savepoint per device: on PostgreSQL a failed statement aborts the whole transaction.
			if err := tx.Transaction(func(inner *gorm.DB) error {
				_, upsertErr := upsertDiscoveredDevice(inner, &device)
				return upsertErr
			}); err != nil {
				// A lock error is not this device's fault, and on MySQL a deadlock has ended the whole
				// transaction: the report runs again.
				if provider.IsLockTimeout(err) {
					return err
				}
				failures = append(failures, err)
				continue
			}
			persisted++
		}
		if taskID == "" {
			return nil
		}
		return completeTask(tx, actor, agentID, taskID, now)
	})
	return persisted, failures, err
}

// CreateTask stores a new task. A task for an agent locks that agent's row first, as Purge does, so a purge
// cannot delete the agent between its check for a pending task and this insert.
func (s *ProvisionerStore) CreateTask(ctx context.Context, task *ProvisioningTask) error {
	var row ProvisioningTask
	err := s.tx(ctx, func(tx *gorm.DB) error {
		row = *task
		if row.AgentID != "" {
			if _, err := s.lockAgent(tx, ProvisionerActor{Privileged: true}, row.AgentID); err != nil {
				return err
			}
		}
		return tx.Create(&row).Error
	})
	if err == nil {
		*task = row
	}
	return err
}

// GetTask returns one task, or ErrTaskNotFound.
func (s *ProvisionerStore) GetTask(ctx context.Context, taskID string) (ProvisioningTask, error) {
	var task ProvisioningTask
	err := s.db.WithContext(ctx).Where("task_id = ?", taskID).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return task, ErrTaskNotFound
	}
	return task, err
}

// ListTasks returns every task, oldest first.
func (s *ProvisionerStore) ListTasks(ctx context.Context) ([]ProvisioningTask, error) {
	tasks := []ProvisioningTask{}
	err := s.db.WithContext(ctx).Order("created_at, id").Find(&tasks).Error
	return tasks, err
}

// CancelTask fails a task that is pending, assigned or in progress, with config["_error"] = "canceled".
// A task already finished is returned as it is.
func (s *ProvisionerStore) CancelTask(ctx context.Context, taskID string, now time.Time) (ProvisioningTask, error) {
	var task ProvisioningTask
	err := s.tx(ctx, func(tx *gorm.DB) error {
		task = ProvisioningTask{}
		err := tx.Clauses(forUpdate()).Where("task_id = ?", taskID).First(&task).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrTaskNotFound
		}
		if err != nil {
			return err
		}
		switch task.Status {
		case "pending", "assigned", "in_progress", "running":
		default:
			return nil
		}
		if task.Config == nil {
			task.Config = map[string]interface{}{}
		}
		dropOutcome(&task)
		task.Config["_error"] = "canceled"
		removeSecrets(&task)
		task.Status, task.UpdatedAt = "failed", now
		return tx.Model(&task).Select("Status", "Config", "UpdatedAt").UpdateColumns(&task).Error
	})
	return task, err
}

// removeAgent deletes the agent whose row tx holds locked, and fails its assigned and in-progress tasks
// with config["_error"] = reason: nobody will deliver them again, and the UI shows why. A pending task
// stays, so an agent that registers the id again still receives it.
func removeAgent(tx *gorm.DB, agent ProvisionerAgent, reason string, now time.Time) error {
	if err := failStranded(tx, agent.AgentID, reason, now); err != nil {
		return err
	}
	return tx.Delete(&ProvisionerAgent{}, agent.ID).Error
}

// failStranded fails the assigned and in-progress tasks of the agent, with config["_error"] = reason. The
// agent's row is locked by the caller. Delete and purge share it.
func failStranded(tx *gorm.DB, agentID, reason string, now time.Time) error {
	var stranded []ProvisioningTask
	if err := tx.Clauses(forUpdate()).Where("agent_id = ? AND status IN ?", agentID, []string{"assigned", "in_progress", "running"}).
		Find(&stranded).Error; err != nil {
		return err
	}
	for i := range stranded {
		task := &stranded[i]
		if task.Config == nil {
			task.Config = map[string]interface{}{}
		}
		dropOutcome(task)
		task.Config["_error"] = reason
		removeSecrets(task)
		task.Status, task.UpdatedAt = "failed", now
		if err := tx.Model(task).Select("Status", "Config", "UpdatedAt").UpdateColumns(task).Error; err != nil {
			return err
		}
	}
	return nil
}

// endApprovedSession ends the session of an approved agent that stayed silent: its token is replaced by one
// nobody was given, its status reads offline and its stranded tasks fail. The row, its key and its approval
// stay, so the agent's next start answers a signed challenge with no operator step.
func endApprovedSession(tx *gorm.DB, agent ProvisionerAgent, now time.Time) error {
	hash, err := neverIssuedTokenHash()
	if err != nil {
		return err
	}
	if err := failStranded(tx, agent.AgentID, "the agent was silent too long and its session ended", now); err != nil {
		return err
	}
	return tx.Model(&ProvisionerAgent{}).Where("id = ?", agent.ID).
		Updates(map[string]any{"token_hash": hash, "status": "offline"}).Error
}

// neverIssuedTokenHash is the hash of a random token that is discarded at once. The token column is not null
// and unique, so a row that holds no token still holds a value no caller can present.
func neverIssuedTokenHash() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return HashAgentToken(hex.EncodeToString(raw)), nil
}

// purgeSilence is how long a row in this state must be silent before the purge acts on it, and whether the
// purge ever acts on it. A preapproved or rejected row, and a state this code does not know, is never touched.
func purgeSilence(state string, silentFor, pendingSilentFor time.Duration) (time.Duration, bool) {
	switch state {
	case EnrolmentLegacy, EnrolmentApproved:
		return silentFor, true
	case EnrolmentPending:
		return pendingSilentFor, true
	}
	return 0, false
}

// DeleteAgent removes an agent, which frees its id and revokes its token (ErrAgentNotFound if there is
// none), and fails its assigned and in-progress tasks.
func (s *ProvisionerStore) DeleteAgent(ctx context.Context, agentID string, now time.Time) error {
	return s.tx(ctx, func(tx *gorm.DB) error {
		var agent ProvisionerAgent
		err := tx.Clauses(forUpdate()).Where("agent_id = ?", agentID).First(&agent).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAgentNotFound
		}
		if err != nil {
			return err
		}
		return removeAgent(tx, agent, "the agent was deleted", now)
	})
}

// PurgeResult is what one Purge did: Agents rows removed, Expired approved rows whose session it ended (the
// rows stay), Tasks finished tasks deleted.
type PurgeResult struct {
	Agents, Expired, Tasks int64
}

// Purge acts on the agents that stayed silent, by enrolment state, and deletes the completed and failed
// tasks last updated before now-keepFinished. A legacy row (or one with no state) silent for silentFor, and
// a pending row silent for pendingSilentFor, is removed when it has no pending task, and its assigned and
// in-progress tasks are failed, as in DeleteAgent. An approved row silent for silentFor keeps its row, key
// and approval: its session ends once (see endApprovedSession) and Expired counts it. A preapproved or
// rejected row is never touched. Each agent goes in its own transaction, which locks the agent row first as
// every other operation does and reads its state and age again under that lock, so an agent that registered
// or polled meanwhile stays. It keeps going past a failure and returns the first error.
func (s *ProvisionerStore) Purge(ctx context.Context, now time.Time, silentFor, pendingSilentFor, keepFinished time.Duration) (PurgeResult, error) {
	var res PurgeResult
	var first error
	note := func(err error) {
		if first == nil {
			first = err
		}
	}
	// The candidates are the rows silent for the shortest of the two periods, whatever their state: the row's
	// own state and period are read under its lock, and purgeSilence alone says which states the purge acts on.
	shortest := silentFor
	if pendingSilentFor < shortest {
		shortest = pendingSilentFor
	}
	var silent []string
	if err := s.db.WithContext(ctx).Model(&ProvisionerAgent{}).Where("last_seen < ?", now.Add(-shortest)).
		Pluck("agent_id", &silent).Error; err != nil {
		note(err)
	}
	for _, id := range silent {
		// What this row's transaction did, counted only once it has committed.
		var expired, removed bool
		err := s.tx(ctx, func(tx *gorm.DB) error {
			expired, removed = false, false
			var agent ProvisionerAgent
			err := tx.Clauses(forUpdate()).Where("agent_id = ?", id).First(&agent).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			period, acts := purgeSilence(agent.State(), silentFor, pendingSilentFor)
			if !acts || !agent.LastSeen.Before(now.Add(-period)) {
				return nil
			}
			if agent.State() == EnrolmentApproved {
				// Offline on an approved row means the purge ended its session; nothing else stores it, so no
				// writer of status may write offline on an approved row that still holds a usable token.
				if agent.Status == "offline" {
					return nil
				}
				if s.afterLock != nil {
					s.afterLock()
				}
				if err := endApprovedSession(tx, agent, now); err != nil {
					return err
				}
				expired = true
				return nil
			}
			if s.afterLock != nil {
				s.afterLock()
			}
			// A locking read sees every pending task committed so far, on MySQL's repeatable read too. A writer of
			// a pending task for this agent locks the agent row first, so none can commit after this read.
			var pending []ProvisioningTask
			if err := tx.Clauses(forUpdate()).Where("agent_id = ? AND status = ?", id, "pending").Limit(1).Find(&pending).Error; err != nil || len(pending) > 0 {
				return err
			}
			if err := removeAgent(tx, agent, "the agent was removed after it stayed silent too long", now); err != nil {
				return err
			}
			removed = true
			return nil
		})
		switch {
		case err != nil:
			note(err)
		case expired:
			res.Expired++
		case removed:
			res.Agents++
		}
	}
	// A device of a session takes the end of its task before that task goes. Where that fails, the tasks stay.
	if err := s.purgeSessions(ctx, now, now.Add(-keepFinished)); err != nil {
		note(err)
		return res, first
	}
	done := s.db.WithContext(ctx).Where("status IN ? AND updated_at < ?", []string{"completed", "failed"}, now.Add(-keepFinished)).Delete(&ProvisioningTask{})
	res.Tasks = done.RowsAffected
	if done.Error != nil {
		note(done.Error)
	}
	return res, first
}

// ListAgents returns every agent, by hostname.
func (s *ProvisionerStore) ListAgents(ctx context.Context) ([]ProvisionerAgent, error) {
	agents := []ProvisionerAgent{}
	err := s.db.WithContext(ctx).Order("hostname, agent_id").Find(&agents).Error
	return agents, err
}

// GetAgent returns one agent, or ErrAgentNotFound.
func (s *ProvisionerStore) GetAgent(ctx context.Context, agentID string) (ProvisionerAgent, error) {
	var agent ProvisionerAgent
	err := s.db.WithContext(ctx).Where("agent_id = ?", agentID).First(&agent).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return agent, ErrAgentNotFound
	}
	return agent, err
}

// ProvisionerCounts are the figures of the health check.
type ProvisionerCounts struct {
	Agents, ActiveAgents, Tasks, PendingTasks int64
}

// Counts counts agents (active: legacy or approved, and seen within offlineAfter of now) and tasks
// (pending: pending or assigned).
func (s *ProvisionerStore) Counts(ctx context.Context, now time.Time, offlineAfter time.Duration) (ProvisionerCounts, error) {
	db := s.db.WithContext(ctx)
	var c ProvisionerCounts
	for _, q := range []struct {
		dst   *int64
		model interface{}
		where string
		args  []interface{}
	}{
		{&c.Agents, &ProvisionerAgent{}, "1 = 1", nil},
		// Only a legacy (or stateless) or approved row is a working agent: a pending, preapproved or
		// rejected one is a row the operator has not let in, however recently it was seen.
		{&c.ActiveAgents, &ProvisionerAgent{}, "last_seen >= ? AND (enrolment_state IS NULL OR enrolment_state IN ?)",
			[]interface{}{now.Add(-offlineAfter), []string{EnrolmentLegacy, EnrolmentApproved}}},
		{&c.Tasks, &ProvisioningTask{}, "1 = 1", nil},
		{&c.PendingTasks, &ProvisioningTask{}, "status IN ?", []interface{}{[]string{"pending", "assigned"}}},
	} {
		if err := db.Model(q.model).Where(q.where, q.args...).Count(q.dst).Error; err != nil {
			return c, err
		}
	}
	return c, nil
}
