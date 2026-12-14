// Package session is the domain model for what this machine is running. It is
// pure: nothing here shells out, reads a file or knows which platform it is on.
package session

import "time"

type Backend string

const (
	BackendITerm Backend = "iterm"
	BackendTmux  Backend = "tmux"
	BackendOwned Backend = "owned" // a terminal or protocol process this daemon owns
	// BackendClaudeRemote is an external Remote Control worker, observed read-only.
	BackendClaudeRemote Backend = "claude_remote"
)

// ExecutionMode identifies a proven non-interactive CLI invocation read from
// the process command line. Empty means an ordinary interactive session.
type ExecutionMode string

const (
	ExecutionCodexReview ExecutionMode = "codex_review"
	ExecutionCodexExec   ExecutionMode = "codex_exec"
	ExecutionClaudePrint ExecutionMode = "claude_print"
)

type Assistant string

const (
	AssistantClaude      Assistant = "claude"
	AssistantCodex       Assistant = "codex"
	AssistantAntigravity Assistant = "antigravity"
	AssistantGrok        Assistant = "grok"
)

// assistants is every assistant kind known to this daemon.
var assistants = []Assistant{
	AssistantClaude,
	AssistantCodex,
	AssistantAntigravity,
	AssistantGrok,
}

// AllAssistants returns a copy of every assistant kind known to this daemon.
func AllAssistants() []Assistant {
	out := make([]Assistant, len(assistants))
	copy(out, assistants)
	return out
}

// KnownAssistant reports whether name identifies a known assistant.
func KnownAssistant(name string) bool {
	for _, a := range assistants {
		if string(a) == name {
			return true
		}
	}
	return false
}

// State is what the session appears to be doing. `unknown` is a real answer and
// is deliberately not flattened into `idle`: a terminal that did not answer has
// told us nothing, which is different from a terminal that answered "nothing".
type State string

// ProviderBlock names an actionable provider failure without inventing a menu
// or flattening the terminal's own activity into an error state.
type ProviderBlock string

const (
	ProviderBlockModelCapacity ProviderBlock = "model_capacity"
	// ProviderBlockSignInRequired is the assistant's own sentence that its
	// sign-in is missing or no longer valid (transcript/sign_in.go).
	ProviderBlockSignInRequired ProviderBlock = "sign_in_required"
)

const (
	StateWorking State = "working"
	StateWaiting State = "waiting"
	StateIdle    State = "idle"
	StateUnknown State = "unknown"
)

// AgentState is the small presentation vocabulary shared by provider
// subagents and broker children. It is deliberately not a replacement for a
// broker task's own state: the console keeps that source state beside this
// projection. Unknown is the source saying it could not establish whether the
// work ended, never a spelling of idle.
type AgentState string

const (
	AgentRunning AgentState = "running"
	AgentDone    AgentState = "done"
	AgentFailed  AgentState = "failed"
	AgentUnknown AgentState = "unknown"
)

// AgentReadState says whether the provider's child-work source was read. An
// empty complete reading proves there are no provider subagents; an unknown
// reading proves no count at all.
type AgentReadState string

const (
	AgentsComplete AgentReadState = "complete"
	AgentsUnknown  AgentReadState = "unknown"
)

// AgentUnknownReason is the actionably different ways a child-work reading
// can fail. The UI translates the reason rather than displaying adapter prose.
type AgentUnknownReason string

const (
	AgentsNoRecord     AgentUnknownReason = "no_record"
	AgentsUnreadable   AgentUnknownReason = "unreadable"
	AgentsUnrecognized AgentUnknownReason = "unrecognized"
)

// Agent is one provider-native background thread. Broker children do not go
// in this slice: they are durable task records and are joined with these in the
// console, where both sources and both original state vocabularies remain.
type Agent struct {
	ID      string
	What    string
	Type    string
	Model   string
	Depth   int
	State   AgentState
	At      time.Time
	Doing   string
	Result  string
	Tokens  int64
	Tools   int64
	Seconds float64
}

// AgentReading accompanies Agents even when it is empty. Omitted is not a
// complete empty list, and Truncated says how many known rows did not fit the
// presentation bound.
type AgentReading struct {
	State     AgentReadState
	Reason    AgentUnknownReason
	Truncated int
}

// Evidence says HOW a reading was obtained. The Swift app carries the reading
// without the provenance, so a screen-scraped guess and a structured event are
// indistinguishable on the wire. Every field derived from observation travels
// with one of these.
type Evidence string

