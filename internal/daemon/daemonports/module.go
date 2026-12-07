package daemonports

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/process"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/computer"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

// ComputerService connects the computer feature to in-process Bot callers.
type ComputerService interface {
	Bridge() *computerbridge.Bridge
	Driver() computer.Driver
	SetBotLiveness(check func(computer.Actor) bool)
	PersonOperates(r *http.Request) bool
	Close() error
}

// BrowserService connects browser profiles to Bot actions, settings and Session cleanup.
type BrowserService interface {
	Profiles() *browserbridge.Profiles
	Policy() (nextconfig.BrowserPolicy, error)
	SetSettings(*nextconfig.File, map[string]any) (nextconfig.Values, error)
	ForgetClosedSession(string)
}

// ConfigOpsHooks connects the extracted configuration module to shared
// Session routes, background workers and diagnostic readings.
type ConfigOpsHooks struct {
	PushSend                 func(context.Context, string, string, string, string, string) (adapterpush.Delivery, error)
	NotificationEnabled      func(string) bool
	ReadModelCatalog         func(string) (mc.Catalog, error)
	ModelOffered             func(string, string) (bool, []string)
	ModelCatalogUsage        func() (int, int64, int)
	SubmitSecretHandoff      func(http.ResponseWriter, *http.Request, string, string, string)
	ClaimSecretHandoff       func(http.ResponseWriter, *http.Request, string)
	SecretPending            func(string, string) bool
	SecretUsage              func() (int64, int64)
	SessionSkills            func(http.ResponseWriter, *http.Request, string)
	SkillsReading            func() capacity.Reading
	PushReading              func() capacity.Reading
	NotificationRulesReading func() capacity.Reading
}

// AntigravityService connects the managed bridge and protocol-owned Sessions
// to the shared inventory, project routes and dispatch paths.
type AntigravityService interface {
	Start(context.Context)
	Close() error
	BindTerminals(*process.PS, *transcript.Host, []ports.TerminalHost)
	Terminal() ports.TerminalHost
	Bindings() ports.AntigravityBindings
	CheckActionPolicy(context.Context, ports.AntigravityBinding) error
	AvailableAssistants() []contract.StartAssistant
	OwnedHost(session.Assistant) *antigravitysession.Host
	OwnedHosts() []*antigravitysession.Host
	OwnedModel(app.Starter, string, string) string
	OwnedStartRefusal(string, error) app.StartRefusal
	OpenOwnedAssistant(context.Context, app.Starter, projects.Place, string, string, []string, string) (session.Session, error)
	OwnedHistory(context.Context, projects.Place, string, string, int) (contract.PastSessionList, error)
	ResumeOwnedAssistant(context.Context, projects.Place, string, string, string) (contract.PlaceResumed, error)
	OpenOwnedChild(context.Context, orchestrator.Record, string, string, squadfiles.Files, workflowlaunch.Prepared) (orchestrator.OwnedChild, error)
	StopOwnedChild(context.Context, string, string, string) error
	ProjectConsent(http.ResponseWriter, *http.Request, string, func([]byte) (string, string, string), func(http.ResponseWriter, int, string, string)) (contract.AntigravityConsentStatus, bool)
	RenewGrokSignIn(context.Context) error
}

// SessionFeaturesHooks connects the feature module to shared Session actions,
// list projections and lifecycle events.
type SessionFeaturesHooks struct {
	SessionTail             func(session.Session) (transcript.Page, error)
	NamingAssistant         func(session.Session) (string, error)
	TitleRoute              func(context.Context, http.ResponseWriter, *http.Request, string, string)
	MachineTitleRoute       func(http.ResponseWriter, *http.Request, string)
	AutomaticTitle          func(context.Context, session.Session)
	NameHandoff             func(orchestrator.Handoff)
	WithOwnTitles           func(ownrecords.Snapshot, time.Time) ownrecords.Snapshot
	DisplayLabel            func(context.Context, session.Session) string
	PublishedLabel          func(session.Session) string
	RecapsOn                func() bool
	RecapFor                func(session.Session) *contract.SessionRecap
	PromptSuggestion        func(session.Session, string, time.Time) *contract.PromptSuggestion
	ReloadPromptSuggestions func()
	WaitTargets             func(context.Context, []*ownrecords.Task, map[string]string, map[string]HeavySlotPlace) ([]contract.SessionWaitTarget, int64)
	Rotation                func(context.Context, session.Session) *contract.SessionRotation
	RunIntent               func(func()) bool
	StartWaiting            func(context.Context)
	CapacityMeasures        func() map[string]func() capacity.Reading
}

var ErrSquadLaunchProject = errors.New("unknown_project")

var ErrSquadLaunchDefinition = errors.New("unknown_definition")

// SquadRuntime provides squad operations shared by Session and work routes.
type SquadRuntime interface {
	Catalog(context.Context) (squad.Catalog, error)
	AutoDispatchEnabled(context.Context) (bool, error)
	ResolveLaunch(context.Context, string, string) (squad.LaunchSnapshot, error)
	ResolveSnapshot(context.Context, string, string) (json.RawMessage, error)
	SessionRole(context.Context, session.Session) string
	RequireWorkActor(http.ResponseWriter, *http.Request, string) bool
}
