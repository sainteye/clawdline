package daemonports

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type SessionShellOutputs interface {
	ShellOutput(context.Context, session.Session, string, int64) (transcript.ShellOutput, bool)
}

// SessionRuntime supplies only the capabilities shared with the core Session,
// broker, access and project surfaces.
type SessionRuntime struct {
	Store                  *store.Store
	Authority              func() *auth.Authority
	CloudTerminalLine      func() httptransport.CloudTerminalLine
	ProjectDir             func(context.Context, string) (string, bool)
	WarmShellCount         func() int
	TerminalHosts          []ports.TerminalHost
	PublishScreen          func(string, string)
	NoteView               func(string, time.Time)
	PromptSuggestion       func(session.Session, string, time.Time) *contract.PromptSuggestion
	AdmitSession           func(http.ResponseWriter, *http.Request) bool
	RefuseShell            func(http.ResponseWriter, *http.Request) bool
	HandleSessionExtension func(http.ResponseWriter, *http.Request) bool
	Core                   SessionCoreRuntime
	CallbackOutput         func(http.ResponseWriter, *http.Request, string, string)
	ShellOutputs           func() SessionShellOutputs
	FindForRead            func(context.Context, string) (session.Session, error)
	Focus                  func(context.Context, string) (session.Session, error)
	SubmitTyped            func(context.Context, string, string) (session.Session, error)
	Key                    func(context.Context, string, string, string) (session.Session, error)
	Boot                   BootIDFunc
	Reading                func(context.Context) session.Inventory
	FreshReading           func(context.Context) session.Inventory
	RestoreChildren        func(context.Context, []session.Session) map[string]bool
	RestoreTitle           func(context.Context, session.Session) string
	ArchiveTitle           func(context.Context, session.Session) string
	PlaceLabel             func(string) string
	PlaceIcon              func(string) *contract.Icon
	InstalledRoles         func(context.Context) func(string) bool
	TryOpening             func(context.Context) (func(), bool)
	PrepareStarter         func(session.Inventory) func(string) app.Starter
	Import                 func(context.Context, string, string, string) (session.Session, error)
	CloseAndArchive        func(http.ResponseWriter, *http.Request, string, contract.ArchiveRequest) (ledger.ArchiveRow, bool)
	Media                  SessionMediaRuntime
}

// SessionOwnedHistory reads a native Session's messages, facts and image anchors.
type SessionOwnedHistory interface {
	TranscriptPage(context.Context, session.Session, int, int64, string, ...bool) (contract.TranscriptPage, error)
	ToolEntry(context.Context, session.Session, string) (contract.TranscriptEntry, error)
	Facts(session.Session) (antigravitysession.Facts, error)
	ImageAddress(context.Context, session.Session) (string, int64, error)
	ImageReplyOrdinal(context.Context, session.Session, string, int64) (int64, error)
}

// SessionMediaRuntime supplies the core authorities used by Session media and Playbooks.
type SessionMediaRuntime struct {
	Find               func(context.Context, string) (session.Session, error)
	RecordPath         func(session.Session) string
	AdmitPinnedTarget  func(http.ResponseWriter, *http.Request, string) bool
	ExecutionMachine   func() string
	OwnedHistory       func(session.Assistant) SessionOwnedHistory
	RemotePage         func(context.Context, session.Session, int, int64, int64, string) (contract.TranscriptPage, error)
	RemoteControls     ports.ClaudeRemoteControls
	WireMenu           func(session.Session) any
	DescribeSession    func(context.Context, session.Session, *contract.SessionInfo)
	DescribeProject    func(context.Context, string, *contract.SessionInfo)
	NamingAssistant    func(session.Session) (string, error)
	Screen             ports.ScreenHost
	SessionLimits      func(session.Assistant, time.Time) *contract.SessionLimits
	SpecialLimits      func(session.Assistant, time.Time) *contract.SessionLimits
	ReadModelCatalog   func(string) (mc.Catalog, error)
	WhoAmI             func(context.Context, string) (orchestrator.Identity, error)
	TaskRecord         func(context.Context, string) (brokerstate.Record, string, error)
	LiveTasks          func(context.Context) ([]brokerstate.Record, error)
	TaskPath           func(string) string
	BotImageOutputs    func(string) (projectassistant.OutputTools, bool)
	Receipted          func(http.ResponseWriter, *http.Request, receipt.Key, string, func(int) bool, func(http.ResponseWriter))
	Audit              func(string, map[string]string)
	ProjectScope       func(string, func(string) string) (string, string, bool)
	SavedIcons         func() int64
	ScreenCaptureSlots func() capacity.Reading
}

// SessionService connects the module to the core Session actions, diagnostics,
// event stream and signed Cloud terminal ingress.
type SessionService interface {
	SessionCore
	Key(context.Context, http.ResponseWriter, string, []byte)
	Archive(http.ResponseWriter, *http.Request, string, []byte)
	Records() (*app.SessionRestore, *app.SessionArchive)
	RestoreRowsReading() capacity.Reading
	ArchiveRowsReading() capacity.Reading
	Screens() *app.Screens
	TerminalService() (*terminals.Service, error)
	TerminalStats() (leases, streams int)
	AgentTranscriptPage(string, session.Session, string, int, int64) contract.TranscriptPage
	ActionPictures() app.Pictures
	OnPicturesStored(func())
	ArtifactThumbnail(string, []byte) (artifacts.Thumbnail, error)
	ThumbnailReading() capacity.Reading
	TranscriptBaselinesReading(bool) capacity.Reading
}
