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
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// audit records one event in whichever of the two records it belongs to
// (devices.SecurityEvent, design-decisions D25): the security audit, which is
// the file the device routes write, or the operational journal, which is the
// store's `events`. An event on neither list is kept in the security audit,
// where nothing is deleted. A record that could not be written is not a reason
// to fail the request that already happened; each writer counts its own
// failures.
func (part *machineAssembly) audit(event string, fields map[string]string) {
	s := part.server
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
func (part *machineAssembly) DiscoverModels(ctx context.Context, agent string) (pa.ConfigurationCatalog, error) {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.DiscoverModels(ctx, agent)
	}
	return pa.ConfigurationCatalog{}, &pa.Failure{Code: pa.Disabled, Field: "model_catalog_bots"}
}

// BotPushMachine names the machine ID the console's Bots roster reports for
// this daemon: the Bot source identity (local or persisted Cloud identity),
// falling back to the live execution machine only when no Bot identity exists.
func (part *machineAssembly) BotPushMachine() string {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		if identity, err := bots.Identity(); err == nil && identity.MachineID != "" {
			return identity.MachineID
		}
	}
	return s.executionMachine()
}

// cloudPushLine is the half of a Cloud link that forwards pushes. It is its
// own interface, beside CloudLine, so a test line that answers only a status
// still registers.
type cloudPushLine interface {
	PushClient() (adaptercloud.PushClient, bool)
}

// CloudPushClient returns the optional push capability of the registered Cloud link.
func (part *machineAssembly) CloudPushClient() (adaptercloud.PushClient, bool) {
	s := part.server
	held, _ := httptransport.RegisteredCloudLine(s.cfg.Dir)
	if line, ok := held.(cloudPushLine); ok {
		return line.PushClient()
	}
	return adaptercloud.PushClient{}, false
}

// SessionGenerationForPush resolves the same row and generation the console displays.
func (part *machineAssembly) SessionGenerationForPush(ctx context.Context, id string) (string, bool) {
	s := part.server
	for _, row := range s.sessionsPayload(ctx).Sessions {
		if row.ID == id {
			return row.ExecutionGeneration, true
		}
	}
	return "", false
}

// LiveRootSession resolves only root Sessions for the one-time secret receiver.
func (part *machineAssembly) LiveRootSession(ctx context.Context, conversation string) (session.Session, error) {
	s := part.server
	if s.broker == nil {
		return session.Session{}, errors.New("session registry unavailable")
	}
	return s.broker.LiveRootSession(ctx, conversation)
}

// AdmitPinnedTarget applies the shared execution fence to a module request.
func (part *machineAssembly) AdmitPinnedTarget(w http.ResponseWriter, r *http.Request, id string) bool {
	s := part.server
	return s.admitPinnedTarget(w, r, id)
}

// ExecutionMachine identifies the daemon executing a Session action.
func (part *machineAssembly) ExecutionMachine() string { s := part.server; return s.executionMachine() }

// Audit records an event under the daemon's security or journal policy.
func (part *machineAssembly) Audit(event string, fields map[string]string) {
	s := part.server
	s.audit(event, fields)
}

// CheckPlatformSettings refuses changes that require unavailable desktop features.
func (part *machineAssembly) CheckPlatformSettings(ctx context.Context, changes map[string]any) error {
	s := part.server
	return platformSettingRefusal(s.desktopCapabilitiesFor(ctx), runtime.GOOS, changes)
}

// SetMachineSettings saves machine settings through the Bot and browser services.
func (part *machineAssembly) SetMachineSettings(ctx context.Context, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	s := part.server
	return s.setProjectAssistantSettings(ctx, f, changes)
}

// ReloadPromptSuggestions applies the saved suggestion switch to live Sessions.
func (part *machineAssembly) ReloadPromptSuggestions() { s := part.server; s.reloadPromptSuggestions() }

// ClearWarmShells closes the spare shells held for new Sessions.
func (part *machineAssembly) ClearWarmShells(ctx context.Context) {
	s := part.server
	s.warmShells().Clear(ctx, daemonports.NewSessionLauncher().TmuxBinary(ctx))
}

// PushSend sends a daemon notification through the registered configuration module.
func (part *machineAssembly) PushSend(ctx context.Context, title, body, sessionID, tag, icon string) (adapterpush.Delivery, error) {
	s := part.server
	if send := s.configOpsHooks().PushSend; send != nil {
		return send(ctx, title, body, sessionID, tag, icon)
	}
	return adapterpush.Delivery{}, errors.New("push service unavailable")
}

func (part *machineAssembly) notificationEnabled(key string) bool {
	s := part.server
	enabled := s.configOpsHooks().NotificationEnabled
	return enabled != nil && enabled(key)
}

func (part *machineAssembly) readModelCatalog(agent string) (mc.Catalog, error) {
	s := part.server
	if read := s.configOpsHooks().ReadModelCatalog; read != nil {
		return read(agent)
	}
	return mc.Catalog{}, errors.New("model catalog unavailable")
}

func (part *machineAssembly) modelOffered(agent, model string) (bool, []string) {
	s := part.server
	if offered := s.configOpsHooks().ModelOffered; offered != nil {
		return offered(agent, model)
	}
	return true, nil
}

func (part *machineAssembly) modelCatalogUsage() (int, int64, int) {
	s := part.server
	if usage := s.configOpsHooks().ModelCatalogUsage; usage != nil {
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
func (part *machineAssembly) productLanguage() string {
	s := part.server
	return daemonports.ProductLanguage(s.cfg.Dir)
}

// agentNotifyEnabled is the person's `orchestrator_agent_notify` switch, read
// at every use so turning it off needs no restart. Session waiting has its
// own preference; absent or unreadable is on for agent-authored pushes.
func (part *machineAssembly) agentNotifyEnabled() bool {
	s := part.server
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err != nil {
		return true
	}
	on, ok := values.Bool("orchestrator_agent_notify")
	return !ok || on
}
