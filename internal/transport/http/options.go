package http

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app/issuesync"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Option configures a Server at construction time so the composition root
// (internal/daemon) supplies concrete platform adapters without internal/transport/http
// importing them directly.
type Option func(*Server)

// RouteRegistrar contributes additional HTTP routes that are merged into
// Server.routeTable and verified alongside built-in routes.
type RouteRegistrar interface {
	Routes() []RouteBinding
}

// RouteBinding pairs a route declaration with its HTTP handler.
type RouteBinding struct {
	Route   Route
	Handler http.HandlerFunc
}

// CapacityAreaProvider supplies capacity readings for one registered capacity area.
type CapacityAreaProvider struct {
	Area     string
	Measures func() map[string]func() capacity.Reading
}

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
var ErrMachineUsageUnsupported = errors.New("machine usage is unsupported on this platform")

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
type SkillInstallPort interface {
	ReadTargets(stub []byte) ([]contract.SkillTarget, error)
	InstallTargets(stub []byte, now time.Time) ([]contract.SkillTarget, error)
}

// WithRouteRegistrar registers an external route group on the Server.
func WithRouteRegistrar(r RouteRegistrar) Option {
	return func(s *Server) {
		if r != nil {
			s.routeRegistrars = append(s.routeRegistrars, r)
		}
	}
}

// WithCapacityMeasures registers or overrides capacity measures for one register area.
func WithCapacityMeasures(area string, measures func() map[string]func() capacity.Reading) Option {
	return func(s *Server) {
		if area == "" || measures == nil {
			return
		}
		if s.extraCapacityMeasures == nil {
			s.extraCapacityMeasures = map[string]func() map[string]func() capacity.Reading{}
		}
		s.extraCapacityMeasures[area] = measures
	}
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
	return func(s *Server) { s.jira = p }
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

func (s *Server) appendRegisteredRoutes(table []route) []route {
	for _, reg := range s.routeRegistrars {
		for _, b := range reg.Routes() {
			table = append(table, route{Route: b.Route, handle: b.Handler})
		}
	}
	return table
}
