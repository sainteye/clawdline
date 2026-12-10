// Package projectassistanthost composes the removable Bot feature with the
// existing database, canonical Project registry and work broker.
package projectassistanthost

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	serverstore "github.com/sainteye/clawdline/internal/adapters/botdevserverstore"
	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	board "github.com/sainteye/clawdline/internal/app"
	servers "github.com/sainteye/clawdline/internal/app/botdevserver"
	network "github.com/sainteye/clawdline/internal/app/botnetwork"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/app/projectassistant/teampolicy"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type DispatchPolicy struct {
	Allowed        bool
	AllowedClaims  []string
	AnyProjectFile bool
	Assistant      string
	// Shared and Agents feed dispatch rule resolution. Empty rules keep
	// Assistant for every dispatch.
	Shared pa.SharedSettings
	Agents []pa.DispatchAgentOption
}

// LeadOptions groups source-owned lead Bot setup, quota, dreaming, and shared
// memory/management callbacks.
type LeadOptions struct {
	DefaultAgent func(time.Time) pa.Agent
	TimeZone     string
	// Dream runs a Bot memory dream's model call; nil leaves dreaming off.
	Dream              app.DreamPropose
	QuotaNear          func(pa.Bot, time.Time) bool
	SharedMemory       func(context.Context, pa.Bot) string
	ManageSharedMemory func(context.Context, app.SharedMemoryRequest) (app.SharedMemoryView, error)
	// ManageBots calls the same source Bot operations as the console, with an
	// execution-scoped Service supplied by the Host and no daemon credential.
	ManageBots func(context.Context, *app.Service, pa.BotKey, app.LeadBotRequest) (json.RawMessage, error)
}

// DevServerOptions groups composition hooks for Bot-managed dev servers.
type DevServerOptions struct {
	// Launch is an optional owned-process fixture; production uses the source launcher.
	Launch func(context.Context, servers.Spec, pa.ProjectResolution) (servers.Process, error)
	// Adopt is the matching optional fixture for adopting a running
	// process after a restart; production uses the source launcher's.
	Adopt func(context.Context, servers.Spec, servers.Mark) (servers.Process, error)
	// BootID is a trusted composition seam; production reads the OS boot identity.
	BootID func(context.Context) (string, error)
}

// NetOptions groups bot-network and cloud webhook composition dependencies.
type NetOptions struct {
	Assistants        *network.AssistantService
	Service           *network.Service
	Transport         func(context.Context, string) (network.Transport, error)
	Account           func(context.Context) (string, error)
	Capabilities      func(context.Context, string, string) pa.NetworkCapabilities
	RoutineWebhookURL func(ctx context.Context, id, key string, wait bool) string
}

// HostBrokerBots attaches the Bot host authority, bridge, and permission reader.
type HostBrokerBots interface {
	AttachBotPermission(fn func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error))
	CurrentAssistantAuthority() *botsvc.AssistantAuthority
	CurrentAssistantBridge() botsvc.AssistantBridge
	AttachAssistantHost(authority *botsvc.AssistantAuthority, bridge botsvc.AssistantBridge, discovery func(context.Context, work.DiscoveryHandoff) (string, error)) error
}

// BrokerPort scopes projectassistanthost to the exact broker surfaces it uses.
type BrokerPort struct {
	Work     *app.WorkBrokerPort
	Bots     HostBrokerBots
	Outbox   func() brokerstate.BrokerOutboxRepository
	HasStore func() bool
}

