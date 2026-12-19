package projectassistants

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/botcapabilities"
	"github.com/sainteye/clawdline/internal/adapters/botconnectorvault"
	"github.com/sainteye/clawdline/internal/adapters/botloginprofiles"
	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	board "github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/squad"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// One composition owner per Server. transition serializes lifecycle IO, while
// mu protects only process-local state and is never held during Host/SQL IO.
type projectAssistantServer struct {
	network          *projectAssistantNetwork
	cloudHooks       botRoutineHookServer
	transition       sync.Mutex
	mu               sync.RWMutex
	host             *projectassistanthost.Host
	account          string
	machine          string
	allowed          bool
	stopped          bool
	inspectionFailed bool
	// Private fixture overrides; production uses the installed native factory.
	provider            func() (app.Provider, error)
	defaultLeadAgent    func(time.Time) pa.Agent
	loginProfiles       func(context.Context) (app.LoginProfiles, error)
	extensions          app.ExtensionInventory
	clock               func() time.Time
	limits              *app.RuntimeLimits
	beforeViewPublish   func()
	firstRun            sync.Mutex
	firstRunStatus      func(context.Context, pa.Agent) (string, error)
	firstRunReadiness   func(context.Context, []pa.Agent) projectassistantacp.LocalReadiness
	routineWebhook      RoutineWebhookPort
	secretHandoffs      app.SecretHandoffMemory
	nativeLoginProfiles bool
	nativeACP           bool
}

func projectAssistantID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Never substitute a clock/counter for an unavailable random identity.
		panic("project assistant identity randomness unavailable")
	}
	return hex.EncodeToString(b[:])
}

