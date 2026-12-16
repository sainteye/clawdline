package projectassistants

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// BrowserBroker provides the Session registry and notice/receipt services.

// BrowserOwnerBot looks up a current tab owner for new-site notices.
func (s *runtimeState) BrowserOwnerBot(ctx context.Context, owner string) (projectassistanthost.BrowserOwnerBot, bool, error) {
	current, err := s.BrowserChoiceOwners(ctx, []string{owner})
	bot, found := current[owner]
	return bot, found, err
}

// BrowserChoiceOwners reads the current Bot owners once for browser upkeep.
func (s *runtimeState) BrowserChoiceOwners(ctx context.Context, owners []string) (map[string]projectassistanthost.BrowserOwnerBot, error) {
	p := &s.projectAssistants
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil {
		return nil, errors.New("Bot host unavailable")
	}
	return h.BrowserChoiceOwners(ctx, owners)
}

// projectAssistantBrowser gives Host-bound Bot turns the same browser engine
// the CLI uses, under a Host-derived owner. It adds no route: the live-Session
// check on /v1/browser/commands is unchanged, and a model never reaches here
// except through its current turn's owned MCP tools.
func (s *hostRuntime) projectAssistantBrowser() *projectassistanthost.BrowserAccess {
	svc := s.browserService()
	if svc == nil {
		return nil
	}
	return &projectassistanthost.BrowserAccess{
		Status: func(ctx context.Context, owner string, scoped bool) (app.BrowserStatus, error) {
			policy, err := svc.Policy()
			if err != nil {
				return app.BrowserStatus{}, browserFailure(browserbridge.StateWriteFailed)
			}
			profiles := svc.Profiles()
			read := profiles.SelectedStatus
			if scoped {
				read = profiles.ScopedStatus
			}
			mode, status, readiness := read(owner, policy)
			out := app.BrowserStatus{Mode: mode, Connected: status.Connected, Stopped: status.Stopped, Tabs: []app.BrowserTab{}}
			out.SessionChoicesUsed = status.SessionChoicesUsed
			out.SessionChoicesLimit = status.SessionChoicesLimit
			out.CanOpen = readiness[mode].Ready && status.SessionChoiceAvailable && !status.Stopped && !status.StateError
			for _, tab := range status.Tabs {
				if tab.Conversation != owner {
					continue
				}
				out.Tabs = append(out.Tabs, app.BrowserTab{Tab: tab.Tab, Mode: tab.Mode, Current: tab.Current, Person: tab.Person})
			}
			return out, ctx.Err()
		},
		Command: func(ctx context.Context, owner string, command app.BrowserCommand) (app.BrowserResult, error) {
			return s.projectAssistantBrowserCommand(ctx, nil, owner, command)
		},
		ScopedCommand: s.projectAssistantBrowserCommand,
	}
}

func (s *hostRuntime) projectAssistantBrowserCommand(ctx, lifetime context.Context, owner string, command app.BrowserCommand) (app.BrowserResult, error) {
	svc := s.browserService()
	if svc == nil {
		return app.BrowserResult{}, browserFailure(browserbridge.Disabled)
	}
	policy, err := svc.Policy()
	if err != nil {
		return app.BrowserResult{}, browserFailure(browserbridge.StateWriteFailed)
	}
	profiles := svc.Profiles()
	value, err := profiles.DoBot(ctx, lifetime, owner, command.Op, command.Args, policy, command.Mode, command.Files)
	if err != nil {
		return app.BrowserResult{}, browserFailure(err)
	}
	return app.BrowserResult{Value: value}, nil
}

// browserFailure keeps the engine's typed code for the Bot, as the CLI route does.
func browserFailure(err error) error {
	var arg *browserbridge.ArgError
	if errors.As(err, &arg) {
		return &app.BrowserFailure{Code: string(arg.Code), Field: arg.Field, Message: arg.Field + ": " + arg.Message}
	}
	if refusal, ok := browserbridge.IsRefusal(err); ok {
		if refusal == browserbridge.SessionChoicesFull {
			return &app.BrowserFailure{Code: string(refusal), Message: browserbridge.SessionChoicesFullMessage}
		}
		if refusal == browserbridge.AgentTabsFull {
			return &app.BrowserFailure{Code: string(refusal), Message: "Use navigate with an existing tab, or close a tab you finished using before opening another."}
		}
		return &app.BrowserFailure{Code: string(refusal)}
	}
	var page *browserbridge.ExtensionError
	if errors.As(err, &page) {
		return &app.BrowserFailure{Code: "browser_page_error", Message: page.Message}
	}
	return &app.BrowserFailure{Code: "browser_internal"}
}

// ResolveBrowserBotTarget resolves a person's Bot against the active Host.
func (s *runtimeState) ResolveBrowserBotTarget(ctx context.Context, botID, conversation string, write bool) (projectassistanthost.BrowserTarget, error) {
	p := &s.projectAssistants
	p.mu.RLock()
	h, stopped := p.host, p.stopped
	p.mu.RUnlock()
	if h == nil || stopped {
		return projectassistanthost.BrowserTarget{}, paHTTPFailure(pa.Disabled, "feature")
	}
	return h.BrowserTarget(ctx, botID, conversation, write)
}