type Options struct {
	Discovery *board.DiscoveryService
	// A composing server can finish publishing its admission state before
	// recovery or routine work checks that authority.
	DeferBackgroundStart bool

	Lead          LeadOptions
	Servers       DevServerOptions
	Network       NetOptions
	NativeHistory app.NativeMaintenanceHistory
	Extensions    app.ExtensionInventory
	LoginProfiles func(context.Context) (app.LoginProfiles, error)
	ProjectMemory ProjectMemoryOptions
	Database      *sql.DB
	// Reader borrows Store's existing query-only pool. Host never closes it.
	Reader *sql.DB
	// ReadViews is an optional composition override for controlled port fixtures.
	ReadViews app.ReadViews
	// Rules lists and revokes the standing rules Claude Code keeps per Project.
	Rules             app.RuleStore
	ReadViewByteLimit int
	MachineID         string
	Projects          app.ProjectResolver
	Broker            *BrokerPort
	Clock             func() time.Time
	ID                func() string
	Limits            app.RuntimeLimits
	// Authority derives the current human principal from each request context.
	Authority func(context.Context, pa.BotKey, bool) (app.Authority, error)
	// Source reads independent current background policy, not HTTP credentials.
	// A read returns the complete status, including its current write ceiling.
	Source         func(context.Context, pa.BotKey, bool) (pa.SourceStatus, error)
	DispatchPolicy func(context.Context, pa.BotKey) (DispatchPolicy, error)
	Provider       func() (app.Provider, error)
	// NativeWork is composition-only. Unregister must remove its process-local
	// entry synchronously without IO or background work; Host owns its lifetime.
	NativeWork func(context.Context, app.OpenRequest, NativeWork) (func(), error)
	// Attachments reads the pictures sent with messages for their prompts.
	Attachments app.AttachmentReader
	Inputs      app.InputReader
	Outputs     featurestore.Outputs
	// Browser and Computer are optional; without one its tools answer disabled.
	Browser        *BrowserAccess
	Computer       *ComputerAccess
	SecretHandoffs app.SecretHandoffMemory
	// ProductLanguage resolves the language for Bot replies and chat notices.
	ProductLanguage func() string
}

type Host struct {
	serverRegistry *servers.Registry
	serverBoot     string
	// serverReconcileLogged is the last Reconcile failure written to the log,
	// so a failure that repeats every tick is logged once.
	serverReconcileLogged string
	profiles              app.LoginProfiles
	configurationSlots    chan struct{}
	routineStop           context.CancelFunc
	routineDone           chan struct{}
	o                     Options
	mu                    sync.Mutex
	transition            sync.Mutex
	enabled, closed       bool
	cleanupPending        bool
	permissionRecovery    bool
	store                 *featurestore.Store
	SecretHandoff         *app.SecretHandoffHandler
	service               *app.Service
	engine                *app.Engine
	groups                *app.GroupRooms
	rooms                 *app.RoomDriver
	team                  *app.TeamCoordinator
	authority             *botsvc.AssistantAuthority
	bridge                *app.BrokerWorkBridge
	brokerBridge          botsvc.AssistantBridge
	grants                dispatchGrants
	// agents are the Bots whose agent is running a turn, by native session id.
	agents agentCallers
}

// directUserTurn is a turn the person started by talking to this Bot, not a
// message from another Bot, a room, the Network or a routine.
func directUserTurn(t pa.Turn) bool {
	return t.ID != "" && t.Origin == pa.UserOrigin && t.Room == nil && t.Network == nil && t.RoutineRunID == ""
}

func failure(code pa.ErrorCode, field string) error { return &pa.Failure{Code: code, Field: field} }

// New migrates an already installed feature on the primary database before
// exposing its read service. A fresh default-off source still creates no
// feature tables, runtime, provider, actor authority or broker subscription.
func New(ctx context.Context, o Options) (*Host, error) {
	if o.Database == nil || o.MachineID == "" || o.Projects == nil || o.Broker == nil || o.Broker.Work == nil || o.Broker.Bots == nil || o.Clock == nil || o.ID == nil || o.Authority == nil || o.Source == nil || o.Limits.MaxBots < 1 || o.Limits.PromptTimeout < 0 || o.Limits.CleanupTimeout <= 0 {
		return nil, failure(pa.Invalid, "host_options")
	}
	h := &Host{o: o, configurationSlots: make(chan struct{}, pa.MaxConfigurationProbes)}
	exists, _, err := h.installedSchema(ctx)
	if err != nil {
		return nil, err
	}
	if exists {
		// Disabled installations retain readable history and may skip Enable.
		// Run repeatable additive migrations here, never in the read adapter.
		if err = app.InstallSchemas(ctx, o.Database, featurestore.Installer{}, featurestore.GroupInstaller{}); err != nil {
			return nil, err
		}
		if err = serverstore.InstallCatalog(ctx, o.Database); err != nil {
			return nil, err
		}
		if err = h.makeService(ctx); err != nil {
			return nil, err
		}
		if err = h.store.RecoverWorkingExchanges(ctx, o.MachineID, o.Clock()); err != nil {
			return nil, err
		}
		h.permissionRecovery = true
	}
	return h, nil
}

