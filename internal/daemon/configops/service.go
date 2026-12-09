// Package configops owns machine configuration, notification delivery, and
// the catalogs and handoffs used by Sessions.
package configops

import (
	"context"
	"net/http"
	"sync"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/modelcatalog"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// settingsRequestBodyLimit bounds one settings write, as the transport's own
// body guard does.
const settingsRequestBodyLimit = capacity.DefaultModelsBodyBytes

// Options supplies the state directory and the assistant skill adapters.
type Options struct {
	StateDir       string
	SkillMenu      daemonports.SkillMenuPort
	SkillInstaller daemonports.SkillInstallPort
}

// Runtime provides the shared state and live daemon operations used by these routes.
type Runtime struct {
	Store              *store.Store
	FindSession        func(context.Context, string) (session.Session, error)
	FindSessionForRead func(context.Context, string) (session.Session, error)
	LiveSession        func(context.Context, string) (session.Session, error)
	ResolveBotSecret   func(context.Context, string, string) (string, func(context.Context) error, int, string, string)
	AdmitPinnedTarget  func(http.ResponseWriter, *http.Request, string) bool
	SessionGeneration  func(context.Context, string) (string, bool)
	ExecutionMachine   func() string
	BotPushMachine     func() string
	CloudPushClient    func() (adaptercloud.PushClient, bool)
	Audit              func(string, map[string]string)
	DiscoverModels     func(context.Context, string) (pa.ConfigurationCatalog, error)
	SquadCatalog       func(context.Context) (squad.Catalog, error)

	CheckPlatformSettings   func(context.Context, map[string]any) error
	SetMachineSettings      func(context.Context, *nextconfig.File, map[string]any) (nextconfig.Values, error)
	ReloadPromptSuggestions func()
	UpdateTailscale         func(nextconfig.Values)
	ClearWarmShells         func(context.Context)
}

// Service owns the configuration HTTP routes.
type Service struct {
	stateDir string
	runtime  Runtime

	modelCatalogOnce    sync.Once
	modelCatalogService *modelcatalog.Service
	modelCatalogNative  func(string) []mc.Model
	modelCatalogProbe   func(context.Context, string) (pa.ConfigurationCatalog, error)
	secretHandoffs      *app.SecretHandoffs
	skillMenu           daemonports.SkillMenuPort
	skillInstaller      daemonports.SkillInstallPort
	skillMu             sync.Mutex
}

// New constructs a standalone configuration module.
func New(opts Options) *Service {
	if opts.SkillMenu != nil {
		opts.SkillMenu.SetLimit(httptransport.CapacityLimit(capacity.CacheSessionSkills))
	}
	return &Service{
		stateDir:       opts.StateDir,
		secretHandoffs: app.NewSecretHandoffs(),
		skillMenu:      opts.SkillMenu,
		skillInstaller: opts.SkillInstaller,
	}
}

// BindRuntime attaches the daemon's live operations before the router is served.
func (s *Service) BindRuntime(runtime Runtime) { s.runtime = runtime }

// Hooks supplies the operations used by routes and workers shared with the transport.
func (s *Service) Hooks() daemonports.ConfigOpsHooks {
	return daemonports.ConfigOpsHooks{
		PushSend:                 s.PushSend,
		NotificationEnabled:      s.NotificationEnabled,
		ReadModelCatalog:         s.ReadModelCatalog,
		ModelOffered:             s.ModelOffered,
		ModelCatalogUsage:        s.ModelCatalogUsage,
		SubmitSecretHandoff:      s.SubmitSecretHandoff,
		ClaimSecretHandoff:       s.ClaimSecretHandoff,
		SecretPending:            s.SecretPending,
		SecretUsage:              s.SecretUsage,
		SessionSkills:            s.SessionSkills,
		SkillsReading:            s.SkillsReading,
		PushReading:              s.PushReading,
		NotificationRulesReading: s.NotificationRulesReading,
	}
}

func (s *Service) settingsFile() *nextconfig.File {
	return daemonports.SettingsFile(s.stateDir)
}