// Caller holds transition. A failed durable opt-out retains the same Host and
// its cleanupPending state, so a later Enable cannot silently replay queues.
func (s *hostRuntime) ensureProjectAssistantHost(ctx context.Context, allowLocalSetup bool) (*projectassistanthost.Host, error) {
	p := &s.projectAssistants
	p.mu.RLock()
	h, stopped := p.host, p.stopped
	p.mu.RUnlock()
	if stopped {
		return h, paHTTPFailure(pa.Disabled, "server_stopped")
	}
	i, err := s.Identity()
	if allowLocalSetup && pa.Code(err) == pa.Unpaired && errors.Is(err, errBotSourceNotRegistered) {
		i, err = s.createLocalBotSource()
	}
	if err != nil {
		return h, err
	}
	if h != nil {
		p.mu.RLock()
		same := p.machine == i.MachineID && p.account == i.AccountID
		p.mu.RUnlock()
		if !same {
			return h, paHTTPFailure(pa.ScopeDenied, "source_identity_changed")
		}
		s.networkHTTP().refreshBotNetworkOwner(ctx)
		return h, nil
	}
	if s.Store == nil || s.Broker == nil {
		return nil, paHTTPFailure(pa.Disabled, "server_store")
	}
	limits := app.RuntimeLimits{
		MaxBots:        capacity.MaximumBotActors,
		CleanupTimeout: time.Duration(capacity.MaximumBotCleanupMilliseconds) * time.Millisecond,
		CleanupRetries: capacity.MaximumBotCleanupRetries, CleanupRetryDelay: time.Duration(capacity.MaximumBotCleanupFirstRetryMilliseconds) * time.Millisecond, CleanupSlowRetryDelay: time.Duration(capacity.MaximumBotCleanupSlowRetryMilliseconds) * time.Millisecond, CleanupSlowRetries: capacity.MaximumBotCleanupSlowRetries,
	}
	if p.limits != nil {
		limits = *p.limits
	}
	account := i.AccountID
	if account == "" {
		account = "local:" + i.MachineID
	}
	var profiles app.LoginProfiles
	var profileFactory func(context.Context) (app.LoginProfiles, error)
	if p.loginProfiles != nil {
		factory := p.loginProfiles
		profileFactory = func(ctx context.Context) (app.LoginProfiles, error) { r, e := factory(ctx); profiles = r; return r, e }
	} else if p.nativeLoginProfiles {
		profileFactory = func(ctx context.Context) (app.LoginProfiles, error) {
			native := projectassistantacp.InstalledLoginNative{ShellEnv: s.botShellEnv}
			r, e := botloginprofiles.New(ctx, s.Store.ProjectAssistantDatabase(), s.cfg.Dir, account, i.MachineID, native)
			if e == nil {
				profiles = r
			}
			return r, e
		}
	}
	provider := p.provider
	if provider == nil {
		nativeACP := p.nativeACP
		provider = func() (app.Provider, error) {
			if !nativeACP {
				return nil, paHTTPFailure(pa.Unsupported, "provider_unwired")
			}
			return projectassistantacp.InstalledProviderWithProfiles(s.cfg.Dir, profiles, s.botShellEnv), nil
		}
	}
	clock := p.clock
	if clock == nil {
		clock = time.Now
	}
	extensions := p.extensions
	if extensions == nil {
		extensions = botcapabilities.Inventory{State: s.cfg.Dir, Skills: func(ctx context.Context) ([]squad.Skill, error) {
			catalog, err := s.squadCatalog(ctx)
			return catalog.Skills, err
		}}
	}
	if inventory, ok := extensions.(botcapabilities.Inventory); ok {
		extensions = botconnectorvault.AttachInventory(inventory, s.Store.ProjectAssistantDatabase(), account, i.MachineID)
	}
	netSource := s.networkHTTP().prepareBotNetwork(i)
	netSource.prepareAssistant(ctx)
	defaultLeadAgent := s.projectAssistantDefaultLeadAgent
	if p.provider != nil {
		defaultLeadAgent = p.defaultLeadAgent
	}
	var rules app.RuleStore = unwiredBotRules{}
	if p.nativeACP {
		rules = projectassistantacp.ClaudeLocalRules{}
	}
	computerAccess := s.projectAssistantComputer()
	h, err = projectassistanthost.New(ctx, projectassistanthost.Options{
		Discovery:            board.NewDiscoveryService(&s.Store.Work.Items, &s.Store.Work.Assignments),
		NativeHistory:        projectassistantstore.NewNativeMaintenanceHistoryReader(s.cfg.Dir),
		DeferBackgroundStart: true,
		Network: projectassistanthost.NetOptions{
			Service:           netSource.service(),
			Account:           s.networkHTTP().botNetworkAccount,
			Capabilities:      s.networkHTTP().botNetworkCapabilities,
			Assistants:        netSource.assistantService(),
			Transport:         s.networkHTTP().botNetworkTransport,
			RoutineWebhookURL: s.networkHTTP().findBotRoutineHookPublicURL,
		},
		Lead: projectassistanthost.LeadOptions{
			DefaultAgent:       defaultLeadAgent,
			TimeZone:           projectAssistantHostTimeZone(),
			QuotaNear:          s.projectAssistantLeadQuotaNear,
			Dream:              projectAssistantDream,
			SharedMemory:       s.botHTTP().projectAssistantSharedMemory,
			ManageSharedMemory: s.manageSharedMemory,
			ManageBots:         s.manageBots,
		},
		Extensions: extensions, LoginProfiles: profileFactory, Database: s.Store.ProjectAssistantDatabase(), Reader: s.Store.ProjectAssistantReader(), MachineID: i.MachineID,
		ReadViewByteLimit: cloudops.ReadPlaintextBytesLimit, ProjectMemory: projectassistanthost.ProjectMemoryOptions{ProjectMemory: s.projectAssistantProjectMemory, SharedProjectMemory: s.memoryStore()},
		Projects: projectAssistantProjects{s.runtimeState}, Broker: s.hostBrokerPort(), Clock: clock,
		ID: projectAssistantID, Limits: limits, Authority: s.projectAssistantAuthority,
		Source: s.projectAssistantSource, Provider: provider, Attachments: s.projectAssistantAttachments(), Inputs: projectassistantstore.Inputs{Dir: s.projectAssistantAttachments().Dir}, Outputs: s.projectAssistantOutputs(), Rules: rules,
		// The provider receives only execution-bound NativeTools from Host.
		// Dispatch follows CodyNC: a Bot may hand isolated work on any file
		// of its own repository Project to a Claude worker in Auto mode.
		// The Broker still owns claims, worktrees, quota and landing.
		DispatchPolicy: s.projectAssistantDispatchPolicy,
		// Browser tools use the same Profiles and Bridge as the CLI, under an
		// owner Host derives from the Bot conversation; see project_assistants_browser.go.
		Browser:         s.projectAssistantBrowser(),
		Computer:        computerAccess,
		SecretHandoffs:  p.secretHandoffs,
		ProductLanguage: s.BotReplyLanguage,
	})
	if err != nil {
		p.mu.Lock()
		p.inspectionFailed = true
		p.mu.Unlock()
		return nil, err
	}
	if err = s.migrateProjectAssistantOwnerReader(ctx, i); err != nil {
		_ = h.Close(context.WithoutCancel(ctx))
		p.mu.Lock()
		p.inspectionFailed = true
		p.mu.Unlock()
		return nil, err
	}
	p.mu.Lock()
	p.network = netSource
	if netSource != nil {
		netSource.host.Host = h
	}
	p.host, p.account, p.machine = h, i.AccountID, i.MachineID
	p.inspectionFailed = false
	p.mu.Unlock()
	// The bridge judges a Bot's lock by this Host's running turns.
	if s.Computer != nil {
		s.Computer.SetBotLiveness(computerAccess.Live)
	}
	return h, nil
}

