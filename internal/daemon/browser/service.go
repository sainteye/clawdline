// Package browser serves the daemon's browser control routes.
package browser

import (
	"context"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// BrokerPort is the narrow Session lookup and notification surface browser routes use.
type BrokerPort interface {
	LiveSession(ctx context.Context, conversationID string) (session.Session, error)
	MachineNotify(ctx context.Context, title, body, sessionID string) (orchestrator.NotifyResult, error)
	MachineNotifyBot(ctx context.Context, title, body, botID, conversationID string) (orchestrator.NotifyResult, error)
}

// Runtime supplies the Session and Bot authorities used by browser requests.
type Runtime struct {
	BotChoiceOwners func(context.Context, []string) (map[string]projectassistanthost.BrowserOwnerBot, error)
	ReadSessions    func(context.Context) session.Inventory
	Store           *store.Store
	Broker          BrokerPort
	BotTarget       func(context.Context, string, string, bool) (projectassistanthost.BrowserTarget, error)
	OwnerBot        func(context.Context, string) (projectassistanthost.BrowserOwnerBot, bool, error)
}

// Service owns the browser profiles and their HTTP handlers.
type Service struct {
	botChoiceOwners func(context.Context, []string) (map[string]projectassistanthost.BrowserOwnerBot, error)
	readSessions    func(context.Context) session.Inventory
	store           *store.Store
	cfg             config.Config
	settings        *nextconfig.File
	broker          BrokerPort
	botTarget       func(context.Context, string, string, bool) (projectassistanthost.BrowserTarget, error)
	ownerBot        func(context.Context, string) (projectassistanthost.BrowserOwnerBot, bool, error)

	browserMu       sync.Mutex
	browserProfiles *browserbridge.Profiles
	// The extension version for which test Chrome was last relaunched.
	browserRelaunched string
}

var _ httptransport.RouteModule = (*Service)(nil)
var _ daemonports.BrowserService = (*Service)(nil)

// New constructs a browser service for the daemon state directory.
func New(cfg config.Config) *Service {
	return &Service{cfg: cfg, settings: daemonports.SettingsFile(cfg.Dir)}
}

// BindRuntime attaches live authorities before the daemon serves requests.
func (s *Service) BindRuntime(runtime Runtime) {
	s.broker = runtime.Broker
	s.readSessions = runtime.ReadSessions
	s.botChoiceOwners = runtime.BotChoiceOwners
	s.store = runtime.Store
	s.botTarget = runtime.BotTarget
	s.ownerBot = runtime.OwnerBot
}

// StaticRoutes supplies the browser route inventory for contract generation.
func StaticRoutes() []httptransport.Route {
	var s *Service
	specs := s.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}