// statusReader answers the per-request feature inspection. Every Bot read
// (roster, view, groups, attachment, handoff card, dev servers) runs it two to
// four times; on the single writer connection those SELECTs queued behind any
// write transaction in the daemon, so a 1 ms attachment read took 12 s while a
// Bot turn or the broker held the writer (measured 2026-11-23). The query-only
// pool reads the same WAL file and sees every committed schema change.
func (h *Host) statusReader() *sql.DB {
	if h.o.Reader != nil {
		return h.o.Reader
	}
	return h.o.Database
}

func (h *Host) installedSchema(ctx context.Context) (bool, int, error) {
	return installedSchemaOn(ctx, h.o.Database)
}

func installedSchemaOn(ctx context.Context, db *sql.DB) (bool, int, error) {
	var exists int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='project_assistant_schema'`).Scan(&exists); err != nil {
		return false, 0, err
	}
	if exists == 0 {
		return false, 0, nil
	}
	var version int
	if err := db.QueryRowContext(ctx, `SELECT version FROM project_assistant_schema WHERE id=1`).Scan(&version); err != nil {
		return true, 0, failure(pa.Unsupported, "schema_version")
	}
	return true, version, nil
}

func (h *Host) inspect(ctx context.Context) (bool, bool, error) {
	db := h.statusReader()
	exists, version, err := installedSchemaOn(ctx, db)
	if err != nil || !exists {
		return exists, false, err
	}
	if version != pa.SchemaVersion {
		return true, false, failure(pa.Unsupported, "schema_version")
	}
	var has bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_assistant_bots WHERE machine=?) OR EXISTS(SELECT 1 FROM project_assistant_groups WHERE machine=?)`, h.o.MachineID, h.o.MachineID).Scan(&has)
	return true, has, err
}

func (h *Host) Status(ctx context.Context) (pa.FeatureState, error) {
	_, has, err := h.inspect(ctx)
	h.mu.Lock()
	enabled := h.enabled && !h.closed
	h.mu.Unlock()
	return pa.FeatureState{Enabled: enabled, HasData: has}, err
}

