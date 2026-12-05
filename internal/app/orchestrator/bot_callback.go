package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// callbackDaemonEnvKeys is the fixed set of installation-target variables the
// accepting daemon may carry onto a callback. Caller-supplied CLAWDLINE_* vars
// remain stripped, and CLAWDLINE_BOT_NATIVE_PROCESS is never included here.
var callbackDaemonEnvKeys = map[string]bool{
	"CLAWDLINE_NEXT_DIR":          true,
	"CLAWDLINE_NEXT_PORT":         true,
	"CLAWDLINE_NEXT_HOST":         true,
	"CLAWDLINE_NEXT_INSTALL_ROOT": true,
	"CLAWDLINE_NEXT_BIN_DIR":      true,
	"XDG_CONFIG_HOME":             true,
	"XDG_DATA_HOME":               true,
	"XDG_STATE_HOME":              true,
	"XDG_RUNTIME_DIR":             true,
}

func filterCallbackDaemonEnv(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := map[string]string{}
	for k, v := range in {
		if callbackDaemonEnvKeys[k] && v != "" && strings.IndexByte(v, 0) < 0 {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// botCallbackOwner makes a callback the Bot's work, from the source's own
// current view of the Bot (fence, active turn), never from the request. It
// verifies that the caller is still bound to the exact active turn and returns
// the canonical verified directory so record, hash, and execution share one
// resolved path.
func (b *Broker) botCallbackOwner(ctx context.Context, bot BotCaller, req CallbackRequest) (*AssistantOwner, string, error) {
	if b.AssistantWorkChanged == nil || b.AssistantWorkCompleted == nil {
		return nil, "", refuse(http.StatusUnprocessableEntity, "bot_dispatch_unavailable",
			"The Bot host is not running, so a Bot's callback has nobody to wake; nothing was started.")
	}
	if bot.TurnAlive != nil && !bot.TurnAlive() {
		return nil, "", refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	}
	// Strip the HTTP machine-token access verdict before asking the Bot host:
	// the route already authenticated the machine caller and matched the live
	// Bot native session, and the host's source check must not read that
	// machine token as a missing human gate proof.
	c, err := b.AssistantAuthority.currentWriter(HostContext(ctx), bot.Key)
	if err != nil {
		return nil, "", botAgentRefusal(err)
	}
	if err := checkBotCallbackTurnBinding(bot, c); err != nil {
		return nil, "", err
	}
	verifiedDir, err := checkBotCallbackAuthority(ctx, c, req.Dir)
	if err != nil {
		return nil, "", err
	}
	if bot.TurnAlive != nil && !bot.TurnAlive() {
		return nil, "", refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	}
	body, _ := json.Marshal(struct {
		Title string
		Argv  []string
		Dir   string
	}{strings.TrimSpace(req.Title), req.Argv, verifiedDir})
	digest := sha256.Sum256(body)
	hash := hex.EncodeToString(digest[:])
	owner := &AssistantOwner{Fence: c.Fence, BotName: c.BotName, TurnID: c.ActiveTurnID, RequestHash: hash, ContinueOnCompletion: true,
		Command: pa.Command{Key: c.Fence.Key, Operation: pa.DispatchOperation, IdempotencyKey: "callback-" + req.TaskID, ContentHash: hash}}
	if pa.ValidateAppearance(c.BotAppearance) == nil {
		owner.BotAppearance = c.BotAppearance
	}
	return owner, verifiedDir, nil
}

// checkBotCallbackTurnBinding prevents a late request from an older turn from
// borrowing a newer turn's authority after the Bot switches turns.
func checkBotCallbackTurnBinding(bot BotCaller, c AssistantCurrent) error {
	if bot.TurnAlive != nil && !bot.TurnAlive() {
		return refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	}
	if bot.TurnID != "" && c.ActiveTurnID != bot.TurnID {
		return refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	}
	if bot.Fence != (pa.Fence{}) && c.Fence != bot.Fence {
		return refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	}
	return nil
}

// checkBotCallbackAuthority enforces turn provenance, Project grant, and
// same-Project canonical workspace membership before a Bot starts a callback.
func checkBotCallbackAuthority(ctx context.Context, c AssistantCurrent, dir string) (string, error) {
	if !c.CallbackPersonChain {
		switch c.CallbackOriginRefusal {
		case "callback_peer_request":
			return "", refuse(http.StatusForbidden, "bot_callback_peer_request_refused",
				"A Bot turn handling another Bot's request cannot start a callback; ask the person directly in this Bot's chat.")
		case "callback_routine":
			return "", refuse(http.StatusForbidden, "bot_callback_routine_refused",
				"A routine turn without a callback grant cannot start a callback; run it from a turn the person started in this Bot's chat.")
		case "callback_restart_recovery":
			return "", refuse(http.StatusForbidden, "bot_callback_restart_recovery_refused",
				"A restart-recovery turn runs in read-only mode and cannot start a callback; send a new message in this Bot's chat after recovery finishes.")
		default:
			return "", refuse(http.StatusForbidden, "bot_callback_origin_refused",
				"Starting a callback from a Bot requires a turn with a verified chain to the person; ask the person directly in this Bot's chat.")
		}
	}
	if !c.CallbackAllowed {
		if c.CallbackGrantRefusal == "callback_read_only" {
			return "", refuse(http.StatusForbidden, "bot_callback_not_granted",
				"This Bot's permission mode is read-only or plan-only and does not grant starting callbacks; change the Bot's permission setting to Auto or Approve automatically.")
		}
		return "", refuse(http.StatusForbidden, "bot_callback_not_granted",
			"This Bot is not granted to start Project callbacks; it requires an enabled repository Project with execution permission.")
	}
	verifiedDir, ok := verifyBotCallbackDir(ctx, c, dir)
	if !ok {
		return "", refuse(http.StatusForbidden, "bot_callback_cross_project_refused",
			"A Bot callback's working directory must stay inside this Bot's own Project repository (or one of its linked worktrees); use dispatch_work with project for another Project.")
	}
	return verifiedDir, nil
}

// verifyBotCallbackDir resolves both directories to canonical paths and
// delegates repository/worktree membership to projects.VerifyProjectWorkspace,
// rejecting nested foreign repositories and unregistered worktrees.
func verifyBotCallbackDir(ctx context.Context, c AssistantCurrent, dir string) (string, bool) {
	projectDir := strings.TrimSpace(c.Project.Directory)
	if projectDir == "" || strings.TrimSpace(dir) == "" {
		return "", false
	}
	projectRoot, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return "", false
	}
	targetDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	projectRoot = filepath.Clean(projectRoot)
	targetDir = filepath.Clean(targetDir)
	if err := projects.VerifyProjectWorkspace(ctx, projectRoot, targetDir); err != nil {
		return "", false
	}
	return targetDir, true
}

func sameCallbackReplayDir(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	ea, errA := filepath.EvalSymlinks(ca)
	eb, errB := filepath.EvalSymlinks(cb)
	return errA == nil && errB == nil && filepath.Clean(ea) == filepath.Clean(eb)
}

func (b *Broker) callbackDaemonEnv() map[string]string {
	if b.CallbackDaemonEnv == nil {
		return nil
	}
	return filterCallbackDaemonEnv(b.CallbackDaemonEnv())
}

func (b *Broker) replayCallback(ctx context.Context, held Record, intent string, req CallbackRequest) (Dispatched, error) {
	if held.Callback == nil {
		return Dispatched{}, refuseWith(http.StatusConflict, "task_exists",
			"A task with this id exists and is not a callback; nothing was started.", map[string]any{"task": held.ID})
	}
	priorIntent := held.Callback.Intent
	if priorIntent == "" {
		priorIntent = CallbackIntentWait
	}
	if priorIntent != intent {
		return Dispatched{}, refuseWith(http.StatusConflict, "intent_conflict",
			"This callback id already has a different intent; nothing was started.", map[string]any{"task": held.ID})
	}
	if err := b.checkCallbackReplay(ctx, held, req); err != nil {
		return Dispatched{}, err
	}
	return Dispatched{Record: held, Replayed: true}, nil
}

// checkCallbackReplay verifies that a resent task_id belongs to the same
// caller and describes the same callback command before answering Replayed.
func (b *Broker) checkCallbackReplay(ctx context.Context, held Record, req CallbackRequest) error {
	workConflict := (req.WorkID != "" || held.WorkFrom == work.WorkNamed) && held.WorkID != req.WorkID
	if held.Title != strings.TrimSpace(req.Title) ||
		!slices.Equal(held.Callback.Argv, req.Argv) ||
		!sameCallbackReplayDir(held.Callback.Dir, req.Dir) ||
		workConflict {
		return refuseWith(http.StatusConflict, "callback_conflict",
			"This callback id already exists with different arguments; use a new task_id for a different command.",
			map[string]any{"task": held.ID})
	}
	if held.AssistantOwner != nil {
		bot, ok := b.botRoot(ctx, &req.Root)
		if !ok || bot.Key != held.AssistantOwner.Fence.Key {
			return refuseWith(http.StatusConflict, "callback_conflict",
				"This callback id belongs to a different Bot caller; nothing was started.",
				map[string]any{"task": held.ID})
		}
		return nil
	}
	if held.Root != nil && (req.Root.SessionID != held.Root.SessionID || req.Root.Assistant != held.Root.Assistant) {
		return refuseWith(http.StatusConflict, "callback_conflict",
			"This callback id belongs to a different Session caller; nothing was started.",
			map[string]any{"task": held.ID})
	}
	return nil
}