const (
	// EvidenceStructured came from a provider's own protocol (app-server, SDK).
	EvidenceStructured Evidence = "structured"
	// EvidenceTranscript was read out of the assistant's own record on disk.
	EvidenceTranscript Evidence = "transcript"
	// EvidenceProcess came from the process table: it proves something is
	// running, and nothing about what it is doing.
	EvidenceProcess Evidence = "process"
	// EvidenceScreen was inferred from what is drawn in the terminal.
	EvidenceScreen Evidence = "screen"
	// EvidenceRegistry came from the assistant's own live status file, which is
	// the assistant speaking about itself rather than anyone observing it.
	EvidenceRegistry Evidence = "registry"
	// EvidenceNone means nothing supported this field.
	EvidenceNone Evidence = "none"
)

// Freshness says whether an observation was taken this pass, carried from an
// earlier complete pass, or never obtained. These are facts about the reading,
// not alternate session states: a session can truthfully be "working, as read
// two minutes ago" without claiming it is working now.
type Freshness string

const (
	FreshnessCurrent    Freshness = "current"
	FreshnessUnverified Freshness = "unverified"
	FreshnessMissing    Freshness = "missing"
)

// Observation is where and when one row's state was read.
type Observation struct {
	ObservedAt time.Time
	Provenance string
	Freshness  Freshness
}

// StateFromAssistantStatus maps an assistant's own word for what it is doing.
// An unrecognised word is `unknown`, never `idle`: a status we cannot read has
// told us nothing, and flattening it into "nothing is happening" is the one
// wrong answer a fleet list must not give.
func StateFromAssistantStatus(status string) State {
	switch status {
	case "busy":
		return StateWorking
	case "idle":
		return StateIdle
	case "shell":
		// Claude Code's word for a finished turn that left a background shell
		// running: the composer is empty and waiting for a person, and the
		// shell is the row's own `Shells`. Read as unknown, every session that
		// had started a build and gone quiet was drawn as an unreadable
		// terminal until the shell ended (measured 2026-09-26, Claude Code
		// 2.1.283).
		return StateIdle
	case "waiting":
		// A person is being asked. The registry decides *whether* a session is
		// waiting; only the screen says what it is being asked (Menu).
		return StateWaiting
	default:
		return StateUnknown
	}
}

type Session struct {
	// DiscoveryExcluded retains terminal presence without exposing an external conversation.
	DiscoveryExcluded bool    `json:"-"`
	ID                string  `json:"id"`
	Backend           Backend `json:"backend"`
	TTY               string  `json:"tty,omitempty"`
	PID               int     `json:"pid,omitempty"`
	// ExpectedStart pins a close to the process previously verified.
	ExpectedStart time.Time `json:"-"`
	// RemoteSessionID is the native bridge address, never a browser-supplied target.
	RemoteSessionID string        `json:"-"`
	Assistant       Assistant     `json:"assistant,omitempty"`
	ExecutionMode   ExecutionMode `json:"execution_mode,omitempty"`
	CWD             string        `json:"cwd,omitempty"`
	Label           string        `json:"label,omitempty"`
	// Line is what a working assistant says it is doing — the spinner line,
	// with its own clock in it. Empty unless the session is working.
	Line     string   `json:"line,omitempty"`
	State    State    `json:"state"`
	Evidence Evidence `json:"evidence"`

	// ConversationID is the assistant's own id for this line of work. It
	// survives a terminal restart, which a tty and a pane id do not.
	ConversationID string `json:"conversation_id,omitempty"`
	// Binding is how ConversationID was obtained, or — when it is empty —
	// which kind of nothing is in the way. A row with no id is not one fact
	// but three (session.Binding), and a reader deciding whether to wait,
	// fix this machine or stop asking needs to know which.
	Binding Binding `json:"binding,omitempty"`
	// BindingDetail is this machine's own sentence about that answer, in
	// the shape Activity.Detail has: what was counted and what it came to,
	// so a reader is not left to make the measurement again to find out why
	// the row has no name. Empty on a row whose id was found. Not on the
	// wire in this shape; the transport puts it where a person reads it.
	BindingDetail string `json:"-"`

	// Persona is the role this session's process was launched with, read from
	// its command line or verified immutable Squad launch; empty for
	// none. A recorded role is used only for the matching live launch.
	Persona string `json:"persona,omitempty"`
	// SquadLaunchID is parsed from the immutable prompt path on the process
	// command line. It is not sent on the session wire; the binding API joins
	// it with the durable launch and conversation record.
	SquadLaunchID string `json:"-"`
	// WorkflowLaunchID comes from a verified ancestor wrapper, never current settings.
	WorkflowLaunchID string `json:"-"`

	// Rungs are the parts Label was chosen from, kept so a reader holding a
	// higher rung (a name typed in the Swift app, the task that opened the tab)
	// can choose again without reading the transcript twice. Not on the wire.
	Rungs LabelRungs `json:"-"`
	// CustomTitle is the conversation's current `/rename`, which retires a
	// name typed before it. Not on the wire.
	CustomTitle string `json:"-"`

	// Menu is the question on screen while the session waits, when the screen
	// could be read as one. Nil otherwise — including a waiting session whose
	// dialog is drawn in a shape nothing here recognises.
	Menu *Menu `json:"-"`
	// Screen is whether this reading had a screen to look at: empty where
	// none was asked for, ScreenUnavailable when the terminal did not give
	// one up. A waiting row with no Menu is two different situations, and
	// only one of them is a dialog nothing here recognises.
	Screen ScreenReading `json:"-"`

	// Shells are the commands this session left running in the background,
	// newest first. Empty for most sessions, and always for Codex, which keeps
	// no record of them.
	Shells []Shell `json:"shells,omitempty"`

	// Agents are the provider-native background threads this session spawned.
	// The broker's own children are joined with them at the UI boundary rather
	// than inferred from files. Neither field is serialized from the domain
	// shape; the transport has a contract that keeps an unknown reading apart
	// from an authoritative empty one.
	Agents       []Agent      `json:"-"`
	AgentReading AgentReading `json:"-"`

	// Activity is when this session last moved, by the one definition in
	// movement.go: the moment its own conversation record last grew. It is
	// what the list is ordered by on every device, in place of a clock each
	// browser kept for itself. Not on the wire in this shape; the transport
	// sends it as the row's `activity`.
	Activity Activity `json:"-"`

	// Observation accompanies the row's terminal state. It is filled by the
	// inventory reading cache: current for a source that answered this pass,
	// unverified for the last complete row retained across a failed pass, and
	// missing when that source has never answered (or its retained answer is
	// too old to keep describing the present).
	Observation Observation `json:"-"`
}

