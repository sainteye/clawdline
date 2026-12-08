package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"runtime"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/devices"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/daemon/configops"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// audit records one event in whichever of the two records it belongs to
// (devices.SecurityEvent, design-decisions D25): the security audit, which is
// the file the device routes write, or the operational journal, which is the
// store's `events`. An event on neither list is kept in the security audit,
// where nothing is deleted. A record that could not be written is not a reason
// to fail the request that already happened; each writer counts its own
// failures.
func audit(s *Server, event string, fields map[string]string) {
	if devices.JournalEvent(event) {
		payload, err := json.Marshal(fields)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err = s.store.Append(ctx, store.Event{Kind: event, Subject: fields["schedule"], Payload: payload})
		}
		if err != nil {
			log.Printf("journal: could not record %s: %v", event, err)
		}
		return
	}
	s.AuditSecurity(event, fields)
}

// DiscoverModels runs the existing ACP configuration probe without a Bot: in
// the model-catalog identity's own empty personal workspace, with the
// person's own login. A Host that is not running or not enabled means no
// agent tier, never a Bots setup started by a model read.
func DiscoverModels(s *Server, ctx context.Context, agent string) (pa.ConfigurationCatalog, error) {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.DiscoverModels(ctx, agent)
	}
	return pa.ConfigurationCatalog{}, &pa.Failure{Code: pa.Disabled, Field: "model_catalog_bots"}
}

// BotPushMachine names the machine ID the console's Bots roster reports for
// this daemon: the Bot source identity (local or persisted Cloud identity),
// falling back to the live execution machine only when no Bot identity exists.
func BotPushMachine(s *Server) string {
	if bots := projectAssistantRuntime(s); bots != nil {
		if identity, err := bots.Identity(); err == nil && identity.MachineID != "" {
			return identity.MachineID
		}
	}
	return executionMachine(s)
}

// cloudPushLine is the half of a Cloud link that forwards pushes. It is its
// own interface, beside CloudLine, so a test line that answers only a status
// still registers.
type cloudPushLine interface {
	PushClient() (adaptercloud.PushClient, bool)
}

// CloudPushClient returns the optional push capability of the registered Cloud link.
func CloudPushClient(s *Server) (adaptercloud.PushClient, bool) {
	held, _ := httptransport.RegisteredCloudLine(s.cfg.Dir)
	if line, ok := held.(cloudPushLine); ok {
		return line.PushClient()
	}
	return adaptercloud.PushClient{}, false
}

// SessionGenerationForPush resolves the same row and generation the console displays.
func SessionGenerationForPush(s *Server, ctx context.Context, id string) (string, bool) {
	for _, row := range sessionsPayload(s, ctx).Sessions {
		if row.ID == id {
			return row.ExecutionGeneration, true
		}
	}
	return "", false
}

// LiveRootSession resolves only root Sessions for the one-time secret receiver.
func LiveRootSession(s *Server, ctx context.Context, conversation string) (session.Session, error) {
	if s.broker == nil {
		return session.Session{}, errors.New("session registry unavailable")
	}
	return s.broker.LiveRootSession(ctx, conversation)
}

// AdmitPinnedTarget applies the shared execution fence to a module request.
func AdmitPinnedTarget(s *Server, w http.ResponseWriter, r *http.Request, id string) bool {
	return admitPinnedTarget(s, w, r, id)
}

// ExecutionMachine identifies the daemon executing a Session action.
func ExecutionMachine(s *Server) string { return executionMachine(s) }

// Audit records an event under the daemon's security or journal policy.
func Audit(s *Server, event string, fields map[string]string) {
	audit(s, event, fields)
}

// CheckPlatformSettings refuses changes that require unavailable desktop features.
func CheckPlatformSettings(s *Server, ctx context.Context, changes map[string]any) error {
	return platformSettingRefusal(desktopCapabilitiesFor(s, ctx), runtime.GOOS, changes)
}

// SetMachineSettings saves machine settings through the Bot and browser services.
func SetMachineSettings(s *Server, ctx context.Context, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	return setProjectAssistantSettings(s, ctx, f, changes)
}

// ReloadPromptSuggestions applies the saved suggestion switch to live Sessions.
func ReloadPromptSuggestions(s *Server) { reloadPromptSuggestions(s) }

