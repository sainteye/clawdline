package http

import (
	"context"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/app/issuesync"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Option configures a Server at construction time so the composition root
// (internal/daemon) supplies concrete platform adapters without internal/transport/http
// importing them directly.
type Option func(*Server)

// ClaudeRemotePort is the remote-control session transport used by actions and
// transcript reads.
type ClaudeRemotePort interface {
	SendRemote(context.Context, session.Session, string, func() error) error
	Page(context.Context, session.Session, int, int64, int64, string) (contract.TranscriptPage, error)
}

// BootIDFunc returns the current OS boot identifier for session restoration.
type BootIDFunc func(context.Context) (string, error)

// DesktopCapabilitiesFunc reports desktop capabilities given clipboard availability.
type DesktopCapabilitiesFunc func(ctx context.Context, pasteboardAvailable bool) ports.Capabilities

// TreeBytesFunc measures total file bytes under a directory up to a scan-file limit.
type TreeBytesFunc func(ctx context.Context, dir string, maxFiles int64) (int64, bool, error)

// SubagentsPort reads provider-native background subagent transcripts and bounds.
type SubagentsPort interface {
	ports.AgentHost
	AgentPath(session.Session, string) (string, bool)
	SetLimit(int64)
	SetRecord(func(session.Session) string)
	Reading() capacity.Reading
	RowsReading() capacity.Reading
}

// MachineUsageRoot identifies one process tree root for machine usage sampling.
type MachineUsageRoot struct {
	Key       string
	PID       int
	ID        string
	Label     string
	Assistant string
	TTY       string
	IsDaemon  bool
}

// ErrMachineUsageUnsupported reports that this platform has no machine usage sampler.
// Keep the exact wording of internal/adapters/machineusage.ErrUnsupported so
// productcopy's detail_key hash (http.f99b89f4d5f80622) matches all shipped locales.
var ErrMachineUsageUnsupported = errors.New("machine usage is read on Linux and macOS only")

// MachineUsagePort samples CPU, memory, and per-session process tree usage.
type MachineUsagePort interface {
	Sample(ctx context.Context, roots []MachineUsageRoot) (contract.MachineUsage, error)
}

// ErrDoctorReportTooLarge reports that a built Doctor report exceeded its export byte ceiling.
var ErrDoctorReportTooLarge = errors.New("doctor report exceeded export limit")

// DoctorPort records provider quota transitions and builds /v1/doctor reports.
type DoctorPort interface {
	BuildReport(ctx context.Context, version string, snapshot any, botShell ports.BotShellState) ([]byte, error)
	RecordQuota(snapshot any)
	Reading(bytes bool) capacity.Reading
}

// JiraStatus is the wire summary of this machine's Jira Cloud sign-in. It never carries tokens.
type JiraStatus struct {
	State   string `json:"state"`
	Site    string `json:"site,omitempty"`
	Email   string `json:"email,omitempty"`
	Account string `json:"account,omitempty"`
	Error   string `json:"error,omitempty"`
}

// JiraErrorKind classifies upstream Jira failures into HTTP refusal semantics.
type JiraErrorKind int

const (
	JiraErrorUnreachable JiraErrorKind = iota
	JiraErrorUnauthorized
	JiraErrorRateLimited
	JiraErrorTargetNotFound
	JiraErrorNotConnected
	JiraErrorCredentialUnwritable
)

// JiraPort owns Jira Cloud credential storage and API probes for issue sync and settings routes.
type JiraPort interface {
	Status() JiraStatus
	ConnectedSite() (string, bool)
	Connect(ctx context.Context, site, email, token string) (JiraStatus, error)
	Disconnect() error
	Projects(ctx context.Context) (site string, projects any, err error)
	ClassifyError(err error) JiraErrorKind
	Tracker() issuesync.Tracker
}

// CodeGraphPort owns local CodeGraph indexing, status views, and queries.
type CodeGraphPort interface {
	BuildBodyBytesLimit() int64
	QueryBodyBytesLimit() int64
	QueryBytesLimit() int
	Start(root, key string) (any, error)
	View(ctx context.Context, root string) (any, error)
	Query(ctx context.Context, dir, query string) (any, error)
	ServiceCount() int64
	Counts() (active, held int64)
	Close(ctx context.Context) error
	ErrorCode(err error) (string, bool)
}

// OpsDocsPort inspects and probes a Project's Ops repository setup.
type OpsDocsPort interface {
	Setup(ctx context.Context, key string) contract.OpsSetup
	Probe(ctx context.Context, key string, setup *contract.OpsSetup)
	SetExcluded(ctx context.Context, key string, exclude bool) error
	IsNoRepository(err error) bool
	Cached() int
}

// SkillInstallPort inspects and installs the bundled Clawdline assistant skill stub.
// Callers must serialize InstallTargets (e.g. under Server.skillMu) so the adapter's
// check-then-install re-read stays atomic across concurrent requests.
type SkillInstallPort interface {
	ReadTargets(stub []byte) ([]contract.SkillTarget, error)
	InstallTargets(stub []byte, now time.Time, replace bool) ([]contract.SkillTarget, error)
}

// TurnReportPort serves and prunes daemon-stored turn status reports without
// transport/http importing internal/adapters/turnreport directly.
type TurnReportPort interface {
	ReadStored(dir, id string) ([]byte, error)
	PruneStored(dir string) (pruned int, freed int64, err error)
}

// SkillMenuEntry is one slash-menu command entry returned by SkillMenuPort.
type SkillMenuEntry struct {
	Name, Description, Source, Invocation string
}

// SkillMenuReading is one cached or live slash-menu snapshot.
type SkillMenuReading struct {
	Skills    []SkillMenuEntry
	Truncated bool
}

// SkillMenuPort reads and caches assistant slash-menu skills without
// transport/http importing internal/adapters/skillmenu directly.
type SkillMenuPort interface {
	Get(key string, read func() SkillMenuReading) (SkillMenuReading, time.Time)
	SetLimit(limit int64)
	Reading() capacity.Reading
	Claude(cwd, home string) SkillMenuReading
	Codex(rolloutPath, home string) SkillMenuReading
	WithCodexPrompts(reading SkillMenuReading, home string) SkillMenuReading
	Antigravity(cwd, home string) SkillMenuReading
}

func WithClaudeRemote(p ClaudeRemotePort) Option {
	return func(s *Server) { s.claudeRemote = p }
}

func WithBootID(fn BootIDFunc) Option {
	return func(s *Server) { s.bootID = fn }
}

func WithDesktopCapabilities(fn DesktopCapabilitiesFunc) Option {
	return func(s *Server) { s.desktopCapabilities = fn }
}

func WithTreeBytes(fn TreeBytesFunc) Option {
	return func(s *Server) { s.treeBytes = fn }
}

func WithSubagents(p SubagentsPort) Option {
	return func(s *Server) { s.agents = p }
}

func WithMachineUsage(p MachineUsagePort) Option {
	return func(s *Server) { s.machineUsage = p }
}

func WithDoctor(p DoctorPort) Option {
	return func(s *Server) { s.doctor = p }
}

func WithJira(p JiraPort) Option {
	return func(s *Server) { s.ensureExt().jira = p }
}

func WithCodeGraph(factory func(enabled func() bool) CodeGraphPort) Option {
	return func(s *Server) { s.codegraphFactory = factory }
}

func WithOpsDocs(factory func(token func(context.Context) string) OpsDocsPort) Option {
	return func(s *Server) { s.opsDocsFactory = factory }
}

func WithSkillInstaller(p SkillInstallPort) Option {
	return func(s *Server) { s.skillInstaller = p }
}

func WithTurnReports(p TurnReportPort) Option {
	return func(s *Server) { s.turnReports = p }
}

func WithSkillMenu(p SkillMenuPort) Option {
	return func(s *Server) { s.skillMenu = p }
}

func WithQuotaReader(r *limits.Reader) Option {
	return func(s *Server) { s.quotas = r }
}

func WithAPIPerformanceStore(opener apiperformance.StoreOpener) Option {
	return func(s *Server) { s.apiPerfStore = opener }
}

func WithRefusalMetricsStore(opener refusalmetrics.StoreOpener) Option {
	return func(s *Server) { s.refusalMetricsStore = opener }
}

func WithRoutineWebhook(p RoutineWebhookPort) Option {
	return func(s *Server) { s.projectAssistants.routineWebhook = p }
}

func WithBotExtensions(p BotExtensionsPort) Option {
	return func(s *Server) { s.projectAssistants.extensionsPort = p }
}

func WithBotLoginProfiles(factory BotLoginProfilesFactory) Option {
	return func(s *Server) { s.projectAssistants.loginProfilesFactory = factory }
}

func WithBotNetwork(p BotNetworkPort) Option {
	return func(s *Server) { s.projectAssistants.networkPort = p }
}

func WithBotACP(p BotACPPort) Option {
	return func(s *Server) { s.projectAssistants.acpPort = p }
}

func WithUpdateChecker(factory UpdateCheckerFactory) Option {
	return func(s *Server) { s.ensureExt().updateCheckerFactory = factory }
}

func WithProjectSync(factory ProjectSyncFactory) Option {
	return func(s *Server) { s.projectSyncFactory = factory }
}

func WithProjectLinks(p ProjectLinksPort) Option {
	return func(s *Server) { s.links = p }
}

// WithCapacityArea registers or overrides the measurement provider for one
// capacity register area (e.g. from internal/daemon wiring).
func WithCapacityArea(area string, fn func() map[string]func() capacity.Reading) Option {
	return func(s *Server) {
		if area == "" || fn == nil {
			return
		}
		if s.capacityAreaOverrides == nil {
			s.capacityAreaOverrides = make(map[string]func() map[string]func() capacity.Reading)
		}
		s.capacityAreaOverrides[area] = fn
	}
}

func (s *Server) applyOptions(opts []Option) {
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.agents != nil {
		s.inventory.Agents = s.agents
		s.agents.SetRecord(s.recordPath)
	}
}

func (s *Server) setSubagentLimit(limit int64) {
	if s.agents != nil {
		s.agents.SetLimit(limit)
	}
}