func (h *Host) makeService(ctx context.Context) error {
	h.mu.Lock()
	ready := h.service != nil
	h.mu.Unlock()
	if ready {
		return nil
	}
	st := featurestore.New(h.o.Database).WithReader(h.o.Reader)
	if h.o.Broker.Outbox != nil && h.o.Broker.Outbox() != nil {
		st.Notifications.Person = func(ctx context.Context, tx *sql.Tx, bot pa.Bot, msg pa.Message, reply bool) error {
			outbox := h.o.Broker.Outbox()
			if outbox == nil {
				return errors.New("bot notification outbox unavailable")
			}
			return botsvc.BotPersonMessageIntent(ctx, outbox, tx, bot, msg, reply, orchestrator.MaxBotDecisionPushRunes)
		}
		st.Notifications.EngineLimit = func(ctx context.Context, tx *sql.Tx, bot pa.Bot) error {
			outbox := h.o.Broker.Outbox()
			if outbox == nil {
				return errors.New("bot notification outbox unavailable")
			}
			return botsvc.BotEngineLimitIntent(ctx, outbox, tx, bot)
		}
		st.Notifications.Decision = func(ctx context.Context, tx *sql.Tx, bot pa.Bot, conversation string, offer pa.PermissionOffer) error {
			outbox := h.o.Broker.Outbox()
			if outbox == nil {
				return errors.New("bot notification outbox unavailable")
			}
			return botsvc.BotDecisionIntent(ctx, outbox, tx, bot, conversation, offer, orchestrator.MaxBotDecisionPushRunes)
		}
	}
	views := h.o.ReadViews
	if views == nil && h.o.Reader != nil {
		var err error
		views, err = featurestore.NewReadViews(h.o.Reader)
		if err != nil {
			return err
		}
	}

	groups, err := app.NewGroupRooms(featurestore.NewGroupStore(h.o.Database).WithReader(h.o.Reader), app.DefaultGroupLimits(), h.o.Clock)
	if err != nil {
		return err
	}
	rooms, err := app.NewRoomDriver(app.RoomDriverOptions{Rooms: groups, Bots: st, Limits: app.DefaultRoomLimits(), ID: h.o.ID, Pictures: roomPictures(h.o), Authorize: func(ctx context.Context, key pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
		return h.background(ctx, key, true)
	}})
	if err != nil {
		return err
	}
	rooms.Attach(runtimeFacade{h})
	team, err := app.NewTeamCoordinator(app.TeamCoordinatorOptions{Repository: st, Projects: h.o.Projects, Clock: h.o.Clock, ID: h.o.ID, Check: func(ctx context.Context, fence pa.Fence, turn string) (teampolicy.ManagerContext, error) {
		h.mu.Lock()
		r := h.engine
		h.mu.Unlock()
		if r == nil {
			return teampolicy.ManagerContext{}, failure(pa.Revoked, "manager_execution")
		}
		return r.ManagerContext(ctx, fence, turn)
	}, Review: func(ctx context.Context, plan app.TeamPlan, execution app.ManagerExecution, decide func(context.Context, bool, pa.SourceStatus) error) error {
		r, err := h.runtime()
		if err != nil {
			return err
		}
		return r.ReviewTeamPlan(ctx, plan, execution, decide)
	}})
	if err != nil {
		return err
	}
	var profiles app.LoginProfiles
	if h.o.LoginProfiles != nil {
		profiles, err = h.o.LoginProfiles(ctx)
		if err != nil {
			return err
		}
	}
	svcOpts := app.ServiceOptions{NetworkAccount: h.networkAccount, NetworkSettings: st, NetworkCapabilities: h.o.Network.Capabilities, Extensions: h.o.Extensions, LoginProfiles: profiles, ProjectMemory: h.o.ProjectMemory.ProjectMemory, Configuration: h.configuration, Groups: groups, Rooms: rooms, Repository: st, Dreams: featurestore.NewDreamStore(st), Handoffs: featurestore.NewHandoffStore(st), ReadViews: views, ReadViewByteLimit: h.o.ReadViewByteLimit, Memory: st, Events: st, Runtime: runtimeFacade{h}, Projects: h.o.Projects, Rules: h.o.Rules, SourceRules: hostSourceRules{h}, DevServers: hostDevServers{h}, Commands: newTranscriptCommands(), Deleter: hostBotDeleter{h}, SecretHandoffs: h.o.SecretHandoffs, Authorize: h.human, Clock: h.o.Clock, ID: h.o.ID}
	s, err := app.NewService(svcOpts)
	if err != nil {
		if profiles != nil {
			_ = profiles.Close(context.Background())
		}
		return err
	}
	sh := app.NewSecretHandoffHandler(svcOpts)
	h.mu.Lock()
	if h.service != nil {
		h.mu.Unlock()
		if profiles != nil {
			_ = profiles.Close(context.Background())
		}
		return nil
	}
	if h.o.Broker.HasStore != nil && h.o.Broker.HasStore() {
		h.o.Broker.Bots.AttachBotPermission(st.Permission)
	}
	h.store, h.groups, h.rooms, h.team, h.profiles, h.service, h.SecretHandoff = st, groups, rooms, team, profiles, s, sh
	h.mu.Unlock()
	return nil
}

func (h *Host) Service() (*app.Service, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.service == nil {
		return nil, failure(pa.Disabled, "feature")
	}
	return h.service, nil
}

func (h *Host) human(ctx context.Context, key pa.BotKey, write bool) (app.Authority, error) {
	h.mu.Lock()
	closed := h.closed
	h.mu.Unlock()
	if closed {
		return app.Authority{}, failure(pa.Disabled, "host_closed")
	}
	if key.MachineID != h.o.MachineID {
		return app.Authority{}, failure(pa.ScopeDenied, "machine")
	}
	a, err := h.o.Authority(ctx, key, write)
	if err != nil {
		return a, err
	}
	state, err := h.Status(ctx)
	if err != nil {
		return a, err
	}
	a.Feature.Enabled = a.Feature.Enabled && state.Enabled
	a.Feature.HasData = state.HasData
	if !a.Feature.Enabled {
		a.Source.Access = a.Feature.Access()
	}
	return a, nil
}

func (h *Host) background(ctx context.Context, key pa.BotKey, write bool) (pa.FeatureState, pa.SourceStatus, error) {
	if key.MachineID != h.o.MachineID {
		return pa.FeatureState{}, pa.SourceStatus{}, failure(pa.ScopeDenied, "machine")
	}
	state, err := h.Status(ctx)
	if err != nil {
		return state, pa.SourceStatus{}, err
	}
	s, err := h.o.Source(ctx, key, write)
	if err != nil {
		return state, s, err
	}
	if s.MachineID != key.MachineID {
		return state, s, failure(pa.ScopeDenied, "source")
	}
	if !state.Enabled {
		s.Access = state.Access()
	}
	if write {
		if err = state.CheckWrite(); err != nil {
			return state, s, err
		}
	}
	return state, s, pa.CheckSource(s, write)
}

