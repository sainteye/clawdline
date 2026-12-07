package http

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (s *Server) withOwnSessionTitles(base ownrecords.Snapshot, now time.Time) ownrecords.Snapshot {
	if project := s.sessionFeaturesHooks().WithOwnTitles; project != nil {
		return project(base, now)
	}
	return base
}

func (s *Server) sessionDisplayLabel(ctx context.Context, item session.Session) string {
	if label := s.sessionFeaturesHooks().DisplayLabel; label != nil {
		return label(ctx, item)
	}
	return rowLabel(item, ownrecords.Titles{}, "")
}

func (s *Server) publishedSessionLabel(item session.Session) string {
	if label := s.sessionFeaturesHooks().PublishedLabel; label != nil {
		return label(item)
	}
	return ""
}

func (s *Server) promptSuggestion(item session.Session, requested string, now time.Time) *contract.PromptSuggestion {
	if suggest := s.sessionFeaturesHooks().PromptSuggestion; suggest != nil {
		return suggest(item, requested, now)
	}
	return nil
}

func (s *Server) reloadPromptSuggestions() {
	if reload := s.sessionFeaturesHooks().ReloadPromptSuggestions; reload != nil {
		reload()
	}
}

func (s *Server) automaticOwnedTitle(ctx context.Context, item session.Session) {
	if title := s.sessionFeaturesHooks().AutomaticTitle; title != nil {
		title(ctx, item)
	}
}

func (s *Server) nameUntitledHandoff(h orchestrator.Handoff) {
	if name := s.sessionFeaturesHooks().NameHandoff; name != nil {
		name(h)
	}
}

// SessionRecapsOn reports whether the current machine settings enable Session recaps.
func (s *Server) SessionRecapsOn() bool {
	h := s.sessionFeaturesHooks()
	return h.RecapFor != nil && h.RecapsOn != nil && h.RecapsOn()
}

// StartWaiting starts the Session waiting notification loop after the broker beat.
func (s *Server) StartWaiting(ctx context.Context) {
	if start := s.sessionFeaturesHooks().StartWaiting; start != nil {
		go start(ctx)
	}
}

func (s *Server) waitTargets(ctx context.Context, tasks []*ownrecords.Task, labels map[string]string,
	places map[string]HeavySlotPlace) ([]contract.SessionWaitTarget, int64) {
	if targets := s.sessionFeaturesHooks().WaitTargets; targets != nil {
		return targets(ctx, tasks, labels, places)
	}
	return nil, 0
}
