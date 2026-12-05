package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// botCallbackOwner makes a callback the Bot's work, from the source's own
// current view of the Bot (fence, active turn), never from the request. Its
// command hashes what runs, so a resend of the same id is the same work.
func (b *Broker) botCallbackOwner(ctx context.Context, bot BotCaller, req CallbackRequest) (*AssistantOwner, error) {
	if b.AssistantWorkChanged == nil || b.AssistantWorkCompleted == nil {
		return nil, refuse(http.StatusUnprocessableEntity, "bot_dispatch_unavailable",
			"The Bot host is not running, so a Bot's callback has nobody to wake; nothing was started.")
	}
	// Strip the HTTP machine-token access verdict before asking the Bot host:
	// the route already authenticated the machine caller and matched the live
	// Bot native session, and the host's source check must not read that
	// machine token as a missing human gate proof.
	c, err := b.AssistantAuthority.currentWriter(HostContext(ctx), bot.Key)
	if err != nil {
		return nil, botAgentRefusal(err)
	}
	if err := checkBotCallbackAuthority(c, req.Dir); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(struct {
		Title string
		Argv  []string
		Dir   string
	}{req.Title, req.Argv, req.Dir})
	digest := sha256.Sum256(body)
	hash := hex.EncodeToString(digest[:])
	owner := &AssistantOwner{Fence: c.Fence, BotName: c.BotName, TurnID: c.ActiveTurnID, RequestHash: hash, ContinueOnCompletion: true,
		Command: pa.Command{Key: c.Fence.Key, Operation: pa.DispatchOperation, IdempotencyKey: "callback-" + req.TaskID, ContentHash: hash}}
	if pa.ValidateAppearance(c.BotAppearance) == nil {
		owner.BotAppearance = c.BotAppearance
	}
	return owner, nil
}

// checkBotCallbackAuthority enforces turn provenance, Project grant, and
// same-Project directory scoping before a Bot may start a daemon callback.
func checkBotCallbackAuthority(c AssistantCurrent, dir string) error {
	if !c.CallbackPersonChain {
		switch c.CallbackOriginRefusal {
		case "callback_peer_request":
			return refuse(http.StatusForbidden, "bot_callback_peer_request_refused",
				"A Bot turn handling another Bot's request cannot start a callback; ask the person directly in this Bot's chat.")
		case "callback_routine":
			return refuse(http.StatusForbidden, "bot_callback_routine_refused",
				"A routine turn without a callback grant cannot start a callback; run it from a turn the person started in this Bot's chat.")
		case "callback_restart_recovery":
			return refuse(http.StatusForbidden, "bot_callback_restart_recovery_refused",
				"A restart-recovery turn runs in read-only mode and cannot start a callback; send a new message in this Bot's chat after recovery finishes.")
		default:
			return refuse(http.StatusForbidden, "bot_callback_origin_refused",
				"Starting a callback from a Bot requires a turn with a verified chain to the person; ask the person directly in this Bot's chat.")
		}
	}
	if !c.CallbackAllowed {
		if c.CallbackGrantRefusal == "callback_read_only" {
			return refuse(http.StatusForbidden, "bot_callback_not_granted",
				"This Bot's permission mode is read-only or plan-only and does not grant starting callbacks; change the Bot's permission setting to Auto or Approve automatically.")
		}
		return refuse(http.StatusForbidden, "bot_callback_not_granted",
			"This Bot is not granted to start Project callbacks; it requires an enabled repository Project with execution permission.")
	}
	if !sameBotCallbackProject(c, dir) {
		return refuse(http.StatusForbidden, "bot_callback_cross_project_refused",
			"A Bot callback's working directory must stay inside this Bot's own Project repository (or one of its linked worktrees); use dispatch_work with project for another Project.")
	}
	return nil
}

// sameBotCallbackProject verifies that dir resolves inside the Bot's own
// canonical Project directory or a linked worktree of the same repository.
func sameBotCallbackProject(c AssistantCurrent, dir string) bool {
	projectDir := strings.TrimSpace(c.Project.Directory)
	if projectDir == "" || strings.TrimSpace(dir) == "" {
		return false
	}
	projectRoot, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return false
	}
	targetDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	projectRoot = filepath.Clean(projectRoot)
	targetDir = filepath.Clean(targetDir)
	if rel, err := filepath.Rel(projectRoot, targetDir); err == nil &&
		rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
		return true
	}
	if c.Fence.Project.Kind == pa.RepositoryProject && c.Fence.Project.CanonicalID != "" {
		if scope, ok := projects.ResolveScope(targetDir); ok &&
			scope.Kind == projects.ScopeRepository && scope.Key == c.Fence.Project.CanonicalID {
			return true
		}
	}
	return false
}
