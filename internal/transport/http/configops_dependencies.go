package http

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
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// audit records one event in whichever of the two records it belongs to
// (devices.SecurityEvent, design-decisions D25): the security audit, which is
// the file the device routes write, or the operational journal, which is the
// store's `events`. An event on neither list is kept in the security audit,
// where nothing is deleted. A record that could not be written is not a reason
// to fail the request that already happened; each writer counts its own
// failures.
func (s *Server) audit(event string, fields map[string]string) {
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
	if g := s.gate(); g != nil && g.files != nil {
		g.files.Audit(event, fields)
	}
}

// DiscoverModels runs the existing ACP configuration probe without a Bot: in
// the model-catalog identity's own empty personal workspace, with the
// person's own login. A Host that is not running or not enabled means no
// agent tier, never a Bots setup started by a model read.
func (s *Server) DiscoverModels(ctx context.Context, agent string) (pa.ConfigurationCatalog, error) {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.DiscoverModels(ctx, agent)
	}
	return pa.ConfigurationCatalog{}, &pa.Failure{Code: pa.Disabled, Field: "model_catalog_bots"}
}

// BotPushMachine names the machine ID the console's Bots roster reports for
// this daemon: the Bot source identity (local or persisted Cloud identity),
// falling back to the live execution machine only when no Bot identity exists.
func (s *Server) BotPushMachine() string {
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
func (s *Server) CloudPushClient() (adaptercloud.PushClient, bool) {
	held, _ := cloudLines.Load(s.cfg.Dir)
	if line, ok := held.(cloudPushLine); ok {
		return line.PushClient()
	}
	return adaptercloud.PushClient{}, false
}

// SessionGenerationForPush resolves the same row and generation the console displays.
func (s *Server) SessionGenerationForPush(ctx context.Context, id string) (string, bool) {
	for _, row := range s.sessionsPayload(ctx).Sessions {
		if row.ID == id {
			return row.ExecutionGeneration, true
		}
	}
	return "", false
}

// LiveRootSession resolves only root Sessions for the one-time secret receiver.
func (s *Server) LiveRootSession(ctx context.Context, conversation string) (session.Session, error) {
	if s.broker == nil {
		return session.Session{}, errors.New("session registry unavailable")
	}
	return s.broker.LiveRootSession(ctx, conversation)
}

// AdmitPinnedTarget applies the shared execution fence to a module request.
func (s *Server) AdmitPinnedTarget(w http.ResponseWriter, r *http.Request, id string) bool {
	return s.admitPinnedTarget(w, r, id)
}

// ExecutionMachine identifies the daemon executing a Session action.
func (s *Server) ExecutionMachine() string { return s.executionMachine() }

// Audit records an event under the daemon's security or journal policy.
func (s *Server) Audit(event string, fields map[string]string) { s.audit(event, fields) }

// CheckPlatformSettings refuses changes that require unavailable desktop features.
func (s *Server) CheckPlatformSettings(ctx context.Context, changes map[string]any) error {
	if refusal := platformSettingRefusal(s.desktopCapabilitiesFor(ctx), runtime.GOOS, changes); refusal != nil {
		return errors.New(refusal.message)
	}
	return nil
}

// SetMachineSettings saves machine settings through the Bot and browser services.
func (s *Server) SetMachineSettings(ctx context.Context, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	return s.setProjectAssistantSettings(ctx, f, changes)
}

// ReloadPromptSuggestions applies the saved suggestion switch to live Sessions.
func (s *Server) ReloadPromptSuggestions() { s.reloadPromptSuggestions() }

// UpdateTailscale applies the saved settings to the gate's Tailscale admission.
func (s *Server) UpdateTailscale(v nextconfig.Values) { s.gate().setTailscale(v) }

// ClearWarmShells closes the spare shells held for new Sessions.
func (s *Server) ClearWarmShells(ctx context.Context) {
	s.warmShells().Clear(ctx, newLauncher().TmuxBinary(ctx))
}

// ReservedStateDirs names the legacy paths a writable state store must reject.
func ReservedStateDirs() []string { return swiftDirs() }

// PushSend sends a daemon notification through the registered configuration module.
func (s *Server) PushSend(ctx context.Context, title, body, sessionID, tag, icon string) (adapterpush.Delivery, error) {
	if send := s.configOpsHooks().PushSend; send != nil {
		return send(ctx, title, body, sessionID, tag, icon)
	}
	return adapterpush.Delivery{}, errors.New("push service unavailable")
}

func (s *Server) notificationEnabled(key string) bool {
	enabled := s.configOpsHooks().NotificationEnabled
	return enabled != nil && enabled(key)
}

func (s *Server) readModelCatalog(agent string) (mc.Catalog, error) {
	if read := s.configOpsHooks().ReadModelCatalog; read != nil {
		return read(agent)
	}
	return mc.Catalog{}, errors.New("model catalog unavailable")
}

func (s *Server) modelOffered(agent, model string) (bool, []string) {
	if offered := s.configOpsHooks().ModelOffered; offered != nil {
		return offered(agent, model)
	}
	return true, nil
}

func (s *Server) modelCatalogUsage() (int, int64, int) {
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
func (s *Server) productLanguage() string { return ProductLanguage(s.cfg.Dir) }

// ProductLanguage returns the language for daemon-authored copy.
func ProductLanguage(dir string) string {
	values, err := nextconfig.Open(dir).Read()
	if err != nil {
		return "en"
	}
	language, _ := values.String("product_language")
	return productcopy.Resolve(language)
}

// agentNotifyEnabled is the person's `orchestrator_agent_notify` switch, read
// at every use so turning it off needs no restart. Session waiting has its
// own preference; absent or unreadable is on for agent-authored pushes.
func (s *Server) agentNotifyEnabled() bool {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err != nil {
		return true
	}
	on, ok := values.Bool("orchestrator_agent_notify")
	return !ok || on
}

// WriteSquadFailure maps catalog and settings errors to their shared HTTP response.
func WriteSquadFailure(w http.ResponseWriter, err error, read bool) {
	var conflict store.SquadVersionConflict
	switch {
	case errors.As(err, &conflict):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(contract.SquadRefusal{
			Error: "version_conflict", Detail: "The settings changed; reload the current version.",
			CurrentVersion: conflict.Current})
	case errors.Is(err, store.ErrSquadReceiptConflict):
		writeRefusal(w, http.StatusConflict, "idempotency_conflict", "That retry key already names a different write.")
	case errors.Is(err, store.ErrSquadVersionContent):
		writeRefusal(w, http.StatusConflict, "definition_version_conflict", "That immutable version already has different content.")
	case errors.Is(err, store.ErrSquadCapacityFull):
		writeRefusal(w, http.StatusInsufficientStorage, "capacity_full", "The squad store is full.")
	case errors.Is(err, store.ErrBusy):
		writeRefusal(w, http.StatusTooManyRequests, "busy", "Another writer held the store; retry.")
	case read:
		writeRefusal(w, http.StatusInternalServerError, "store_unreadable", "The squad store could not be read.")
	default:
		writeRefusal(w, http.StatusInternalServerError, "write_failed", "The squad change could not be saved.")
	}
}