// BootProjectAssistants installs the machine's shell reader before the Bot
// host and HTTP requests can use it. Warming the resolver never blocks boot.
func (s *runtimeState) BootProjectAssistants(ctx context.Context, env ports.BotShellEnvironment) error {
	s.botShellEnv = env
	if env != nil {
		go env.Path(ctx)
	}
	return s.StartProjectAssistants(ctx)
}

func (s *runtimeState) BotShellObservation() ports.BotShellObservation {
	if s.botShellEnv == nil {
		return ports.BotShellObservation{}
	}
	return s.botShellEnv.Observe()
}

// StartProjectAssistants applies the persisted opt-in/opt-out setting.
// It constructs neither a provider nor an Engine, and an unpaired default-off
// installation has no Host or feature schema at all.
func (s *runtimeState) StartProjectAssistants(ctx context.Context) error {
	p := &s.projectAssistants
	p.transition.Lock()
	defer p.transition.Unlock()
	v, err := s.settingsFile().Read()
	if err != nil {
		return err
	}
	h, err := s.hostRuntime().ensureProjectAssistantHost(ctx, v.ProjectAssistantsEnabled())
	if err != nil {
		if pa.Code(err) == pa.Unpaired && !v.ProjectAssistantsEnabled() && h == nil {
			return nil
		}
		return err
	}
	if !v.ProjectAssistantsEnabled() {
		p.mu.Lock()
		p.allowed = false
		p.mu.Unlock()
		return h.Disable(ctx)
	}
	if err = h.Enable(ctx); err != nil {
		return err
	}
	p.mu.Lock()
	p.allowed = true
	p.mu.Unlock()
	h.StartBackgroundWork()
	return nil
}

// StopProjectAssistants retains unresolved cleanup ownership and never closes
// the shared database or the ordinary work Broker.
func (s *runtimeState) StopProjectAssistants(ctx context.Context) error {
	p := &s.projectAssistants
	p.transition.Lock()
	defer p.transition.Unlock()
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return nil
	}
	p.allowed, p.stopped = false, true
	h := p.host
	netSource := p.network
	p.mu.Unlock()
	if netSource != nil {
		netSource.stop()
	}
	if h == nil {
		return nil
	}
	err := h.Close(ctx)
	if netSource != nil {
		netSource.mu.Lock()
		if netSource.pairs != nil {
			err = errors.Join(err, netSource.pairs.Close())
			netSource.pairs = nil
		}
		netSource.mu.Unlock()
	}
	return err
}

func (s *hostRuntime) projectAssistantFeature(ctx context.Context) (pa.FeatureState, error) {
	p := &s.projectAssistants
	p.mu.RLock()
	h, allowed := p.host, p.allowed && !p.stopped
	p.mu.RUnlock()
	if h == nil {
		return pa.FeatureState{}, nil
	}
	f, err := h.Status(ctx)
	// Capacity consumes the last actual status inspection, without issuing
	// one SQL query per measured row. A retained Host is not proof that its
	// installed schema remains readable. Only a fresh success clears this.
	p.mu.Lock()
	p.inspectionFailed = err != nil
	p.mu.Unlock()
	f.Enabled = f.Enabled && allowed
	return f, err
}

