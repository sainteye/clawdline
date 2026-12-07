package http

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// BrowserBroker provides the Session registry and notice/receipt services.
func (s *Server) BrowserBroker() *orchestrator.Broker { return s.broker }

// ResolveBrowserBotTarget resolves a person's Bot against the active Host.
func (s *Server) ResolveBrowserBotTarget(ctx context.Context, botID, conversation string, write bool) (projectassistanthost.BrowserTarget, error) {
	p := &s.projectAssistants
	p.mu.RLock()
	h, stopped := p.host, p.stopped
	p.mu.RUnlock()
	if h == nil || stopped {
		return projectassistanthost.BrowserTarget{}, paHTTPFailure(pa.Disabled, "feature")
	}
	return h.BrowserTarget(ctx, botID, conversation, write)
}

// BrowserOwnerBot looks up a current tab owner for new-site notices.
func (s *Server) BrowserOwnerBot(ctx context.Context, owner string) (projectassistanthost.BrowserOwnerBot, bool, error) {
	p := &s.projectAssistants
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil {
		return projectassistanthost.BrowserOwnerBot{}, false, nil
	}
	return h.BrowserOwnerBot(ctx, owner)
}

func (s *Server) setBrowserAwareSettings(f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	if svc := s.browserService(); svc != nil {
		return svc.SetSettings(f, changes)
	}
	return f.Set(changes)
}

func (s *Server) forgetClosedBrowser(conversation string) {
	if svc := s.browserService(); svc != nil {
		svc.ForgetClosedSession(conversation)
	}
}

// projectAssistantBrowser gives Host-bound Bot turns the same browser engine
// the CLI uses, under a Host-derived owner. It adds no route: the live-Session
// check on /v1/browser/commands is unchanged, and a model never reaches here
// except through its current turn's owned MCP tools.
func (s *Server) projectAssistantBrowser() *projectassistanthost.BrowserAccess {
	svc := s.browserService()
	if svc == nil {
		return nil
	}
	return &projectassistanthost.BrowserAccess{
		Status: func(ctx context.Context, owner string) (app.BrowserStatus, error) {
			policy, err := svc.Policy()
			if err != nil {
				return app.BrowserStatus{}, browserFailure(browserbridge.StateWriteFailed)
			}
			mode, status, _ := svc.Profiles().SelectedStatus(owner, policy)
			out := app.BrowserStatus{Mode: mode, Connected: status.Connected, Stopped: status.Stopped, Tabs: []app.BrowserTab{}}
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

func (s *Server) projectAssistantBrowserCommand(ctx, lifetime context.Context, owner string, command app.BrowserCommand) (app.BrowserResult, error) {
	svc := s.browserService()
	if svc == nil {
		return app.BrowserResult{}, browserFailure(browserbridge.Disabled)
	}
	policy, err := svc.Policy()
	if err != nil {
		return app.BrowserResult{}, browserFailure(browserbridge.StateWriteFailed)
	}
	profiles := svc.Profiles()
	var value json.RawMessage
	if lifetime == nil {
		value, err = profiles.DoOwned(ctx, owner, command.Op, command.Args, policy, command.Mode)
	} else {
		value, err = profiles.DoScoped(ctx, lifetime, owner, command.Op, command.Args, policy, command.Mode)
	}
	if err != nil {
		return app.BrowserResult{}, browserFailure(err)
	}
	return app.BrowserResult{Value: value}, nil
}

// browserFailure keeps the engine's typed code for the Bot, as the CLI route does.
func browserFailure(err error) error {
	var arg *browserbridge.ArgError
	if errors.As(err, &arg) {
		return &app.BrowserFailure{Code: string(arg.Code), Message: arg.Field + ": " + arg.Message}
	}
	if refusal, ok := browserbridge.IsRefusal(err); ok {
		return &app.BrowserFailure{Code: string(refusal)}
	}
	var page *browserbridge.ExtensionError
	if errors.As(err, &page) {
		return &app.BrowserFailure{Code: "browser_page_error", Message: page.Message}
	}
	return &app.BrowserFailure{Code: "browser_internal"}
}
