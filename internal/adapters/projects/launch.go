package projects

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
	"github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// The rules for starting an assistant in a place, from StartPoints.swift and
// SessionLaunchPolicy.swift. Everything here is pure: it decides which
// terminal, and which one line is typed into it, and touches nothing.
//
// The shape is the Swift app's and it is the point of this file. A client
// never names a directory — it names a place id off a list this machine built —
// and never names a command: the assistant is a closed provider id, a model is
// a name out of a closed alphabet, and a conversation is a lowercase UUID that
// this machine has just listed for that place. There is no field anywhere on
// the route a path or a command could be written into.

// Assistants a place can be started with, by the path segment that names them.
const (
	AssistantClaude      = string(session.AssistantClaude)
	AssistantCodex       = string(session.AssistantCodex)
	AssistantAntigravity = string(session.AssistantAntigravity)
	AssistantGrok        = string(session.AssistantGrok)
)

// KnownAssistant admits exact public provider ids, never executable aliases.
func KnownAssistant(name string) bool {
	return session.KnownAssistant(name)
}

// OwnedAssistant names providers whose launches use daemon-owned protocol pipes.
func OwnedAssistant(name string) bool { return name == AssistantAntigravity || name == AssistantGrok }

// ModelName is SessionLaunchPolicy.modelName: `[a-z0-9._-]`, 1…64, never
// opening with `-`. The rule itself is modelcatalog.ModelName, which every
// launcher and saved model choice shares.
func ModelName(raw string) (string, bool) { return modelcatalog.ModelName(raw) }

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

// SessionName is SessionLaunchPolicy.sessionID: a UUID as the CLIs write it,
// lowercase, and nothing else. `--resume` takes an optional value, so anything
// looser would open the CLI's own picker in a tab nobody is sitting at.
func SessionName(raw string) (string, bool) {
	if len(raw) != 36 {
		return "", false
	}
	groups := strings.Split(raw, "-")
	want := []int{8, 4, 4, 4, 12}
	if len(groups) != len(want) {
		return "", false
	}
	for i, g := range groups {
		if len(g) != want[i] {
			return "", false
		}
		for _, r := range g {
			if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
				return "", false
			}
		}
	}
	return raw, true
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

const (
	// AudienceRoot is an interactive or independently assigned Root Session
	// talking directly with the person (default when empty).
	AudienceRoot LaunchAudience = ""
	// AudienceChild is a bounded child worker dispatched by a Root or Bot.
	AudienceChild LaunchAudience = "child"
	// AudienceGateChecker is an automated planning or verification gate checker.
	AudienceGateChecker LaunchAudience = "gate_checker"
)

// Valid reports whether a is one of the known launch audiences.
func (a LaunchAudience) Valid() bool {
	return a == AudienceRoot || a == AudienceChild || a == AudienceGateChecker
}

// IsAutomatedWorker reports whether a is a bounded child or gate checker rather
// than a human-facing Root Session.
func (a LaunchAudience) IsAutomatedWorker() bool {
	return a == AudienceChild || a == AudienceGateChecker
}