// Source is independent current machine policy. Human contexts are rechecked
// during runtime admission; actual actor-owned backgrounds carry no bearer.
func (s *hostRuntime) projectAssistantSource(ctx context.Context, key pa.BotKey, write bool) (pa.SourceStatus, error) {
	i, err := s.Identity()
	if err != nil {
		return pa.SourceStatus{}, err
	}
	p := &s.projectAssistants
	p.mu.RLock()
	same := p.machine == i.MachineID && p.account == i.AccountID
	allowed := p.allowed && !p.stopped
	p.mu.RUnlock()
	if !same || key.MachineID != i.MachineID {
		return pa.SourceStatus{}, paHTTPFailure(pa.ScopeDenied, "source_identity_changed")
	}
	v, err := s.settingsFile().Read()
	if err != nil {
		return pa.SourceStatus{}, err
	}
	f, err := s.projectAssistantFeature(ctx)
	if err != nil {
		return pa.SourceStatus{}, err
	}
	f.Enabled = f.Enabled && allowed && v.ProjectAssistantsEnabled()
	source := pa.SourceStatus{MachineID: i.MachineID, State: pa.SourceOnline,
		Readable: true, Writable: f.Enabled, Fresh: true, ObservedAt: time.Now().UTC(), Access: f.Access(),
		LeadCallSupported: true, DevServersSupported: runtime.GOOS != "windows"}
	if a := httptransport.AccessFromContext(ctx); a.Present() {
		_, _, _, _, writable, err := s.projectAssistantHuman(ctx, a, i)
		if err != nil {
			return source, err
		}
		source.Writable = source.Writable && writable
	}
	if write {
		err = pa.CheckSource(source, true)
	}
	return source, err
}

func (s *hostRuntime) projectAssistantHuman(ctx context.Context, a httptransport.RequestAccess, i adaptercloud.Identity) (principal, reader, legacyReader, revision string, writable bool, err error) {
	if !a.FromGate(s.gate()) || a.IsMachine() {
		err = paHTTPFailure(pa.ScopeDenied, "gate_proof")
		return
	}
	v := a.Revalidate()
	if !v.Allowed || !v.Caps.Has(auth.Read) {
		err = paHTTPFailure(pa.Revoked, "gate_proof")
		return
	}
	if sender := cloudtransport.CloudViewerOf(ctx); sender != "" {
		if !i.Valid() {
			err = paHTTPFailure(pa.Unpaired, "source_identity")
			return
		}
		grant, e := cloudtransport.CloudViewerGrant(ctx, i.AccountID)
		if e != nil {
			err = errors.Join(paHTTPFailure(pa.Revoked, "viewer_grant"), e)
			return
		}
		return grant.PrincipalID, grant.ReaderID, "", grant.AuthorizationRevision + ":" + v.AuthorizationRevision(), grant.Writable && v.Caps.Has(auth.Send), nil
	}
	// Cloud transport without a verified envelope sender must never inherit
	// the local token's account-owner exemption or a LAN device namespace.
	if cloudtransport.ViaCloud(ctx) {
		err = paHTTPFailure(pa.ScopeDenied, "viewer_sender")
		return
	}
	if v.Local && i.AccountID != "" {
		principal, reader = adaptercloud.ProjectAssistantOwnerIdentity(i.AccountID)
	} else {
		identity := auth.Hash("project-assistant-device:" + i.AccountID + ":" + i.MachineID + ":" + v.Device)
		deviceReader := "reader:" + identity
		principal, reader = "principal:"+identity, deviceReader
		// Local and operate-capable direct browsers (such as localhost:7727 via
		// /v1/auth/devices/browser, password or operate pairing) belong to this
		// machine's owner and share the owner's read frontier with app.clawdline.com.
		// Read-only paired devices keep their own per-device reader.
		if !v.Local && v.Caps.Has(auth.Send) {
			if owner := projectAssistantOwnerReader(i, s.gate().Authority().LocalDeviceID()); owner != "" && owner != deviceReader {
				reader = owner
				legacyReader = deviceReader
			}
		}
	}
	return principal, reader, legacyReader, v.AuthorizationRevision(), v.Caps.Has(auth.Send), nil
}

// projectAssistantOwnerReader returns the stable Bot read-cursor identity for
// this machine's owner, shared across local operate consoles and account-paired
// Cloud viewers (desktop and mobile app.clawdline.com). When unsigned, it reuses
// the local device's existing reader key so v.Local does not change keys.
func projectAssistantOwnerReader(i adaptercloud.Identity, localDeviceID string) string {
	if i.AccountID != "" {
		_, reader := adaptercloud.ProjectAssistantOwnerIdentity(i.AccountID)
		return reader
	}
	if i.MachineID != "" && localDeviceID != "" {
		return "reader:" + auth.Hash("project-assistant-device::"+i.MachineID+":"+localDeviceID)
	}
	if i.MachineID != "" {
		return "reader:" + auth.Hash("project-assistant-local-owner:"+i.MachineID)
	}
	return ""
}

