package botsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type CallbackCommand struct {
	TaskID string
	Title  string
	Argv   []string
	Dir    string
}

// WorkspaceVerifier checks membership of the working directory in the Bot's Project.
type WorkspaceVerifier interface {
	VerifyProjectWorkspace(ctx context.Context, root, workspace string) error
}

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

func FilterCallbackDaemonEnv(in map[string]string) map[string]string {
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

// CallbackOwner makes a callback the Bot's work, from the source's own
// current view of the Bot (fence, active turn), never from the request. It
// verifies that the caller is still bound to the exact active turn and returns
// the canonical verified directory so record, hash, and execution share one
// resolved path.
func (b *Service[R]) CallbackOwner(ctx context.Context, bot BotCaller, req CallbackCommand, projects WorkspaceVerifier) (*model.AssistantOwner, string, error) {
	if b.WorkChangedSink() == nil || b.WorkCompletedSink() == nil {
		return nil, "", model.Refuse(http.StatusUnprocessableEntity, "bot_dispatch_unavailable",
			"The Bot host is not running, so a Bot's callback has nobody to wake; nothing was started.")
	}
	if bot.TurnAlive != nil && !bot.TurnAlive() {
		return nil, "", model.Refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	}
	// Strip the HTTP machine-token access verdict before asking the Bot host:
	// the route already authenticated the machine caller and matched the live
	// Bot native session, and the host's source check must not read that
	// machine token as a missing human gate proof.
	c, err := b.CurrentAssistantAuthority().CurrentWriter(HostContext(ctx), bot.Key)
	if err != nil {
		return nil, "", BotAgentRefusal(err)
	}
	if err := checkBotCallbackTurnBinding(bot, c); err != nil {
		return nil, "", err
	}
	verifiedDir, err := checkBotCallbackAuthority(projects, ctx, c, req.Dir)
	if err != nil {
		return nil, "", err
	}
	if bot.TurnAlive != nil && !bot.TurnAlive() {
		return nil, "", model.Refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	}
	body, _ := json.Marshal(struct {
		Title string
		Argv  []string
		Dir   string
	}{strings.TrimSpace(req.Title), req.Argv, verifiedDir})
	digest := sha256.Sum256(body)
	hash := hex.EncodeToString(digest[:])
	owner := &model.AssistantOwner{Fence: c.Fence, BotName: c.BotName, TurnID: c.ActiveTurnID, RequestHash: hash, ContinueOnCompletion: true,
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
		return model.Refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	}
	if bot.TurnID != "" && c.ActiveTurnID != bot.TurnID {
		return model.Refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	}
	if bot.Fence != (pa.Fence{}) && c.Fence != bot.Fence {
		return model.Refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	}
	return nil
}

// checkBotCallbackAuthority enforces turn provenance, Project grant, and
// same-Project canonical workspace membership before a Bot starts a callback.
func checkBotCallbackAuthority(p WorkspaceVerifier, ctx context.Context, c AssistantCurrent, dir string) (string, error) {
	if !c.CallbackPersonChain {
		switch c.CallbackOriginRefusal {
		case "callback_peer_request":
			return "", model.Refuse(http.StatusForbidden, "bot_callback_peer_request_refused",
				"A Bot turn handling another Bot's request cannot start a callback; ask the person directly in this Bot's chat.")
		case "callback_routine":
			return "", model.Refuse(http.StatusForbidden, "bot_callback_routine_refused",
				"A routine turn without a callback grant cannot start a callback; run it from a turn the person started in this Bot's chat.")
		case "callback_restart_recovery":
			return "", model.Refuse(http.StatusForbidden, "bot_callback_restart_recovery_refused",
				"A restart-recovery turn runs in read-only mode and cannot start a callback; send a new message in this Bot's chat after recovery finishes.")
		default:
			return "", model.Refuse(http.StatusForbidden, "bot_callback_origin_refused",
				"Starting a callback from a Bot requires a turn with a verified chain to the person; ask the person directly in this Bot's chat.")
		}
	}
	if !c.CallbackAllowed {
		if c.CallbackGrantRefusal == "callback_read_only" {
			return "", model.Refuse(http.StatusForbidden, "bot_callback_not_granted",
				"This Bot's permission mode is read-only or plan-only and does not grant starting callbacks; change the Bot's permission setting to Auto or Approve automatically.")
		}
		return "", model.Refuse(http.StatusForbidden, "bot_callback_not_granted",
			"This Bot is not granted to start Project callbacks; it requires an enabled repository Project with execution permission.")
	}
	verifiedDir, ok := verifyBotCallbackDir(p, ctx, c, dir)
	if !ok {
		return "", model.Refuse(http.StatusForbidden, "bot_callback_cross_project_refused",
			"A Bot callback's working directory must stay inside this Bot's own Project repository (or one of its linked worktrees); use dispatch_work with project for another Project.")
	}
	return verifiedDir, nil
}

// verifyBotCallbackDir resolves both directories to canonical paths and
// delegates repository/worktree membership to project.VerifyProjectWorkspace,
// rejecting nested foreign repositories and unregistered worktrees.
func verifyBotCallbackDir(p WorkspaceVerifier, ctx context.Context, c AssistantCurrent, dir string) (string, bool) {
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
	if err := p.VerifyProjectWorkspace(ctx, projectRoot, targetDir); err != nil {
		return "", false
	}
	return targetDir, true
}

func SameCallbackReplayDir(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	ea, errA := filepath.EvalSymlinks(ca)
	eb, errB := filepath.EvalSymlinks(cb)
	return errA == nil && errB == nil && filepath.Clean(ea) == filepath.Clean(eb)
}

// DaemonEnvironment filters the configured installation target for a callback.
func (b *Service[R]) DaemonEnvironment() map[string]string {
	if b.CallbackDaemonEnv == nil {
		return nil
	}
	return FilterCallbackDaemonEnv(b.CallbackDaemonEnv())
}

// BotAgentRefusal says a Bot admission's answer as a broker refusal, so the
// CLI prints a code and the route logs it. A turn that is over is its own
// code: the agent's command outlived the turn that may act as the Bot.
func BotAgentRefusal(err error) error {
	var ref model.Refusal
	if errors.As(err, &ref) {
		return ref
	}
	var f *pa.Failure
	if !errors.As(err, &f) {
		return err
	}
	switch f.Code {
	case pa.Revoked, pa.StaleGeneration, pa.StaleVersion:
		return model.Refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	case pa.CapacityFull:
		return model.RefuseWith(http.StatusTooManyRequests, "over_capacity",
			"All child slots for this Bot are busy; retry when one finishes.", map[string]any{"retry_after": max(f.RetryAfterSeconds, 60)})
	}
	return model.RefuseRaw(http.StatusForbidden, "bot_dispatch_refused",
		"The Bot's dispatch refused this: "+string(f.Code)+" ("+f.Field+"); nothing was started.")
}