// LaunchRequest is the pure start/resume plan input. Existing browser launches
// retain their ask policy. Antigravity requires an explicit measured native
// permission mode and daemon-validated executable; neither is a browser input.
type LaunchRequest struct {
	// Audience scopes interactive instructions (Notes, Board language,
	// step-explanation narration). Only daemon launch code sets it.
	Audience LaunchAudience
	// AntigravityContext is daemon-prepared, persisted immutable context.
	AntigravityContext *AntigravityContext
	// Executable is the absolute standalone executable validated by the
	// Antigravity adapter. Browser inputs must never populate it.
	Executable string
	// PermissionMode is an explicitly selected native Antigravity mode.
	// No existing permission policy has a measured mapping yet; empty and
	// generic ask/edits modes are refused instead of inheriting vendor settings.
	PermissionMode string
	ProjectRoot    string
	Assistant      string
	Model          string
	Resume         string
	// ReasoningEffort is Codex's model_reasoning_effort or Antigravity's
	// --effort, validated against separate closed vocabularies. Empty keeps
	// the provider default. Claude has no equivalent and refuses the field.
	ReasoningEffort string
	// Language is Claude Code's `language` setting, or the BCP 47 tag used in
	// Codex's Board-item instruction. Empty leaves the assistant as it starts.
	// Each is admitted from its own closed language mapper in
	// claude_language.go.
	Language string
	// ClaudeAdditionalDirectory is the daemon-owned directory of this task,
	// for file access in this launch. It is never populated from a client request.
	ClaudeAdditionalDirectory string
	// Persona is a built-in persona id (internal/domain/persona), empty for
	// none. It is a closed list like the model and the language, and a name
	// that is not on it is refused, never passed through.
	Persona string
	// PersonaDir is the directory the daemon wrote the persona texts to
	// (persona.Dir). It is needed exactly when Persona is set.
	PersonaDir string
	// SquadPromptPath is a private, immutable prompt assembled from one
	// persisted launch snapshot. When set it replaces the mutable built-in
	// persona file. Only daemon launch code may fill this field.
	SquadPromptPath string
	// Memory is the Project's shared memory index with the instruction that
	// introduces it (memory.LaunchText), "" for a Project with none — and ""
	// launches exactly as a launch did before shared memory existed. Only
	// daemon launch code fills it, from the store, never from a request.
	Memory string
	// IntegrationInstructions is generated from explicit machine opt-ins,
	// never accepted from a launch request. Only new Claude/Codex Sessions
	// receive it; resuming cannot introduce a newly enabled integration.
	IntegrationInstructions string
}

// MemoryLaunchLimit is the longest Memory a launch carries: the 8 KiB index
// and the sentence before it (memory.LaunchTextLimit, which a test there
// holds below this).
const MemoryLaunchLimit = 9 << 10

// Launch is ProviderLaunchPlan: the one command a new terminal is given.
type Launch struct {
	Executable  string
	ProjectRoot string
	Assistant   string
	Arguments   []string
}

// ErrInvalidLaunch is SessionLaunchRefusal.invalid.
var ErrInvalidLaunch = errors.New("invalid_launch")

var ErrProviderPermissionUnsupported = errors.New("provider_permission_unsupported")
var ErrProviderOptionsUnsupported = errors.New("provider_options_unsupported")
var ErrProviderExecutableUnavailable = errors.New("provider_executable_unavailable")

// ErrUnknownPersona is a persona id the catalog does not have. It is always
// joined with ErrInvalidLaunch; a route that names the persona in its path
// answers it as `unknown_persona`.
var ErrUnknownPersona = errors.New("the persona is not one this machine knows")

// PersonaArgs is how each assistant is given a persona, every value already
// quoted for the shell the line is typed into: the joiners that build that
// line (Launch.ShellCommand, the broker's shellCommand and openSession) only
// put spaces between arguments.
//
//   - Claude Code reads the file into its system prompt, which survives
//     compaction: `--append-system-prompt-file <path>`.
//   - Codex has no such flag, so its developer instructions point at the
//     file (persona.CodexInstruction). `-c` overrides in memory and writes
//     nothing, and it replaces a `developer_instructions` the person set in
//     ~/.codex/config.toml for this session (docs/personas.md).
func PersonaArgs(assistant string, p persona.Persona, path string) []string {
	if assistant == AssistantAntigravity {
		return nil // Admit refuses unsupported context before reaching this helper.
	}
	if assistant == AssistantCodex {
		return codexDeveloperArgs(persona.CodexInstruction(p, path))
	}
	return []string{"--append-system-prompt-file", ShellQuoted(path)}
}