func (s *hostRuntime) migrateProjectAssistantOwnerReader(ctx context.Context, i adaptercloud.Identity) error {
	g := s.gate()
	if g == nil || g.Authority() == nil || s.Store == nil {
		return nil
	}
	ownerReader := projectAssistantOwnerReader(i, g.Authority().LocalDeviceID())
	if ownerReader == "" {
		return nil
	}
	var legacy []string
	for _, d := range g.Authority().Devices() {
		if d.Approved && !d.Local && d.Caps.Has(auth.Send) {
			legacy = append(legacy, "reader:"+auth.Hash("project-assistant-device:"+i.AccountID+":"+i.MachineID+":"+d.ID))
		}
	}
	return projectassistantstore.MigrateOwnerReader(ctx, s.Store.ProjectAssistantDatabase(), i.MachineID, ownerReader, legacy)
}

func (s *hostRuntime) projectAssistantAuthority(ctx context.Context, key pa.BotKey, write bool) (app.Authority, error) {
	i, err := s.Identity()
	if err != nil {
		return app.Authority{}, err
	}
	a := httptransport.AccessFromContext(ctx)
	if !a.Present() {
		return app.Authority{}, paHTTPFailure(pa.ScopeDenied, "gate_proof")
	}
	principal, reader, legacyReader, revision, writable, err := s.projectAssistantHuman(ctx, a, i)
	if err != nil {
		return app.Authority{}, err
	}
	source, err := s.projectAssistantSource(ctx, key, false)
	if err != nil {
		return app.Authority{}, err
	}
	source.Writable = source.Writable && writable
	f, err := s.projectAssistantFeature(ctx)
	f.Enabled = f.Enabled && source.Access == pa.Interactive
	if err == nil && write {
		err = pa.CheckSource(source, true)
	}
	return app.Authority{PrincipalID: principal, ReaderID: reader, LegacyReaderID: legacyReader, AuthorizationRevision: revision, Feature: f, Source: source}, err
}

type projectAssistantProjects struct{ server *runtimeState }

func (p projectAssistantProjects) ResolveTeamFolder(ctx context.Context, machine, folder string) (pa.ProjectResolution, error) {
	target := pa.ProjectSelection{MachineID: machine}
	if filepath.IsAbs(folder) {
		canonical, err := filepath.EvalSymlinks(folder)
		if err != nil {
			return pa.ProjectResolution{}, paHTTPFailure(pa.NotFound, "manager_folder")
		}
		target.ProjectID = projects.PlaceID(canonical)
		return p.Resolve(ctx, target)
	}
	if filepath.Base(folder) != folder || folder == "." || folder == ".." || strings.Contains(folder, ":") {
		return pa.ProjectResolution{}, paHTTPFailure(pa.Invalid, "manager_folder")
	}
	rows, err := projects.OpenPlaceRegistry(p.server.cfg.Dir, httptransport.LegacyStateDirs()...).List()
	if err != nil {
		return pa.ProjectResolution{}, paHTTPFailure(pa.StaleVersion, "project_registry")
	}
	for _, row := range rows {
		if filepath.Base(row.Path) != folder {
			continue
		}
		if target.ProjectID != "" {
			return pa.ProjectResolution{}, paHTTPFailure(pa.Invalid, "ambiguous_project_use_absolute_folder")
		}
		target.ProjectID = projects.PlaceID(row.Path)
	}
	if target.ProjectID == "" {
		return pa.ProjectResolution{}, paHTTPFailure(pa.NotFound, "manager_folder")
	}
	return p.Resolve(ctx, target)
}

func registryBasenameCounts(rows []projects.RegisteredPlace) map[string]int {
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		if row.Path != "" {
			counts[filepath.Base(row.Path)]++
		}
	}
	return counts
}

