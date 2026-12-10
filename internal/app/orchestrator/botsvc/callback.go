package botsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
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
// verifies that the caller is still bound to the exact active turn. The
// caller passes the resolved directory used for recording and execution.
func (b *Service[R]) CallbackOwner(ctx context.Context, bot BotCaller, req CallbackCommand) (*model.AssistantOwner, error) {
	if b.WorkChangedSink() == nil || b.WorkCompletedSink() == nil {
		return nil, model.Refuse(http.StatusUnprocessableEntity, "bot_dispatch_unavailable",
			"The Bot host is not running, so a Bot's callback has nobody to wake; nothing was started.")
	}
	if bot.TurnAlive != nil && !bot.TurnAlive() {
		return nil, StaleCallbackTurn()
	}
	// Strip the HTTP machine-token access verdict before asking the Bot host:
	// the route already authenticated the machine caller and matched the live
	// Bot native session, and the host's source check must not read that
	// machine token as a missing human gate proof.
	c, err := b.CurrentAssistantAuthority().CurrentWriter(HostContext(ctx), bot.Key)
	if err != nil {
		return nil, BotAgentRefusal(err)
	}
	if err := checkBotCallbackTurnBinding(bot, c); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(struct {
		Title string
		Argv  []string
		Dir   string
	}{strings.TrimSpace(req.Title), req.Argv, req.Dir})
	digest := sha256.Sum256(body)
	hash := hex.EncodeToString(digest[:])
	owner := &model.AssistantOwner{Fence: c.Fence, BotName: c.BotName, TurnID: c.ActiveTurnID, RequestHash: hash, ContinueOnCompletion: true,
		Command: pa.Command{Key: c.Fence.Key, Operation: pa.DispatchOperation, IdempotencyKey: "callback-" + req.TaskID, ContentHash: hash}}
	if pa.ValidateAppearance(c.BotAppearance) == nil {
		owner.BotAppearance = c.BotAppearance
	}
	return owner, nil
}

// StaleCallbackTurn means no current execution matches the callback caller.
func StaleCallbackTurn() error {
	return model.Refuse(http.StatusConflict, "bot_turn_ended",
		"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
}

// checkBotCallbackTurnBinding prevents a late request from an older turn from
// borrowing a newer turn's authority after the Bot switches turns.
func checkBotCallbackTurnBinding(bot BotCaller, c AssistantCurrent) error {
	if bot.TurnAlive != nil && !bot.TurnAlive() {
		return StaleCallbackTurn()
	}
	if bot.TurnID != "" && c.ActiveTurnID != bot.TurnID {
		return StaleCallbackTurn()
	}
	if bot.Fence != (pa.Fence{}) && c.Fence != bot.Fence {
		return StaleCallbackTurn()
	}
	return nil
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
