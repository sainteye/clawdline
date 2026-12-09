package daemon

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (a *sessionLifecycleAssembly) withOwnTitles(base ownrecords.Snapshot, now time.Time) ownrecords.Snapshot {
	if a.ext != nil && a.ext.sessionFeatures.WithOwnTitles != nil {
		return a.ext.sessionFeatures.WithOwnTitles(base, now)
	}
	return base
}

func (a *sessionLifecycleAssembly) displayLabel(ctx context.Context, item session.Session) string {
	if a.ext != nil && a.ext.sessionFeatures.DisplayLabel != nil {
		return a.ext.sessionFeatures.DisplayLabel(ctx, item)
	}
	return daemonports.SessionRowLabel(item, ownrecords.Titles{}, "")
}

func (a *sessionLifecycleAssembly) reloadPromptSuggestions() {
	if a.ext != nil && a.ext.sessionFeatures.ReloadPromptSuggestions != nil {
		a.ext.sessionFeatures.ReloadPromptSuggestions()
	}
}

func (a *sessionLifecycleAssembly) nameUntitledHandoff(h brokerstate.Handoff) {
	if a.ext != nil && a.ext.sessionFeatures.NameHandoff != nil {
		a.ext.sessionFeatures.NameHandoff(h)
	}
}

func (a *sessionLifecycleAssembly) recapsOn() bool {
	if a.ext == nil {
		return false
	}
	h := a.ext.sessionFeatures
	return h.RecapFor != nil && h.RecapsOn != nil && h.RecapsOn()
}

// StartWaiting starts the Session waiting notification loop after the broker beat.
func (s *Server) StartWaiting(ctx context.Context) {
	if s.ext != nil && s.ext.sessionFeatures.StartWaiting != nil {
		go s.ext.sessionFeatures.StartWaiting(ctx)
	}
}
