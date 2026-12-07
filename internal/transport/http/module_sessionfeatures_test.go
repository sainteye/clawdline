package http_test

import (
	"github.com/sainteye/clawdline/internal/daemon/sessionfeatures"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func init() {
	httptransport.BuildSessionFeaturesTestModule = func(s *httptransport.Server, dir string, rt httptransport.SessionFeaturesRuntime, opts httptransport.TestSessionFeatureOptions) (httptransport.RouteModule, httptransport.TestSessionFeatures) {
		module := sessionfeatures.New(sessionfeatures.Options{
			StateDir: dir, PlanIntent: opts.PlanIntent, NameSession: opts.NameSession, SuggestPrompt: opts.SuggestPrompt,
		})
		module.BindRuntime(rt)
		httptransport.WithSessionFeaturesHooks(module.Hooks())(s)
		httptransport.WithCapacityArea("intent", module.IntentCapacityMeasures)(s)
		return module, httptransport.TestSessionFeatures{SaveTitle: module.SaveSessionTitle, SmartTitle: module.SmartSessionTitle}
	}
}