func (p projectAssistantProjects) ListRegisteredProjects(ctx context.Context, machine string) ([]pa.ProjectResolution, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	i, err := p.server.hostRuntime().Identity()
	if err != nil {
		return nil, err
	}
	if machine != i.MachineID {
		return nil, paHTTPFailure(pa.ScopeDenied, "project_machine")
	}
	rows, err := projects.OpenPlaceRegistry(p.server.cfg.Dir, httptransport.LegacyStateDirs()...).List()
	if err != nil {
		return nil, paHTTPFailure(pa.StaleVersion, "project_registry")
	}
	out := make([]pa.ProjectResolution, 0, len(rows))
	for _, row := range rows {
		id := projects.PlaceID(row.Path)
		resolved, err := p.Resolve(ctx, pa.ProjectSelection{MachineID: machine, ProjectID: id})
		if err != nil || resolved.Scope.Kind != pa.RepositoryProject {
			continue
		}
		out = append(out, resolved)
	}
	return out, nil
}

func (p projectAssistantProjects) Resolve(ctx context.Context, target pa.ProjectSelection) (pa.ProjectResolution, error) {
	if err := ctx.Err(); err != nil {
		return pa.ProjectResolution{}, err
	}
	i, err := p.server.hostRuntime().Identity()
	if err != nil {
		return pa.ProjectResolution{}, err
	}
	if target.MachineID != i.MachineID || target.ProjectID == "" {
		return pa.ProjectResolution{}, paHTTPFailure(pa.ScopeDenied, "project_machine")
	}
	if pa.IsPersonalWorkspaceID(target.ProjectID) {
		return p.personalWorkspace(target, false)
	}
	// Read saved choices only, then inspect the single selected directory.
	// /v1/projects remains the intentionally retired empty catalog.
	rows, err := projects.OpenPlaceRegistry(p.server.cfg.Dir, httptransport.LegacyStateDirs()...).List()
	if err != nil {
		return pa.ProjectResolution{}, errors.Join(paHTTPFailure(pa.StaleVersion, "project_registry"), err)
	}
	var selected *projects.RegisteredPlace
	for _, row := range rows {
		if projects.PlaceID(row.Path) != target.ProjectID {
			continue
		}
		if selected != nil {
			return pa.ProjectResolution{}, paHTTPFailure(pa.ScopeDenied, "ambiguous_project")
		}
		copy := row
		selected = &copy
	}
	if selected == nil {
		return pa.ProjectResolution{}, paHTTPFailure(pa.NotFound, "project")
	}
	st, err := os.Stat(selected.Path)
	if err != nil || !st.IsDir() || projects.IsMachineWorkspace(p.server.cfg.Dir, selected.Path) {
		return pa.ProjectResolution{}, paHTTPFailure(pa.NotFound, "project_directory")
	}
	scope, ok := projects.ResolveScope(selected.Path)
	// A key recorded at registration must still match. A Project registered
	// before keys were recorded has none; its current scope is the identity.
	if !ok || (selected.ProjectKey != "" && scope.Key != selected.ProjectKey) {
		return pa.ProjectResolution{}, paHTTPFailure(pa.StaleVersion, "canonical_project")
	}
	directory, err := filepath.EvalSymlinks(selected.Path)
	if err != nil {
		return pa.ProjectResolution{}, paHTTPFailure(pa.NotFound, "project_directory")
	}
	kind := pa.PlaceProject
	if scope.Kind == projects.ScopeRepository {
		kind = pa.RepositoryProject
	}
	ambiguous := registryBasenameCounts(rows)[filepath.Base(selected.Path)] > 1
	resolved := pa.ProjectResolution{Scope: pa.ProjectScope{MachineID: i.MachineID, ProjectID: target.ProjectID, CanonicalID: scope.Key, Kind: kind}, Directory: directory, Current: true, Available: true, AmbiguousName: ambiguous}
	return resolved, pa.ValidateTarget(target, resolved)
}

