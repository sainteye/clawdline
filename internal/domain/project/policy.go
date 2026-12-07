package project

import (
	"strings"

	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// ChildFirstLinePrefix is how the first message a broker types into a child
// begins, followed by the task id (orchestrator.FirstLine says it with this
// constant). A conversation whose first message from the person's side is
// that line is the child of that task: nothing else on the machine types it.
const ChildFirstLinePrefix = "You are a Clawdline CHILD agent for task "

// CodexBoardLanguage is a locale spelling safe to put in the Board-language
// developer instruction of a Codex session, or "" when tag says no language.
func CodexBoardLanguage(tag string) string {
	t := strings.TrimSpace(tag)
	if i := strings.IndexAny(t, ".@"); i >= 0 {
		t = t[:i]
	}
	t = strings.ReplaceAll(t, "_", "-")
	if t == "" || len(t) > 35 || strings.EqualFold(t, "auto") || strings.EqualFold(t, "c") ||
		strings.EqualFold(t, "posix") {
		return ""
	}
	for i, r := range t {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		if i == 0 && !letter || !letter && !(r >= '0' && r <= '9') && r != '-' {
			return ""
		}
	}
	return t
}

// Scope identifies which squad settings a place uses. A repository and each
// of its linked worktrees share one scope; a directory outside Git has its own
// place scope. CanonicalProjectKey's bool only means the path was absolute, so
// callers must use this tagged result when they need to distinguish the two.
type Scope struct {
	Kind string
	Key  string
	ID   string
}

const AssistantClaude = string(session.AssistantClaude)

const AssistantCodex = string(session.AssistantCodex)

const AssistantAntigravity = string(session.AssistantAntigravity)

const AssistantGrok = string(session.AssistantGrok)

// KnownAssistant admits exact public provider ids, never executable aliases.
func KnownAssistant(name string) bool {
	return session.KnownAssistant(name)
}

// OwnedAssistant names providers whose launches use daemon-owned protocol pipes.
func OwnedAssistant(name string) bool { return name == AssistantAntigravity || name == AssistantGrok }

// ReasoningEfforts is `ReasoningEffort.allCases`: the only two names Codex's
// `model_reasoning_effort` is set to from here, and the order the refusal
// lists them in.
//
// Two rather than Codex's own five. The value travels from a brief a person
// wrote to a command line, so it is a closed list like the assistant and the
// permission — a name that is not on it is refused, never passed through — and
// the two on it are the two that mean something to somebody writing a task
// down: the default is already what an unset field gets.
var ReasoningEfforts = modelcatalog.Efforts(modelcatalog.Codex)

// KnownReasoningEffort is `ReasoningEffort(rawValue:)`: exact, and two cases.
func KnownReasoningEffort(name string) bool {
	return modelcatalog.KnownEffort(modelcatalog.Codex, name)
}

// ShellQuoted is SessionLaunchPolicy.shellQuoted.
func ShellQuoted(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// InheritedIdentityKeys is SessionLaunchPolicy.inheritedIdentityKeys: what a
// terminal may have inherited from whatever launched it, and a new session must
// not be handed.
func InheritedIdentityKeys(assistant string) []string {
	const squadCapability = "CLAWDLINE_SQUAD_CAPABILITY_FILE"
	const nativeCapability = "CLAWDLINE_ANTIGRAVITY_CAPABILITY_FILE"
	switch assistant {
	case AssistantClaude:
		return []string{"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_CHILD_SESSION",
			"CLAUDE_PID", "CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN",
			"CLAUDE_CODE_BRIDGE_SESSION_ID", "CLAUDE_EFFORT", "AI_AGENT", squadCapability, nativeCapability}
	case AssistantCodex:
		return []string{"CODEX_THREAD_ID", "CODEX_SESSION_ID",
			"CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", squadCapability, nativeCapability}
	case AssistantAntigravity:
		return []string{squadCapability, nativeCapability}
	}
	return nil
}

// LaunchAudience identifies who a launched Session serves so interactive
// human-facing guidance (Notes, toolbox suggestions, Board authoring language,
// step-by-step chat narration) is omitted for bounded children and gate checkers.
type LaunchAudience string

// AudienceRoot is an interactive or independently assigned Root Session
// talking directly with the person (default when empty).
const AudienceRoot LaunchAudience = ""

// AudienceChild is a bounded child worker dispatched by a Root or Bot.
const AudienceChild LaunchAudience = "child"

// AudienceGateChecker is an automated planning or verification gate checker.
const AudienceGateChecker LaunchAudience = "gate_checker"

// Valid reports whether a is one of the known launch audiences.
func (a LaunchAudience) Valid() bool {
	return a == AudienceRoot || a == AudienceChild || a == AudienceGateChecker
}

// IsAutomatedWorker reports whether a is a bounded child or gate checker rather
// than a human-facing Root Session.
func (a LaunchAudience) IsAutomatedWorker() bool {
	return a == AudienceChild || a == AudienceGateChecker
}

// KnownAntigravityEffort is the standalone CLI's closed --effort vocabulary.
func KnownAntigravityEffort(value string) bool {
	return modelcatalog.KnownEffort(modelcatalog.Antigravity, value)
}

// UpdateCheckArgs keeps Codex from asking, on its first screen, whether to
// update itself.
//
// Measured on 2026-09-27: codex-cli 0.154.0 found 0.157.1 published and opened
// with
//
//	✨ Update available! 0.154.0 -> 0.157.1
//	› 1. Update now (runs `sh -c 'curl -fsSL … | CODEX_NON_INTERACTIVE=1 sh'`)
//	  2. Skip
//	  3. Skip until next version
//
// before it drew a composer. Two Board items assigned to a new Codex Session
// that morning both ended "the child is showing a dialog", and every Claude
// assignment beside them was briefed. A session opened to do somebody's work
// is not the place to decide whether to reinstall the CLI; the person still
// sees the offer in any Codex they start in a terminal themselves. Like the
// broker's trustArgs, `-c` holds for this one run and writes nothing; the
// same launch with it drew the composer straight away.
//
// A session started from the console needs it as much: on 2026-09-28 one
// opened on the same menu, read as not yet started, and a line sent to it
// from the console was pasted into the menu and came back send_unsubmitted.
// Every Codex launch this daemon types carries it (Starter.Start and the
// broker's shellCommand and openSession).
func UpdateCheckArgs(assistant string) []string {
	if assistant != AssistantCodex {
		return nil
	}
	return []string{"-c", "check_for_update_on_startup=false"}
}

// TerminalChoice is StartPoints.TerminalChoice, spelled as config.json spells it.
type TerminalChoice string

const TerminalAuto TerminalChoice = "auto"

const TerminalITerm TerminalChoice = "iterm"

const TerminalTmux TerminalChoice = "tmux"

// TerminalITermNative is the escape hatch to how `iterm` opened a session
// before 2026-10-02: the program runs in the iTerm2 tab itself, and every
// read, send and key goes through iTerm2's Apple Events.
const TerminalITermNative TerminalChoice = "iterm_native"

// NamesITerm is whether the setting asks for iTerm2 by name, as a viewer or
// natively: either way a closed iTerm2 is a refusal, never a fallback.
func (c TerminalChoice) NamesITerm() bool {
	return c == TerminalITerm || c == TerminalITermNative
}

// TmuxReach is StartPoints.TmuxReach.
type TmuxReach int

const (
	TmuxAbsent TmuxReach = iota

	TmuxInstalled

	TmuxRunning
)

// PlanKind is StartPoints.Plan's case.
type PlanKind int

const (
	PlanITerm PlanKind = iota

	PlanTmux

	PlanTmuxDetached

	PlanNotRunning

	PlanNoTmux

	// PlanITermTmux runs the program in a new detached tmux session and shows
	// it in a new iTerm2 tab that only attaches to it. The session is the tmux
	// pane: reading, typing, keys and closing all go through tmux, and the one
	// Apple Event is the one that opens the tab
	// (docs/interface.md, "An iTerm2 tab that only shows a tmux session").
	PlanITermTmux
)

// ChoosePlan is StartPoints.plan(terminal:running:tmux:), and like it reads
// nothing: every fact it decides from is an argument.
//
// Where the Swift app opened a native iTerm2 tab, a machine with tmux installed
// now opens a tmux session with an iTerm2 tab as its viewer: iTerm2's Apple
// Events stall for minutes at a time, and a session read and typed into through
// them is a session nobody can reach while they do. Only `iterm_native`, or a
// machine without tmux, still opens the native tab.
func ChoosePlan(choice TerminalChoice, itermOpen bool, tmux TmuxReach) PlanKind {
	switch choice {
	case TerminalITermNative:
		if itermOpen {
			return PlanITerm
		}
		return PlanNotRunning
	case TerminalITerm:
		if itermOpen {
			return itermPlan(tmux)
		}
		return PlanNotRunning
	case TerminalTmux:
		switch tmux {
		case TmuxRunning:
			return PlanTmux
		case TmuxInstalled:
			return PlanTmuxDetached
		}
		return PlanNoTmux
	}
	if itermOpen {
		return itermPlan(tmux)
	}
	switch tmux {
	case TmuxRunning:
		return PlanTmux
	case TmuxInstalled:
		return PlanTmuxDetached
	}
	return PlanNotRunning
}

// itermPlan is the plan for an open iTerm2: a viewer tab on a tmux session when
// tmux is installed, running or not, and the native tab when it is not.
func itermPlan(tmux TmuxReach) PlanKind {
	if tmux == TmuxAbsent {
		return PlanITerm
	}
	return PlanITermTmux
}