// MemoryArgs is how Claude Code is given a Project's shared memory: one
// inline `--append-system-prompt`, beside the persona's or squad's
// `--append-system-prompt-file`. Claude Code 2.1.292 keeps only the last of
// two `--append-system-prompt-file` flags but applies an inline one and a
// file one together (measured 2026-10-07, docs/project-memory.md), so the
// persona file stays as it is and nothing is composed on disk. The value has
// newlines, which a POSIX single-quoted word carries; a launch line holding
// one is always run from a script, never typed (terminal.typedLaunchLine).
//
// Codex has no such flag: its memory joins the one `developer_instructions`
// value (Admit), and this answers nothing for it.
func MemoryArgs(assistant, text string) []string {
	if assistant != AssistantClaude || text == "" {
		return nil
	}
	return []string{"--append-system-prompt", ShellQuoted(text)}
}

func codexDeveloperArgs(instructions ...string) []string {
	return []string{"-c", ShellQuoted("developer_instructions=" + TOMLString(strings.Join(instructions, "\n\n")))}
}

const (
	noteInstructionPrefix = "When you need the person to choose between concrete options in a Clawdline Session, read `clawdline guide note` and create one answer Note with the question and complete suggested replies before asking in chat. Wait for the person's sent message before acting on the choice. "
	noteInstructionSuffix = " Never act on a suggested or preselected option before the person sends an answer."

	codexNoteInstruction       = noteInstructionPrefix + "For Codex's non-blocking request_user_input_async, also create one answer Note with the same question and complete replies so the person can return to it later. A blocking question prompt already waits for an answer and needs no duplicate Note." + noteInstructionSuffix
	antigravityNoteInstruction = noteInstructionPrefix + "For Gemini (Antigravity), when asking multiple-choice questions or offering concrete options, create one answer Note with the question and complete suggested replies (with label and draft for each option) using `clawdline note create` so the person can choose from the Note buttons. Do not rely on plain chat text or the native ask_question tool alone." + noteInstructionSuffix

	crossAssistantDispatchInstruction = "When the person asks another assistant (Codex, Claude, or Gemini/Antigravity) to review, test, or handle a bounded task, load the clawdline skill (`clawdline guide dispatch`) and dispatch an owned child via `clawdline dispatch` (use `--persona code-reviewer` for code reviews) so it belongs to this root Session. Do not run `codex review`, `codex exec`, or `claude -p` directly in a shell as a substitute."
)