func (s *botHTTP) projectAssistantsRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if httptransport.RoutePath(r) == decisionTracePath {
		decisionTrace(w, r)
		return
	}
	p := &s.projectAssistants
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil {
		if err := s.hostRuntime().StartProjectAssistants(r.Context()); err != nil {
			paWriteHTTPFailure(w, err)
			return
		}
		p.mu.RLock()
		h = p.host
		p.mu.RUnlock()
	}
	i, err := s.hostRuntime().Identity()
	if err != nil || h == nil {
		if err == nil {
			err = paHTTPFailure(pa.Unpaired, "source_identity")
		}
		paWriteHTTPFailure(w, err)
		return
	}
	if bot, ok := strings.CutPrefix(httptransport.RoutePath(r), "/v1/project-assistants/"); ok {
		if bot, ok = strings.CutSuffix(bot, "/discovery"); ok && bot != "" && !strings.Contains(bot, "/") {
			s.projectAssistantDiscovery(w, r, h, pa.BotKey{MachineID: i.MachineID, BotID: httptransport.DecodeSegment(bot)})
			return
		}
	}
	service, err := h.Service()
	if err != nil && pa.Code(err) != pa.Disabled {
		paWriteHTTPFailure(w, err)
		return
	}
	newProjectAssistantGroupsHTTP(projectAssistantHTTPOptions{HookPublicURL: s.networkHTTP().botRoutineHookPublicURL, HookUnavailable: p.routineWebhook == nil, Viewing: s.hostRuntime().reportBotViewing, Computer: projectAssistantComputerOptions{Person: s.hostRuntime().computerPersonOperates, Revoked: s.hostRuntime().releaseBotComputer}, Service: service, SecretHandoff: h.SecretHandoff, NativeContext: h.NativeContext, MachineID: i.MachineID, ProjectLabels: s.registeredProjectLabels, Attachments: s.hostRuntime().projectAssistantAttachments(), Inputs: projectassistantstore.Inputs{Dir: s.hostRuntime().projectAssistantAttachments().Dir}, Outputs: projectassistantstore.Outputs{Dir: s.hostRuntime().projectAssistantAttachments().Dir}, Thumbs: s.Thumbs, ArtifactCache: s.artifactMediaCache, BeforeViewPublish: p.beforeViewPublish,
		Status: func(ctx context.Context) (pa.SourceStatus, error) {
			a, err := s.hostRuntime().projectAssistantAuthority(ctx, pa.BotKey{MachineID: i.MachineID}, false)
			return a.Source, err
		},
		ActiveTurns: func(ctx context.Context) (int, error) {
			if s.Store == nil {
				return 0, nil
			}
			turns, err := projectassistantstore.New(s.Store.ProjectAssistantReader()).ActiveRestartTurns(ctx)
			return len(turns), err
		}}).ServeHTTP(w, r)
}

// This decoder is deliberately strict for both settings entry points: duplicate
// fields, null, unknown keys and trailing JSON cannot trigger any lifecycle IO.
func decodeProjectAssistantSetting(w http.ResponseWriter, r *http.Request) (bool, error) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return false, paHTTPFailure(pa.Invalid, "content_type")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, daemonports.SettingsRequestBodyLimit))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return false, paHTTPFailure(pa.Invalid, "enabled")
	}
	seen, enabled := false, false
	for dec.More() {
		key, e := dec.Token()
		if e != nil || key != "enabled" || seen {
			return false, paHTTPFailure(pa.Invalid, "enabled")
		}
		var raw json.RawMessage
		if e = dec.Decode(&raw); e != nil || (string(raw) != "true" && string(raw) != "false") {
			return false, paHTTPFailure(pa.Invalid, "enabled")
		}
		seen, enabled = true, string(raw) == "true"
	}
	if _, err = dec.Token(); err != nil || !seen {
		return false, paHTTPFailure(pa.Invalid, "enabled")
	}
	if _, err = dec.Token(); err != io.EOF {
		return false, paHTTPFailure(pa.Invalid, "trailing_json")
	}
	return enabled, nil
}

func (s *botHTTP) projectAssistantSettingsRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		f, err := s.hostRuntime().projectAssistantFeature(r.Context())
		if err != nil {
			paWriteHTTPFailure(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.ProjectAssistantSettings{Enabled: f.Enabled})
	case http.MethodPost:
		enabled, err := decodeProjectAssistantSetting(w, r)
		if err == nil {
			_, err = s.hostRuntime().SetProjectAssistantSettings(r.Context(), s.settingsFile(), map[string]any{"project_assistants_enabled": enabled})
		}
		if err != nil {
			paWriteHTTPFailure(w, err)
			return
		}
		f, err := s.hostRuntime().projectAssistantFeature(r.Context())
		if err != nil {
			paWriteHTTPFailure(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.ProjectAssistantSettings{Enabled: f.Enabled})
	default:
		paWriteHTTPFailure(w, paHTTPFailure(pa.Invalid, "method"))
	}
}

