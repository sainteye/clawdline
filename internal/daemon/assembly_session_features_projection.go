package daemon

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func withOwnSessionTitles(s *Server, base ownrecords.Snapshot, now time.Time) ownrecords.Snapshot {
	if project := sessionFeaturesHooks(s).WithOwnTitles; project != nil {
		return project(base, now)
	}
	return base
}

func sessionDisplayLabel(s *Server, ctx context.Context, item session.Session) string {
	if label := sessionFeaturesHooks(s).DisplayLabel; label != nil {
		return label(ctx, item)
	}
	return daemonports.SessionRowLabel(item, ownrecords.Titles{}, "")
}

func publishedSessionLabel(s *Server, item session.Session) string {
	if label := sessionFeaturesHooks(s).PublishedLabel; label != nil {
		return label(item)
	}
	return ""
}

func promptSuggestion(s *Server, item session.Session, requested string, now time.Time) *contract.PromptSuggestion {
	if suggest := sessionFeaturesHooks(s).PromptSuggestion; suggest != nil {
		return suggest(item, requested, now)
	}
	return nil
}

func reloadPromptSuggestions(s *Server) {
	if reload := sessionFeaturesHooks(s).ReloadPromptSuggestions; reload != nil {
		reload()
	}
}

func automaticOwnedTitle(s *Server, ctx context.Context, item session.Session) {
	if title := sessionFeaturesHooks(s).AutomaticTitle; title != nil {
		title(ctx, item)
	}
}

func nameUntitledHandoff(s *Server, h brokerstate.Handoff) {
	if name := sessionFeaturesHooks(s).NameHandoff; name != nil {
		name(h)
	}
}

// SessionRecapsOn reports whether the current machine settings enable Session recaps.
func SessionRecapsOn(s *Server) bool {
	h := sessionFeaturesHooks(s)
	return h.RecapFor != nil && h.RecapsOn != nil && h.RecapsOn()
}

// StartWaiting starts the Session waiting notification loop after the broker beat.
func (s *Server) StartWaiting(ctx context.Context) {
	if start := sessionFeaturesHooks(s).StartWaiting; start != nil {
		go start(ctx)
	}
}

func waitTargets(s *Server, ctx context.Context, tasks []*ownrecords.Task, labels map[string]string,
	places map[string]daemonports.HeavySlotPlace) ([]contract.SessionWaitTarget, int64) {
	if targets := sessionFeaturesHooks(s).WaitTargets; targets != nil {
		return targets(ctx, tasks, labels, places)
	}
	return nil, 0
}
