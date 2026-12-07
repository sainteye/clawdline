package daemon

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (part *sessionAssembly) withOwnSessionTitles(base ownrecords.Snapshot, now time.Time) ownrecords.Snapshot {
	s := part.server
	if project := s.sessionFeaturesHooks().WithOwnTitles; project != nil {
		return project(base, now)
	}
	return base
}

func (part *sessionAssembly) sessionDisplayLabel(ctx context.Context, item session.Session) string {
	s := part.server
	if label := s.sessionFeaturesHooks().DisplayLabel; label != nil {
		return label(ctx, item)
	}
	return daemonports.SessionRowLabel(item, ownrecords.Titles{}, "")
}

func (part *sessionAssembly) publishedSessionLabel(item session.Session) string {
	s := part.server
	if label := s.sessionFeaturesHooks().PublishedLabel; label != nil {
		return label(item)
	}
	return ""
}

func (part *sessionAssembly) promptSuggestion(item session.Session, requested string, now time.Time) *contract.PromptSuggestion {
	s := part.server
	if suggest := s.sessionFeaturesHooks().PromptSuggestion; suggest != nil {
		return suggest(item, requested, now)
	}
	return nil
}

func (part *sessionAssembly) reloadPromptSuggestions() {
	s := part.server
	if reload := s.sessionFeaturesHooks().ReloadPromptSuggestions; reload != nil {
		reload()
	}
}

func (part *sessionAssembly) automaticOwnedTitle(ctx context.Context, item session.Session) {
	s := part.server
	if title := s.sessionFeaturesHooks().AutomaticTitle; title != nil {
		title(ctx, item)
	}
}

func (part *sessionAssembly) nameUntitledHandoff(h orchestrator.Handoff) {
	s := part.server
	if name := s.sessionFeaturesHooks().NameHandoff; name != nil {
		name(h)
	}
}

// SessionRecapsOn reports whether the current machine settings enable Session recaps.
func (part *sessionAssembly) SessionRecapsOn() bool {
	s := part.server
	h := s.sessionFeaturesHooks()
	return h.RecapFor != nil && h.RecapsOn != nil && h.RecapsOn()
}

// StartWaiting starts the Session waiting notification loop after the broker beat.
func (part *sessionAssembly) StartWaiting(ctx context.Context) {
	s := part.server
	if start := s.sessionFeaturesHooks().StartWaiting; start != nil {
		go start(ctx)
	}
}

func (part *sessionAssembly) waitTargets(ctx context.Context, tasks []*ownrecords.Task, labels map[string]string,
	places map[string]daemonports.HeavySlotPlace) ([]contract.SessionWaitTarget, int64) {
	s := part.server
	if targets := s.sessionFeaturesHooks().WaitTargets; targets != nil {
		return targets(ctx, tasks, labels, places)
	}
	return nil, 0
}
