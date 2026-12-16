package projectassistanthost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// BrowserAccess is the composition's private path to the existing browser
// engine. Host calls it only from a bound tool of the current turn and passes
// an owner it derived itself; there is no route, token or BotID entry point.
type BrowserAccess struct {
	Status        func(ctx context.Context, owner string, scoped bool) (app.BrowserStatus, error)
	Command       func(ctx context.Context, owner string, command app.BrowserCommand) (app.BrowserResult, error)
	ScopedCommand func(ctx, lifetime context.Context, owner string, command app.BrowserCommand) (app.BrowserResult, error)
}

// BrowserOwnerPrefix marks owners that are Bots, never terminal Sessions.
const BrowserOwnerPrefix = "bot-"

// BrowserOwner is the stable tab owner for one Bot conversation: its machine,
// Bot, complete Project scope, conversation and forget epoch. Generation,
// binding, native session and turn are deliberately absent, so a resumed or
// restarted process keeps its own tabs, while a forget, another conversation
// or another Project never reaches them. It is an opaque key, not a credential.
func BrowserOwner(f pa.Fence, forgottenThrough int64) string {
	h := sha256.New()
	for _, part := range []string{
		"clawdline-bot-browser-owner-v1",
		f.Key.MachineID, f.Key.BotID,
		f.Project.MachineID, f.Project.ProjectID, f.Project.CanonicalID, string(f.Project.Kind),
		f.ConversationID, strconv.FormatInt(forgottenThrough, 10),
	} {
		h.Write([]byte(strconv.Itoa(len(part))))
		h.Write([]byte{0})
		h.Write([]byte(part))
	}
	return BrowserOwnerPrefix + hex.EncodeToString(h.Sum(nil))
}

// Routines and work reviews can use the browser without inheriting the main
// conversation's tabs. Each execution binding gets its own owner.
func scopedBrowserTurn(turn pa.Turn) bool {
	return turn.RoutineRunID != "" || pa.WorkCompletionTask(turn) != ""
}

func scopedBrowserOwner(binding pa.ExecutionBinding) string {
	base := BrowserOwner(binding.Fence, binding.ForgottenThrough)
	digest := sha256.Sum256([]byte(base + ":" + binding.Fence.BindingID))
	return BrowserOwnerPrefix + hex.EncodeToString(digest[:])
}

func browserScope(binding pa.ExecutionBinding, turn pa.Turn) error {
	if turn.Room != nil {
		return failure(pa.ScopeDenied, "browser_room")
	}
	if binding.SessionSlot != "" && (turn.RoutineRunID == "" || binding.SessionSlot != "routine-"+turn.RoutineRunID) {
		return failure(pa.ScopeDenied, "browser_session_slot")
	}
	switch turn.Origin {
	case "", pa.UserOrigin, pa.HostNoticeOrigin, pa.BotRequestOrigin:
		return nil
	}
	return failure(pa.ScopeDenied, "browser_turn_origin")
}

func (b *BrowserAccess) available(turn pa.Turn) bool {
	return b != nil && b.Status != nil && b.Command != nil &&
		(!scopedBrowserTurn(turn) || b.ScopedCommand != nil)
}

func (w NativeWork) browserTarget() (*BrowserAccess, string, bool) {
	s := w.scope
	owner := BrowserOwner(s.q.Binding.Fence, s.q.Binding.ForgottenThrough)
	scoped := scopedBrowserTurn(s.turn) || w.discoveryWorker
	if scoped {
		owner = scopedBrowserOwner(s.q.Binding)
	}
	return s.h.o.Browser, owner, scoped
}

func (w NativeWork) BrowserStatus(ctx context.Context) (app.BrowserStatus, error) {
	if !w.caps.browser || w.scope == nil {
		return app.BrowserStatus{}, failure(pa.Disabled, "browser_tools")
	}
	s := w.scope
	if e := browserScope(s.q.Binding, s.turn); e != nil {
		return app.BrowserStatus{}, e
	}
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return app.BrowserStatus{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "browserStatus"); e != nil {
		return app.BrowserStatus{}, e
	}
	browser, owner, scoped := w.browserTarget()
	return browser.Status(ctx, owner, scoped)
}

func (w NativeWork) BrowserCommand(ctx context.Context, command app.BrowserCommand) (app.BrowserResult, error) {
	if !w.caps.browser || w.scope == nil {
		return app.BrowserResult{}, failure(pa.Disabled, "browser_tools")
	}
	s := w.scope
	if e := browserScope(s.q.Binding, s.turn); e != nil {
		return app.BrowserResult{}, e
	}
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return app.BrowserResult{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "browserCommand"); e != nil {
		return app.BrowserResult{}, e
	}
	browser, owner, scoped := w.browserTarget()
	command.Files = pa.BotFileScope{Workspace: s.q.Directory, Scratch: s.q.ScratchDir}
	// A Bot hands a page to the person by keeping its tab: release would
	// drop the Bot as owner, and the person could no longer reach the tab
	// from the Bot's chat. Close still ends a tab the Bot is done with.
	if command.Op == "release" {
		if scoped {
			return app.BrowserResult{Value: json.RawMessage(`{"kept":true,"closes_at_end":true}`)}, nil
		}
		return app.BrowserResult{Value: botTabKept}, nil
	}
	if scoped {
		return browser.ScopedCommand(ctx, s.life.sealed, owner, command)
	}
	return browser.Command(ctx, owner, command)
}