func (s *runtimeState) SetProjectAssistantSettings(ctx context.Context, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	enabled, changed := changes["project_assistants_enabled"].(bool)
	if !changed {
		return s.setBrowserAwareSettings(f, changes)
	}
	a := httptransport.AccessFromContext(ctx)
	if !a.FromGate(s.gate()) || a.IsMachine() || cloudtransport.ViaCloud(ctx) || cloudtransport.CloudViewerOf(ctx) != "" {
		return nextconfig.Values{}, paHTTPFailure(pa.ScopeDenied, "local_owner")
	}
	if v := a.Revalidate(); !v.Allowed || !v.Local {
		return nextconfig.Values{}, paHTTPFailure(pa.ScopeDenied, "local_owner")
	}
	p := &s.projectAssistants
	p.transition.Lock()
	defer p.transition.Unlock()
	// Seal admission before either the file write or Host cleanup. Neither
	// failure can leave new work accepted merely because config still says true.
	p.mu.Lock()
	p.allowed = false
	h := p.host
	p.mu.Unlock()
	if !enabled {
		v, saveErr := s.setBrowserAwareSettings(f, changes)
		var stopErr error
		if h == nil && saveErr == nil {
			h, stopErr = s.hostRuntime().ensureProjectAssistantHost(ctx, false)
			if errors.Is(stopErr, errBotSourceNotRegistered) {
				stopErr = nil
			}
		}
		if h != nil && stopErr == nil {
			stopErr = h.Disable(ctx)
		}
		if saveErr != nil {
			return v, errors.Join(paHTTPFailure(pa.OutcomeUnknown, "settings_persist"), saveErr, stopErr)
		}
		return v, stopErr
	}
	h, err := s.hostRuntime().ensureProjectAssistantHost(ctx, true)
	if err == nil {
		err = h.Enable(ctx)
	}
	if err != nil {
		// Even an unpaired/failed enable must leave durable opt-in false.
		v, saveErr := f.Set(map[string]any{"project_assistants_enabled": false})
		return v, errors.Join(err, saveErr)
	}
	v, saveErr := s.setBrowserAwareSettings(f, changes)
	if saveErr != nil {
		stopErr := h.Disable(context.WithoutCancel(ctx))
		_, compensateErr := f.Set(map[string]any{"project_assistants_enabled": false})
		return v, errors.Join(paHTTPFailure(pa.OutcomeUnknown, "settings_persist"), saveErr, stopErr, compensateErr)
	}
	p.mu.Lock()
	p.allowed = true
	p.mu.Unlock()
	h.StartBackgroundWork()
	return v, nil
}

// projectAssistantDispatchPolicy is fixed source policy, never model input.
// Broker admission rejects a non-repository Project and every unsafe path.
// The rules and the agent list are the machine's own; the model only names a
// kind or an agent, which ResolveDispatch checks against them.
func (s *hostRuntime) projectAssistantDispatchPolicy(context.Context, pa.BotKey) (projectassistanthost.DispatchPolicy, error) {
	shared, err := s.botHTTP().projectAssistantSharedSettings().Load()
	if err != nil {
		return projectassistanthost.DispatchPolicy{}, err
	}
	return projectassistanthost.DispatchPolicy{Allowed: true, AnyProjectFile: true, Assistant: "claude",
		Shared: shared, Agents: s.botHTTP().projectAssistantDispatchAgents(time.Now())}, nil
}

// projectAssistantAttachments is where pictures sent to Bots are kept.
func (s *hostRuntime) projectAssistantAttachments() projectassistantstore.Attachments {
	return projectassistantstore.Attachments{Dir: filepath.Join(s.cfg.Dir, "project-assistants", "attachments")}
}

func (s *hostRuntime) projectAssistantOutputs() projectassistantstore.Outputs {
	return projectassistantstore.Outputs{
		Dir:        s.projectAssistantAttachments().Dir,
		ScratchDir: filepath.Join(s.cfg.Dir, "project-assistants", "scratch"),
	}
}

// unwiredBotRules fails closed without the native Claude rule store so Claude rule reads
// and revocations report pa_unsupported rather than appearing as an empty list.
type unwiredBotRules struct{}

func (unwiredBotRules) List(string) ([]pa.PermissionRule, error) {
	return nil, paHTTPFailure(pa.Unsupported, "local_rules_unwired")
}

func (unwiredBotRules) Remove(string, pa.PermissionRule) error {
	return paHTTPFailure(pa.Unsupported, "local_rules_unwired")
}
