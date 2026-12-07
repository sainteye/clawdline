package daemonports

import (
	"context"
	"net/http"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	bh "github.com/sainteye/clawdline/internal/domain/botroutinehooks"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

// ProjectAssistantRuntime is the Bot authority shared by daemon modules.
type ProjectAssistantRuntime interface {
	BootProjectAssistants(context.Context, ports.BotShellEnvironment) error
	StartProjectAssistants(context.Context) error
	StopProjectAssistants(context.Context) error
	StartBotNetwork(context.Context, *adaptercloud.Transport) <-chan struct{}
	StartBotRoutineHooks(context.Context, bh.Identity, bh.Cloud) <-chan struct{}
	Identity() (adaptercloud.Identity, error)
	SetProjectAssistantSettings(context.Context, *nextconfig.File, map[string]any) (nextconfig.Values, error)
	BotShellObservation() ports.BotShellObservation
	BotReplyLanguage() string
	BrokerBotAgent(context.Context, string) (orchestrator.BotCaller, bool)
	BotImageOutputs(string) (app.OutputTools, bool)
	LookupDispatchBot(context.Context, pa.BotKey) (pa.Bot, error)
	DecisionAuthority(context.Context, string, string, time.Duration) (pa.DecisionAuthority, error)
	WorkReviewSettled(context.Context, pa.WorkLink, bool) bool
	DiscoverModels(context.Context, string) (pa.ConfigurationCatalog, error)
	BotWorkMetrics(http.ResponseWriter, *http.Request)
	RegisterToolRefusalObserver(func(string, string, string, string)) func()
}

func paWriteHTTPFailure(w http.ResponseWriter, err error) {
	pahttp.WriteFailure(w, err, httptransport.MarkRefusal)
}