// ClearWarmShells closes the spare shells held for new Sessions.
func ClearWarmShells(s *Server, ctx context.Context) {
	warmShells(s).Clear(ctx, daemonports.NewSessionLauncher().TmuxBinary(ctx))
}

// PushSend sends a daemon notification through the registered configuration module.
func PushSend(s *Server, ctx context.Context, title, body, sessionID, tag, icon string) (adapterpush.Delivery, error) {
	if send := configOpsHooks(s).PushSend; send != nil {
		return send(ctx, title, body, sessionID, tag, icon)
	}
	return adapterpush.Delivery{}, errors.New("push service unavailable")
}

func notificationEnabled(s *Server, key string) bool {
	enabled := configOpsHooks(s).NotificationEnabled
	return enabled != nil && enabled(key)
}

func readModelCatalog(s *Server, agent string) (mc.Catalog, error) {
	if read := configOpsHooks(s).ReadModelCatalog; read != nil {
		return read(agent)
	}
	return mc.Catalog{}, errors.New("model catalog unavailable")
}

func modelOffered(s *Server, agent, model string) (bool, []string) {
	if offered := configOpsHooks(s).ModelOffered; offered != nil {
		return offered(agent, model)
	}
	return true, nil
}

func modelCatalogUsage(s *Server) (int, int64, int) {
	if usage := configOpsHooks(s).ModelCatalogUsage; usage != nil {
		return usage()
	}
	return 0, 0, 0
}

func configOpsReading(read func() capacity.Reading) func() capacity.Reading {
	if read != nil {
		return read
	}
	return func() capacity.Reading { return capacity.Unmeasured("configuration service unavailable") }
}

// productLanguage is independent of the agent and voice language settings.
// An absent or unreadable setting uses the English source catalog.
func productLanguage(s *Server) string {
	return daemonports.ProductLanguage(s.cfg.Dir)
}

// agentNotifyEnabled is the person's `orchestrator_agent_notify` switch, read
// at every use so turning it off needs no restart. Session waiting has its
// own preference; absent or unreadable is on for agent-authored pushes.
func agentNotifyEnabled(s *Server) bool {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err != nil {
		return true
	}
	on, ok := values.Bool("orchestrator_agent_notify")
	return !ok || on
}

func configOpsRuntime(srv *Server, squadCatalog func(context.Context) (squad.Catalog, error)) configops.Runtime {
	return configops.Runtime{
		Store: Store(srv),
		FindSession: func(ctx context.Context, id string) (session.Session, error) {
			return FindSession(srv, ctx, id)
		},
		FindSessionForRead: func(ctx context.Context, id string) (session.Session, error) {
			return FindSessionForRead(srv, ctx, id)
		},
		LiveRootSession: func(ctx context.Context, conversation string) (session.Session, error) {
			return LiveRootSession(srv, ctx, conversation)
		},
		AdmitPinnedTarget: func(w http.ResponseWriter, r *http.Request, id string) bool {
			return AdmitPinnedTarget(srv, w, r, id)
		},
		SessionGeneration: func(ctx context.Context, id string) (string, bool) {
			return SessionGenerationForPush(srv, ctx, id)
		},
		ExecutionMachine: func() string {
			return ExecutionMachine(srv)
		},
		BotPushMachine: func() string {
			return BotPushMachine(srv)
		},
		CloudPushClient: func() (adaptercloud.PushClient, bool) {
			return CloudPushClient(srv)
		},
		Audit: func(event string, fields map[string]string) {
			Audit(srv, event, fields)
		},
		DiscoverModels: func(ctx context.Context, agent string) (pa.ConfigurationCatalog, error) {
			return DiscoverModels(srv, ctx, agent)
		},
		SquadCatalog: squadCatalog,
		CheckPlatformSettings: func(ctx context.Context, changes map[string]any) error {
			return CheckPlatformSettings(srv, ctx, changes)
		},
		SetMachineSettings: func(ctx context.Context, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
			return SetMachineSettings(srv, ctx, f, changes)
		},
		ReloadPromptSuggestions: func() {
			ReloadPromptSuggestions(srv)
		},
		UpdateTailscale: func(values nextconfig.Values) { daemonports.UpdateTailscale(srv.Server, values) },
		ClearWarmShells: func(ctx context.Context) {
			ClearWarmShells(srv, ctx)
		},
	}
}