// IsAssistant separates a known assistant session (Claude, Codex, or Antigravity) from an ordinary shell.
func (s Session) IsAssistant() bool { return s.Assistant != "" }

// Inventory is one reading of the machine. Incompleteness is carried in the
// value rather than thrown, because a partial reading is still worth
// publishing — it is only never proof of absence.
type Inventory struct {
	Sessions   []Session `json:"sessions"`
	Complete   bool      `json:"complete"`
	Provenance string    `json:"provenance"`
	ObservedAt time.Time `json:"observed_at"`
	// Notes records why a reading is incomplete, in the reading itself, so a
	// reader never has to guess whether empty means empty.
	Notes []string `json:"notes,omitempty"`
	// Sources is each source's own completeness, keyed by its provenance
	// ("ps", "tmux", "iterm"), on a merged reading. Complete is their AND,
	// which is the right answer to "is this list all there is" and the wrong
	// one to "is this tmux pane gone": that is tmux's question alone, and on a
	// Mac whose iTerm2 cannot be asked the AND is never true
	// (docs/design-decisions.md D05 ③). Not on the wire.
	Sources map[string]bool `json:"-"`
	// Gaps are the regions a source could not see into, each named and each
	// either sealed by another source or still open (gap.go). A source that is
	// incomplete and names no gap is incomplete about itself as a whole.
	// Incompleteness with a subject is what lets a reading go on answering for
	// the parts nothing was hiding. Not on the wire in this shape; the
	// transport puts it beside the source it belongs to.
	Gaps []Gap `json:"-"`
	// Observation says what the whole displayed reading is worth. Rows carry
	// their own because a merged reading may contain current tmux rows beside
	// retained iTerm2 rows.
	Observation Observation `json:"-"`
	// Disabled, on one source's reading, is why that source was not asked at
	// all: "setting" when the person turned it off (iTerm2's `iterm_scan`).
	// Such a reading is incomplete and lists nothing, and it is neither a
	// failure to age into `missing` nor an empty answer. Not on the wire.
	Disabled string `json:"-"`
	// DisabledSources is the same, on a merged reading, by provenance. A
	// disabled source is not in Sources: it gave no answer to retain or
	// expire, and ProvesAbsence refuses it by name. Not on the wire in this
	// shape; the transport puts it beside the source it belongs to.
	DisabledSources map[string]string `json:"-"`
}

func (i Inventory) Assistants() []Session {
	out := make([]Session, 0, len(i.Sessions))
	for _, s := range i.Sessions {
		if s.IsAssistant() {
			out = append(out, s)
		}
	}
	return out
}

// MessageConversationPrefix distinguishes a durable sender identity from the
// terminal coordinates carried by older Clawdline messages.
const MessageConversationPrefix = "conversation:"