// TOMLString is value as a TOML basic string: quoted, with the backslash, the
// double quote and every control character escaped.
func TOMLString(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func admitAntigravity(req LaunchRequest) error {
	if !usable(req.Executable) || !filepath.IsAbs(req.Executable) {
		return errors.Join(ErrInvalidLaunch, ErrProviderExecutableUnavailable)
	}
	switch req.PermissionMode {
	case "accept-edits", "auto", "plan":
	default:
		return errors.Join(ErrInvalidLaunch, ErrProviderPermissionUnsupported)
	}
	if req.AntigravityContext == nil {
		if req.Language != "" || req.Persona != "" || req.PersonaDir != "" || req.SquadPromptPath != "" || req.Memory != "" {
			return errors.Join(ErrInvalidLaunch, ErrProviderOptionsUnsupported)
		}
		return nil
	}
	if req.AntigravityContext.Validate() != nil ||
		req.AntigravityContext.Audience != req.Audience ||
		req.AntigravityContext.Language != req.Language || req.AntigravityContext.Memory != req.Memory ||
		req.AntigravityContext.PromptPath != req.SquadPromptPath ||
		(req.Persona != "" && req.SquadPromptPath == "") {
		return errors.Join(ErrInvalidLaunch, ErrSquadContextUnavailable)
	}
	return nil
}

// Admit is SessionLaunchPolicy.admit with the capability half left to the
// caller, which knows what this platform can open.
func Admit(req LaunchRequest) (Launch, error) {
	if req.Assistant == AssistantGrok {
		return Launch{}, errors.Join(ErrInvalidLaunch, ErrProviderPermissionUnsupported)
	}
	if !usable(req.ProjectRoot) {
		return Launch{}, errors.Join(ErrInvalidLaunch,
			errors.New("the launch project root is not a safe absolute path"))
	}
	if !KnownAssistant(req.Assistant) {
		return Launch{}, errors.Join(ErrInvalidLaunch, errors.New("the assistant is not one this machine starts"))
	}
	if !req.Audience.Valid() {
		return Launch{}, errors.Join(ErrInvalidLaunch, errors.New("the launch audience is not one this machine starts"))
	}
	if req.Assistant == AssistantAntigravity {
		if err := admitAntigravity(req); err != nil {
			return Launch{}, err
		}
	} else if req.Executable != "" || req.PermissionMode != "" || req.AntigravityContext != nil {
		return Launch{}, errors.Join(ErrInvalidLaunch, ErrProviderOptionsUnsupported)
	}
	if req.Model != "" {
		if _, ok := ModelName(req.Model); !ok {
			return Launch{}, errors.Join(ErrInvalidLaunch, errors.New("the provider model is not an allowlisted slug"))
		}
	}
	if req.Resume != "" {
		if _, ok := SessionName(req.Resume); !ok {
			return Launch{}, errors.Join(ErrInvalidLaunch, errors.New("the provider resume id is not a lowercase UUID"))
		}
	}
	if req.ReasoningEffort != "" {
		if req.Assistant != AssistantCodex && req.Assistant != AssistantAntigravity {
			return Launch{}, errors.Join(ErrInvalidLaunch,
				errors.New("a reasoning effort is a Codex setting and this is not Codex"))
		}
		if !(req.Assistant == AssistantCodex && KnownReasoningEffort(req.ReasoningEffort) ||
			req.Assistant == AssistantAntigravity && KnownAntigravityEffort(req.ReasoningEffort)) {
			return Launch{}, errors.Join(ErrInvalidLaunch,
				errors.New("the provider reasoning effort is not one this machine starts"))
		}
	}
	if req.Language != "" {
		known := req.Assistant == AssistantClaude && knownClaudeLanguage(req.Language) ||
			(req.Assistant == AssistantCodex || req.Assistant == AssistantAntigravity) && CodexBoardLanguage(req.Language) == req.Language
		if !known {
			return Launch{}, errors.Join(ErrInvalidLaunch,
				errors.New("the response language is not one this machine starts"))
		}
	}
	if dir := req.ClaudeAdditionalDirectory; dir != "" &&
		(req.Assistant != AssistantClaude || !filepath.IsAbs(dir) || !usable(dir)) {
		return Launch{}, errors.Join(ErrInvalidLaunch, errors.New("the Claude file access directory is not a safe absolute path"))
	}
	if len(req.Memory) > MemoryLaunchLimit {
		return Launch{}, errors.Join(ErrInvalidLaunch, errors.New("the Project memory is longer than a launch carries"))
	}
	var personaArgs []string
	var codexInstructions []string
	if req.Assistant == AssistantAntigravity {
		// Native PreInvocation supplies prepared context, without Claude flags
		// or replacing the provider's base prompt and project/global rules.
	} else if req.SquadPromptPath != "" {
		if !filepath.IsAbs(req.SquadPromptPath) || !usable(req.SquadPromptPath) {
			return Launch{}, errors.Join(ErrInvalidLaunch, errors.New("the squad prompt is not a safe absolute path"))
		}
		if req.Assistant == AssistantCodex {
			instruction := `Your fixed Clawdline role definition and handbook are in the file "` + req.SquadPromptPath +
				`". Read it completely before your first answer and follow it for this session.`
			if _, ok := persona.Known(req.Persona); ok {
				instruction = persona.Marker + req.Persona + " - " + instruction
			}
			codexInstructions = append(codexInstructions, instruction)
		} else {
			personaArgs = []string{"--append-system-prompt-file", ShellQuoted(req.SquadPromptPath)}
		}
	} else if req.Persona != "" {
		p, ok := persona.Known(req.Persona)
		if !ok {
			return Launch{}, errors.Join(ErrInvalidLaunch, ErrUnknownPersona)
		}
		if !usable(req.PersonaDir) {
			return Launch{}, errors.Join(ErrInvalidLaunch,
				errors.New("the persona directory is not a safe absolute path"))
		}
		path := filepath.Join(req.PersonaDir, persona.FileName(p.ID))
		if req.Assistant == AssistantCodex {
			codexInstructions = append(codexInstructions, persona.CodexInstruction(p, path))
		} else {
			personaArgs = PersonaArgs(req.Assistant, p, path)
		}
	}
	if req.Assistant == AssistantCodex && req.Language != "" && !req.Audience.IsAutomatedWorker() {
		codexInstructions = append(codexInstructions, BoardLanguageInstruction(req.Language))
	}
	extra := req.Memory
	if req.Resume == "" && req.IntegrationInstructions != "" &&
		(req.Assistant == AssistantClaude || req.Assistant == AssistantCodex) {
		if extra != "" {
			extra += "\n\n"
		}
		extra += req.IntegrationInstructions
	}
	if extra != "" {
		personaArgs = append(personaArgs, MemoryArgs(req.Assistant, extra)...)
		if req.Assistant == AssistantCodex {
			codexInstructions = append(codexInstructions, extra)
		}
	}
	if len(codexInstructions) > 0 {
		if !req.Audience.IsAutomatedWorker() {
			codexInstructions = append(codexInstructions, crossAssistantDispatchInstruction, codexNoteInstruction)
		}
		personaArgs = codexDeveloperArgs(codexInstructions...)
	}
	var args []string
	// `resume` first: its value is optional to the CLI, so anything but the id
	// immediately after it changes what it means.
	if req.Resume != "" {
		if req.Assistant == AssistantClaude {
			args = append(args, "--resume", req.Resume)
		} else if req.Assistant == AssistantAntigravity {
			args = append(args, "--conversation", req.Resume)
		} else {
			args = append(args, "resume", req.Resume)
		}
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	// After the model and before everything else, which is where
	// `SessionLaunchPolicy.admit` puts it and what the Swift app's measured
	// command line reads as.
	if req.ReasoningEffort != "" {
		if req.Assistant == AssistantAntigravity {
			args = append(args, "--effort", req.ReasoningEffort)
		} else {
			args = append(args, "--config", "model_reasoning_effort="+req.ReasoningEffort)
		}
	}
	if req.Assistant == AssistantAntigravity {
		args = append(args, "--mode", req.PermissionMode)
	}
	if req.Assistant == AssistantClaude && (req.Language != "" || req.ClaudeAdditionalDirectory != "") {
		args = append(args, claudeSettingsArgs(req.Language, req.ClaudeAdditionalDirectory)...)
	}
	args = append(args, personaArgs...)
	return Launch{ProjectRoot: req.ProjectRoot, Assistant: req.Assistant, Executable: req.Executable, Arguments: args}, nil
}

// KnownAntigravityEffort is the standalone CLI's closed --effort vocabulary.
func KnownAntigravityEffort(value string) bool {
	return modelcatalog.KnownEffort(modelcatalog.Antigravity, value)
}

const (
	CodexSessionPermissionFull       = "full"
	CodexSessionPermissionAutoReview = "auto_review"
	CodexSessionPermissionNative     = "native"
)

// CodexSessionPermissionArgs applies a machine preference to a new interactive
// Session. Broker task launches use their own permission policy.
func CodexSessionPermissionArgs(mode string) []string {
	switch mode {
	case CodexSessionPermissionFull:
		return []string{"--sandbox", "danger-full-access", "--ask-for-approval", "never"}
	case CodexSessionPermissionAutoReview:
		return []string{"--sandbox", "workspace-write", "--ask-for-approval", "on-request",
			"-c", ShellQuoted(`approvals_reviewer="auto_review"`)}
	default:
		return nil
	}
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

// ClawdlinePathEnv makes the daemon's stable CLI available to an assistant.
func ClawdlinePathEnv() string {
	return "PATH=" + ShellQuoted(filepath.Join(config.Dir(), "bin")) +
		string(os.PathListSeparator) + `"$PATH"`
}

// assistantPathEnv keeps the Node next to an npm-installed Codex ahead of a
// project's Node. The interactive shell may have prepended a project runtime
// after Codex was installed; npm's shim then selects the wrong architecture.
func assistantPathEnv(assistant string) string {
	if assistant == AssistantCodex {
		return "PATH=" + ShellQuoted(filepath.Join(config.Dir(), "bin")) +
			string(os.PathListSeparator) + `"$(dirname "$(command -v codex)")"` +
			string(os.PathListSeparator) + `"$PATH"`
	}
	return ClawdlinePathEnv()
}

// ShellCommand is ProviderLaunchPlan.shellCommand: `env -u …` first, so the
// program runs as its own process with nothing in front of it in `ps`.
func (l Launch) ShellCommand() string {
	return l.ShellCommandWithEnv(nil)
}

// ShellCommandWithEnv applies launch-owned values after inherited identity is cleared.
func (l Launch) ShellCommandWithEnv(set []string) string {
	prefix := ""
	if keys := InheritedIdentityKeys(l.Assistant); len(keys) > 0 {
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = "-u " + k
		}
		prefix = "env " + strings.Join(append(parts, set...), " ") + " "
	}
	if l.Assistant == AssistantAntigravity {
		// Do not resolve agy in an interactive shell's possibly different PATH.
		return prefix + strings.Join(append([]string{ShellQuoted(l.Executable)}, l.Arguments...), " ")
	}
	return prefix + assistantPathEnv(l.Assistant) + " " + strings.Join(append([]string{l.Assistant}, l.Arguments...), " ")
}

// ShellLine is ProviderLaunchPlan.shellLine: what an iTerm2 tab is typed.
func (l Launch) ShellLine() string {
	return "cd " + ShellQuoted(l.ProjectRoot) + " && " + l.ShellCommand()
}

// TerminalChoice is StartPoints.TerminalChoice, spelled as config.json spells it.
type TerminalChoice string

const (
	TerminalAuto  TerminalChoice = "auto"
	TerminalITerm TerminalChoice = "iterm"
	TerminalTmux  TerminalChoice = "tmux"
	// TerminalITermNative is the escape hatch to how `iterm` opened a session
	// before 2026-10-02: the program runs in the iTerm2 tab itself, and every
	// read, send and key goes through iTerm2's Apple Events.
	TerminalITermNative TerminalChoice = "iterm_native"
)

// TerminalChoices is every value the `terminal` key takes, in the order
// Settings offers them.
var TerminalChoices = []string{string(TerminalAuto), string(TerminalITerm), string(TerminalITermNative),
	string(TerminalTmux)}

// ParseTerminalChoice reads the `terminal` key. Absent or unknown is `auto`,
// which is what an unset Swift config means.
func ParseTerminalChoice(raw string) TerminalChoice {
	switch TerminalChoice(raw) {
	case TerminalITerm, TerminalITermNative, TerminalTmux:
		return TerminalChoice(raw)
	}
	return TerminalAuto
}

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

// ITermBundleID is StartPoints.itermBundleID.
const ITermBundleID = "com.googlecode.iterm2"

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

// TmuxStartedSessionName is Tmux.startedSessionName: the session a server this
// daemon started for itself is given, so there is a name to attach to.
const TmuxStartedSessionName = "clawdline"

// TmuxClient is how a person runs the tmux this daemon runs: `tmux`, or
// `clawdline tmux` when it is the one a release carries, which a bare `tmux`
// would not reach (docs/design-decisions.md D72). The terminal adapter sets it
// from its resolver; this default is the machine's own tmux.
var TmuxClient = func() string { return "tmux" }

// TmuxAttachCommand is Tmux.attachCommand.
func TmuxAttachCommand() string { return TmuxClient() + " attach -t " + TmuxStartedSessionName }

// TmuxAttachSessionCommand is the line a person types to see the session
// called name. The target is `=name`, which tmux matches exactly rather than
// as a prefix, and it is quoted: zsh reads a word opening with `=` as a
// command to look up.
func TmuxAttachSessionCommand(name string) string {
	return TmuxClient() + " attach -t " + ShellQuoted("="+name)
}
