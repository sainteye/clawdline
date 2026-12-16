package projectassistant

import (
	"context"
	"encoding/json"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// BrowserTools is optional and entirely bound by the current Host turn. The
// Host derives the tab owner; no argument names an owner, Bot, Fence, approval
// or explicit browser choice.
type BrowserTools interface {
	BrowserStatus(context.Context) (BrowserStatus, error)
	BrowserCommand(context.Context, BrowserCommand) (BrowserResult, error)
}

// BrowserCommand is one existing browser operation with its unchanged JSON
// arguments. Mode may name a browser profile only when automatic selection
// already allows it.
type BrowserCommand struct {
	Op    string          `json:"op"`
	Args  json.RawMessage `json:"args,omitempty"`
	Mode  string          `json:"browser_mode,omitempty"`
	Files pa.BotFileScope `json:"-"` // Host-derived roots for local upload.

}

// BrowserResult is the extension's value for the command.
type BrowserResult struct {
	Value json.RawMessage `json:"value,omitempty"`
}

// BrowserStatus reports only the current owner's selected browser and tabs.
type BrowserStatus struct {
	SessionChoicesUsed  int          `json:"session_choices_used"`
	SessionChoicesLimit int          `json:"session_choices_limit"`
	CanOpen             bool         `json:"can_open"`
	Mode                string       `json:"browser_mode"`
	Connected           bool         `json:"connected"`
	Stopped             bool         `json:"stopped"`
	Tabs                []BrowserTab `json:"tabs"`
}

type BrowserTab struct {
	Tab     int    `json:"tab"`
	Mode    string `json:"browser_mode"`
	Current bool   `json:"current"`
	Person  bool   `json:"person_controlling"`
}

// BrowserFailure keeps the browser engine's typed refusal code, or
// browser_page_error with the page's own message, across the MCP boundary.
type BrowserFailure struct {
	Code    string `json:"code"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message,omitempty"`
}

func (f *BrowserFailure) Error() string { return f.Code }

// ComputerTools is optional and entirely bound by the current Host turn. The
// Host derives the actor, Bot, turn fence and policy; no argument names them.
type ComputerTools interface {
	ComputerStatus(context.Context) (ComputerStatus, error)
	ComputerCall(context.Context, ComputerCall) (ComputerResult, error)
	ComputerRequestTakeover(context.Context, ComputerTakeoverRequest) (ComputerTakeoverResult, error)
}

// ComputerCall is one tool of the closed computer catalog with its JSON
// arguments, unchanged.
type ComputerCall struct {
	Tool string          `json:"tool"`
	Args json.RawMessage `json:"args,omitempty"`
}

// ComputerResult is the driver's answer under the lock epoch it ran in.
type ComputerResult struct {
	Result    json.RawMessage `json:"result,omitempty"`
	Image     []byte          `json:"-"`
	Width     int             `json:"width,omitempty"`
	Height    int             `json:"height,omitempty"`
	LockEpoch uint64          `json:"lock_epoch"`
}

// ComputerStatus is what this Bot may know about computer control.
type ComputerStatus struct {
	Enabled           bool     `json:"enabled"`
	BotEnabled        bool     `json:"bot_enabled"`
	Driver            string   `json:"driver"`
	Stopped           bool     `json:"stopped"`
	PersonControlling bool     `json:"person_controlling"`
	Holder            string   `json:"holder,omitempty"`
	HolderIsSelf      bool     `json:"holder_is_self"`
	AppPolicy         string   `json:"app_policy"`
	AllowedApps       []string `json:"allowed_apps"`
	AllApps           bool     `json:"all_apps"`
}

// ComputerTakeoverRequest asks the person to take over. Reason is shown to
// them and must hold no secret.
type ComputerTakeoverRequest struct {
	Reason string `json:"reason"`
	App    string `json:"app,omitempty"`
}

// ComputerTakeoverResult says whether a lock was released and the person told.
type ComputerTakeoverResult struct {
	Released bool `json:"released"`
	Notified bool `json:"notified"`
}

// ComputerFailure keeps the bridge's typed refusal across the MCP boundary.
type ComputerFailure struct {
	Code              string `json:"code"`
	Message           string `json:"message,omitempty"`
	HolderName        string `json:"holder_name,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

func (f *ComputerFailure) Error() string { return f.Code }

type DiscoveryRequest struct {
	Action         string                 `json:"action"`
	Query          string                 `json:"query,omitempty"`
	Offset         int                    `json:"offset,omitempty"`
	AfterWorkID    string                 `json:"after_work_id,omitempty"`
	AfterWorkTime  int64                  `json:"after_work_time,omitempty"`
	ProjectID      string                 `json:"project_id,omitempty"`
	RoundID        string                 `json:"round_id,omitempty"`
	ID             string                 `json:"idempotency_key,omitempty"`
	Profile        *work.DiscoveryProfile `json:"profile,omitempty"`
	Focus          string                 `json:"focus,omitempty"`
	TimeBudget     int                    `json:"time_budget,omitempty"`
	LookingAt      string                 `json:"looking_at,omitempty"`
	Title          string                 `json:"title,omitempty"`
	Description    string                 `json:"description,omitempty"`
	Acceptance     string                 `json:"acceptance,omitempty"`
	Finding        *work.DiscoveryFinding `json:"finding,omitempty"`
	BeforeOutputID string                 `json:"before_output_id,omitempty"`
	SameSurface    bool                   `json:"same_surface,omitempty"`
	AfterOutputID  string                 `json:"after_output_id,omitempty"`
	Reason         string                 `json:"reason,omitempty"`
}

type DiscoveryTools interface {
	DiscoveryAvailable(worker bool) bool
	Discovery(context.Context, DiscoveryRequest) (any, error)
}

// WorkMessageTools lets a Bot conversation message a running work Session it
// dispatched. The host binds the execution actor; the model names only the task.
type WorkMessageTools interface {
	MessageWork(ctx context.Context, taskID, text, idempotencyKey string) (pa.WorkMessageReceipt, error)
}

type WorkCloseTools interface {
	CloseWork(ctx context.Context, taskID string, reportRound int) (pa.WorkLink, error)
}

type WorkCancelTools interface {
	CancelWork(ctx context.Context, taskID, reason, idempotencyKey string) (pa.WorkLink, error)
}

// ListedProject is one registered Project on this machine that a Bot may name
// in dispatch_work's project field under the current turn's permission rules.
type ListedProject struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	DispatchProject  string `json:"dispatch_project"`
	Current          bool   `json:"current,omitempty"`
	ApprovalRequired bool   `json:"approval_required,omitempty"`
	AmbiguousName    bool   `json:"ambiguous_name,omitempty"`
}

type ProjectListTools interface {
	ListProjects(ctx context.Context) ([]ListedProject, error)
}

// WorkStatusView adds the report body and a read-only live Session observation
// beside the durable WorkLink returned by work_status(task_id).
type WorkStatusView struct {
	pa.WorkLink
	Report            string                     `json:"report,omitempty"`
	Session           *pa.WorkSessionObservation `json:"session,omitempty"`
	ProjectionPending bool                       `json:"projection_pending,omitempty"`
}

type WorkSessionObservationTools interface {
	WorkStatusWithSession(ctx context.Context, taskID string) (WorkStatusView, error)
}

type WorkReportFileTools interface {
	ReadWorkReportFile(ctx context.Context, taskID, name string) (pa.WorkReportFileContent, error)
}