func (h *Host) current(ctx context.Context, key pa.BotKey) (botsvc.AssistantCurrent, error) {
	state, source, err := h.background(ctx, key, false)
	if err != nil {
		return botsvc.AssistantCurrent{}, err
	}
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return botsvc.AssistantCurrent{}, failure(pa.Disabled, "feature")
	}
	x, err := st.Export(ctx, key)
	if err != nil {
		return botsvc.AssistantCurrent{}, err
	}
	b, c := x.Bot, x.Conversation
	resolved, err := h.o.Projects.Resolve(ctx, pa.ProjectSelection{MachineID: b.Project.MachineID, ProjectID: b.Project.ProjectID})
	if err != nil {
		return botsvc.AssistantCurrent{}, err
	}
	if err = pa.ValidateTarget(pa.ProjectSelection{MachineID: b.Project.MachineID, ProjectID: b.Project.ProjectID}, resolved); err != nil {
		return botsvc.AssistantCurrent{}, err
	}
	if resolved.Scope != b.Project {
		return botsvc.AssistantCurrent{}, failure(pa.ScopeDenied, "canonical_project")
	}
	f := pa.Fence{Key: b.Key, Project: b.Project, ConversationID: c.ID, BindingID: c.BindingID, Generation: c.Generation}
	out := botsvc.AssistantCurrent{Fence: f, Source: source, Feature: state, Project: resolved, BotName: b.Name, BotAppearance: b.Appearance, BotAgent: string(b.Agent)}
	if c.BindingID != "" {
		found := false
		for _, binding := range x.Bindings {
			if binding.Fence == f {
				found = true
				out.BindingRevoked = binding.Revoked
				break
			}
		}
		if !found {
			return out, failure(pa.StaleGeneration, "binding")
		}
	}
	var active pa.Turn
	for _, turn := range x.Turns {
		if turn.ID == c.ActiveTurnID && turn.Fence == f && (turn.State == pa.TurnRunning || turn.State == pa.TurnWaitingPermission) {
			out.ActiveTurnID = turn.ID
			active = turn
			break
		}
	}
	if out.ActiveTurnID != "" {
		// A private thread worker dispatches for its owner's main chat on
		// every turn, not only when it answers another Bot.
		out.WorkOwner = peerWorkOwner(ctx, st, b)
		out.PeerRootAllowed = personRootedPeerRequest(ctx, st, b, active)
		out.RoomTurn = active.Room != nil
		out.RoomPersonAuthority = h.roomPersonAuthority(ctx, active)
		if out.RoomTurn && active.Room.PersonSeq > 0 && !out.RoomPersonAuthority {
			// The broker rechecks the execution actor before writing work.
			// A revoked person ticket also revokes that active capability.
			out.BindingRevoked = true
		}
		out.CallbackPersonChain, out.CallbackOriginRefusal = h.callbackTurnProvenance(ctx, active, x.Turns, x.WorkLinks, out.RoomPersonAuthority)
	}
	if h.o.DispatchPolicy != nil {
		p, e := h.o.DispatchPolicy(ctx, key)
		if e == nil {
			// Isolated work needs a repository worktree. Another Project kind
			// keeps chat and never asks the authority for a dispatch actor.
			allowed := p.Allowed
			out.DispatchAllowed = allowed && resolved.Scope.Kind == pa.RepositoryProject
			out.CallbackAllowed, out.CallbackGrantRefusal = botCallbackGrant(b, out.DispatchAllowed)
			_, resolvesFolders := h.o.Projects.(app.TeamProjectResolver)
			canResolve := allowed && resolvesFolders
			person := out.RoomPersonAuthority || len(pa.PersonMessageIDs(active, x.Turns)) > 0
			out.ProjectDispatchAllowed = canResolve && b.Lead && person
			// Another Bot asks the person first. Saved rules and once grants
			// apply only to a turn the person started by talking to this Bot.
			if out.ProjectDispatchAskable = canResolve && !b.Lead && person; out.ProjectDispatchAskable {
				rules, err := dispatchRules(ctx, h.o.Database, key)
				if err != nil {
					return botsvc.AssistantCurrent{}, err
				}
				for project := range rules {
					out.ApprovedProjects = append(out.ApprovedProjects, project)
				}
				out.ApprovedProjects = append(out.ApprovedProjects, h.grants.approved(key, active.ID)...)
			}
			out.AllowedClaims = append([]string(nil), p.AllowedClaims...)
			out.AnyProjectFile = p.AnyProjectFile
			out.Assistant = p.Assistant
			out.SharedSettings = p.Shared
			out.DispatchAgents = p.Agents
		}
	}
	return out, nil
}

