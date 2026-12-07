package http

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type TestSessionFeatureOptions struct {
	PlanIntent    func(context.Context, string, []planner.Place, []string) (contract.IntentDraft, error)
	NameSession   func(context.Context, string, string) (string, error)
	SuggestPrompt func(context.Context, string, string, time.Duration) (string, error)
	RecordPath    func(session.Session) string
}

type TestSessionFeatures struct {
	SaveTitle  func(session.Session, string, time.Time) (string, error)
	SmartTitle func(http.ResponseWriter, *http.Request, string, context.Context)
}

var BuildSessionFeaturesTestModule func(*Server, string, SessionFeaturesRuntime, TestSessionFeatureOptions) (RouteModule, TestSessionFeatures)

func mountTestSessionFeatures(s *Server, opts TestSessionFeatureOptions) TestSessionFeatures {
	runtime := SessionFeaturesRuntimeFor(s)
	if opts.RecordPath != nil {
		runtime.RecordPath = opts.RecordPath
	}
	module, features := BuildSessionFeaturesTestModule(s, s.cfg.Dir, runtime, opts)
	WithRouteModule(module)(s)
	return features
}

func testPromptSuggestionUsage(s *Server) (int, int) {
	readings := s.sessionFeaturesHooks().CapacityMeasures()
	return int(readings["session.prompt_suggestion_turns"]().Used), int(readings["session.prompt_suggestion_runs"]().Used)
}
