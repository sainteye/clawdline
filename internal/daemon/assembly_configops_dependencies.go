package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"runtime"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/devices"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/daemon/cloudwiring"
	"github.com/sainteye/clawdline/internal/daemon/configops"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type configCloudAssembly struct {
	host         daemonHost
	ext          *featureBindings
	sessions     *sessionAssembly
	lifecycle    *sessionLifecycleAssembly
	work         *workAssembly
	orchestrator *orchestratorAssembly
	projects     *projectsAssembly
	integrations *integrationsAssembly
}

// audit records one event in whichever of the two records it belongs to
// (devices.SecurityEvent, design-decisions D25): the security audit, which is
// the file the device routes write, or the operational journal, which is the
// store's `events`. An event on neither list is kept in the security audit,
// where nothing is deleted. A record that could not be written is not a reason
// to fail the request that already happened; each writer counts its own
// failures.
func (a *configCloudAssembly) audit(event string, fields map[string]string) {
	if devices.JournalEvent(event) {
		payload, err := json.Marshal(fields)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err = a.host.storeHandle().Append(ctx, ledger.Event{Kind: event, Subject: fields["schedule"], Payload: payload})
		}
		if err != nil {
			log.Printf("journal: could not record %s: %v", event, err)
		}
		return
	}
	a.host.httpServer().AuditSecurity(event, fields)
}

// discoverModels runs the existing ACP configuration probe without a Bot: in
// the model-catalog identity's own empty personal workspace, with the
// person's own login. A Host that is not running or not enabled means no
// agent tier, never a Bots setup started by a model read.
func (a *configCloudAssembly) discoverModels(ctx context.Context, agent string) (pa.ConfigurationCatalog, error) {
	if a.ext != nil && a.ext.projectAssistants != nil {
		return a.ext.projectAssistants.DiscoverModels(ctx, agent)
	}
	return pa.ConfigurationCatalog{}, &pa.Failure{Code: pa.Disabled, Field: "model_catalog_bots"}
}

// botPushMachine names the machine ID the console's Bots roster reports for
// this daemon: the Bot source identity (local or persisted Cloud identity),
// falling back to the live execution machine only when no Bot identity exists.
func (a *configCloudAssembly) botPushMachine() string {
	if a.ext != nil && a.ext.projectAssistants != nil {
		if identity, err := a.ext.projectAssistants.Identity(); err == nil && identity.MachineID != "" {
			return identity.MachineID
		}
	}
	return a.lifecycle.executionMachine()
}

// cloudPushClient returns the optional push capability of the registered Cloud link.
func (a *configCloudAssembly) cloudPushClient() (adaptercloud.PushClient, bool) {
	held, _ := httptransport.RegisteredCloudLine(a.host.config().Dir)
	return cloudwiring.PushClientFor(held)
}

// sessionGenerationForPush resolves the same row and generation the console displays.
func (a *configCloudAssembly) sessionGenerationForPush(ctx context.Context, id string) (string, bool) {
	for _, row := range a.sessions.payload(ctx).Sessions {
		if row.ID == id {
			return row.ExecutionGeneration, true
		}
	}
	return "", false
}

func (a *configCloudAssembly) pushSend(ctx context.Context, title, body, sessionID, tag, icon string) (adapterpush.Delivery, error) {
	if a.ext != nil && a.ext.configOps.PushSend != nil {
		return a.ext.configOps.PushSend(ctx, title, body, sessionID, tag, icon)
	}
	return adapterpush.Delivery{}, errors.New("push service unavailable")
}

func (a *configCloudAssembly) notificationEnabled(key string) bool {
	return a.ext != nil && a.ext.configOps.NotificationEnabled != nil && a.ext.configOps.NotificationEnabled(key)
}

func (a *configCloudAssembly) readModelCatalog(agent string) (mc.Catalog, error) {
	if a.ext != nil && a.ext.configOps.ReadModelCatalog != nil {
		return a.ext.configOps.ReadModelCatalog(agent)
	}
	return mc.Catalog{}, errors.New("model catalog unavailable")
}

func (a *configCloudAssembly) modelOffered(agent, model string) (bool, []string) {
	if a.ext != nil && a.ext.configOps.ModelOffered != nil {
		return a.ext.configOps.ModelOffered(agent, model)
	}
	return true, nil
}

func configOpsReading(read func() capacity.Reading) func() capacity.Reading {
	if read != nil {
		return read
	}
	return func() capacity.Reading { return capacity.Unmeasured("configuration service unavailable") }
}

// productLanguage is independent of the agent and voice language settings.
// An absent or unreadable setting uses the English source catalog.
func (a *configCloudAssembly) productLanguage() string {
	return daemonports.ProductLanguage(a.host.config().Dir)
}

// agentNotifyEnabled is the person's `orchestrator_agent_notify` switch, read
// at every use so turning it off needs no restart. Session waiting has its
// own preference; absent or unreadable is on for agent-authored pushes.
func (a *configCloudAssembly) agentNotifyEnabled() bool {
	values, err := nextconfig.Open(a.host.config().Dir).Read()
	if err != nil {
		return true
	}
	on, ok := values.Bool("orchestrator_agent_notify")
	return !ok || on
}

func (a *configCloudAssembly) runtime(squadCatalog func(context.Context) (squad.Catalog, error)) configops.Runtime {
	return configops.Runtime{
		Store:              a.host.storeHandle(),
		FindSession:        a.sessions.find,
		FindSessionForRead: a.sessions.findForRead,
		LiveSession:        a.orchestrator.liveSession,
		AdmitPinnedTarget:  a.lifecycle.admitPinnedTarget,
		SessionGeneration:  a.sessionGenerationForPush,
		ExecutionMachine:   a.lifecycle.executionMachine,
		BotPushMachine:     a.botPushMachine,
		CloudPushClient:    a.cloudPushClient,
		Audit:              a.audit,
		DiscoverModels:     a.discoverModels,
		SquadCatalog:       squadCatalog,
		CheckPlatformSettings: func(ctx context.Context, changes map[string]any) error {
			return platformSettingRefusal(a.desktopCapabilities(ctx), runtime.GOOS, changes)
		},
		SetMachineSettings:      a.integrations.setProjectAssistantSettings,
		ReloadPromptSuggestions: a.lifecycle.reloadPromptSuggestions,
		UpdateTailscale:         func(values nextconfig.Values) { daemonports.UpdateTailscale(a.host.httpServer(), values) },
		ClearWarmShells: func(ctx context.Context) {
			a.sessions.warmShells().Clear(ctx, daemonports.NewSessionLauncher().TmuxBinary(ctx))
		},
	}
}