// roomPersonAuthority reads the source owner's ticket check, independently of
// the prompt or the model's claim about who asked for work.
func (h *Host) roomPersonAuthority(ctx context.Context, turn pa.Turn) bool {
	ticket := turn.Room
	if ticket == nil || ticket.PersonSeq <= 0 || ticket.Member != turn.Fence.Key {
		return false
	}
	h.mu.Lock()
	groups := h.groups
	h.mu.Unlock()
	return groups != nil && groups.Admit(ctx, *ticket) == nil
}

// Called at composition time, never while the host broker is being rebound by
// another owner. Once installed, disable/enable reuses these exact objects.
func (h *Host) Enable(ctx context.Context) error {
	if !h.transition.TryLock() {
		return failure(pa.ExecutionEffectUnknown, "host_transition")
	}
	defer h.transition.Unlock()
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return failure(pa.Disabled, "host_closed")
	}
	if h.enabled {
		h.mu.Unlock()
		return nil
	}
	r := h.engine
	pending := h.cleanupPending
	recoverPermissions := h.permissionRecovery
	tickDone := h.routineDone
	h.mu.Unlock()
	if tickDone != nil {
		select {
		case <-tickDone:
			h.mu.Lock()
			h.routineDone = nil
			h.routineStop = nil
			h.mu.Unlock()
		default:
			return failure(pa.ExecutionEffectUnknown, "routine_tick_cleanup")
		}
	}
	if r != nil {
		u := r.Usage()
		if !u.Known || u.ActiveActors != 0 || u.Processes != 0 {
			return failure(pa.ExecutionEffectUnknown, "owned_cleanup")
		}
	}
	// Establish the read barrier before enabling any automatic restart work.
	if err := h.nativeHistoryReady(ctx); err != nil {
		return err
	}
	if pending || recoverPermissions {
		cleanup, cancel := context.WithTimeout(ctx, h.o.Limits.CleanupTimeout)
		var err error
		if pending {
			err = h.quiesce(cleanup)
		} else {
			err = h.recoverPermissionWaits(cleanup)
		}
		cancel()
		if err != nil {
			return errors.Join(failure(pa.ExecutionEffectUnknown, "durable_cleanup"), err)
		}
		h.mu.Lock()
		h.cleanupPending = false
		h.permissionRecovery = false
		h.mu.Unlock()
	}
	if err := app.InstallSchemas(ctx, h.o.Database, featurestore.Installer{}, featurestore.GroupInstaller{}); err != nil {
		return err
	}
	if err := serverstore.InstallCatalog(ctx, h.o.Database); err != nil {
		return err
	}
	if err := serverstore.InstallRestarts(ctx, h.o.Database); err != nil {
		return err
	}
	if err := h.makeServers(ctx); err != nil {
		return err
	}
	if err := h.makeService(ctx); err != nil {
		return err
	}
	h.mu.Lock()
	if err := connect(h); err != nil {
		h.mu.Unlock()
		return err
	}
	// Only a disabled, proven clean Engine can be replaced.
	if !h.enabled {
		h.engine = nil
	}
	h.enabled = true
	registry, boot := h.serverRegistry, h.serverBoot
	h.mu.Unlock()
	// Restoration needs current background authority, which is unavailable
	// until enabled. The transition lock still excludes Disable and Close.
	if err := registry.ResumeClean(ctx, boot); err != nil {
		h.mu.Lock()
		h.enabled = false
		h.mu.Unlock()
		return err
	}
	if err := h.ensureLead(ctx); err != nil {
		log.Printf("bots: lead setup did not complete: %s", pa.Code(err))
	}
	if !h.o.DeferBackgroundStart {
		h.StartBackgroundWork()
	}
	return nil
}
