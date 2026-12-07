package sessionfeatures

import (
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *Service) Hooks() httptransport.SessionFeaturesHooks {
	return httptransport.SessionFeaturesHooks{
		SessionTail: s.sessionTail, NamingAssistant: s.namingAssistantFor,
		TitleRoute: s.titleRoute, MachineTitleRoute: s.machineTitleRoute,
		AutomaticTitle: s.AutomaticOwnedTitle, NameHandoff: s.NameUntitledHandoff,
		WithOwnTitles: s.WithOwnSessionTitles, DisplayLabel: s.SessionDisplayLabel,
		PublishedLabel: s.PublishedSessionLabel, RecapsOn: s.recaps.On, RecapFor: s.recaps.For,
		PromptSuggestion: s.PromptSuggestion, ReloadPromptSuggestions: s.ReloadPromptSuggestions,
		WaitTargets: s.WaitTargets, Rotation: s.RotationInfo, RunIntent: s.RunIntent,
		StartWaiting: s.StartWaiting, CapacityMeasures: s.sessionCapacityMeasures,
	}
}

func (s *Service) PromptSuggestion(item session.Session, requested string, now time.Time) *contract.PromptSuggestion {
	return s.promptSuggestions.observe(item, requested, now)
}
