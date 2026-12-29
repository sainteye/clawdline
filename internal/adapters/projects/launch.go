package projects

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/openrouter"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
	"github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/project"
)

// The rules for starting an assistant in a place, from StartPoints.swift and
// SessionLaunchPolicy.swift. The launch decides which terminal and line to use. A routed model
// also prepares its machine-owned provider catalog.
//
// The shape is the Swift app's and it is the point of this file. A client
// never names a directory — it names a place id off a list this machine built —
// and never names a command: the assistant is a closed provider id, a model is
// a name out of a closed alphabet, and a conversation is a lowercase UUID that
// this machine has just listed for that place. There is no field anywhere on
// the route a path or a command could be written into.

// Assistants a place can be started with, by the path segment that names them.
const (
	AssistantClaude      = project.AssistantClaude
	AssistantCodex       = project.AssistantCodex
	AssistantAntigravity = project.AssistantAntigravity
	AssistantGrok        = project.AssistantGrok
)

func KnownAssistant(name string) bool { return project.KnownAssistant(name) }

func OwnedAssistant(name string) bool { return project.OwnedAssistant(name) }

// ModelName is SessionLaunchPolicy.modelName: `[a-z0-9._-]`, 1…64, never
// opening with `-`. The rule itself is modelcatalog.ModelName, which every
// launcher and saved model choice shares.
func ModelName(raw string) (string, bool) { return modelcatalog.ModelName(raw) }

var ReasoningEfforts = project.ReasoningEfforts

func KnownReasoningEffort(name string) bool { return project.KnownReasoningEffort(name) }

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

func ShellQuoted(value string) string { return project.ShellQuoted(value) }

func InheritedIdentityKeys(assistant string) []string {
	return project.InheritedIdentityKeys(assistant)
}

type LaunchAudience = project.LaunchAudience

const (
	AudienceRoot        = project.AudienceRoot
	AudienceChild       = project.AudienceChild
	AudienceGateChecker = project.AudienceGateChecker
)

type LaunchRequest = project.LaunchRequest

type Launch project.Launch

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

const codexNoteInstruction = project.CodexNoteInstruction
const crossAssistantDispatchInstruction = project.CrossAssistantDispatchInstruction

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
	if len(req.Memory) > project.MemoryLaunchLimit {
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
	args, err := appendModelArgs(args, req)
	if err != nil {
		return Launch{}, err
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

func appendModelArgs(args []string, req LaunchRequest) ([]string, error) {
	if _, routed := modelcatalog.RouterChoice(req.Model); routed && req.Assistant != AssistantCodex {
		return nil, errors.Join(ErrInvalidLaunch, ErrProviderOptionsUnsupported)
	}
	if m, ok := modelcatalog.RouterChoice(req.Model); ok && req.Assistant == AssistantCodex {
		routed, err := openrouter.LaunchArgs(config.Dir(), m)
		if err != nil {
			return nil, err
		}
		args = append(args, routed...)
		if req.ReasoningEffort == "xhigh" {
			req.ReasoningEffort = "high"
		}
	} else if req.Model != "" {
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
	return args, nil
}

// Codex stores the full id in turn_context. Resume through the same provider
// even if the machine's current default (or its saved key) has changed.
func CodexResumeModel(id string) string {
	if _, valid := SessionName(id); !valid || !openrouter.HasCatalog(config.Dir()) {
		return ""
	}
	path := transcript.CodexPath(home(), id)
	if path == "" {
		return ""
	}
	facts, err := transcript.NewRecordFacts().Read(path, AssistantCodex)
	if err == nil {
		for _, m := range modelcatalog.RouterModels {
			if facts.Model == m.ID {
				return m.Slug
			}
		}
	}
	return ""
}

func KnownAntigravityEffort(value string) bool { return project.KnownAntigravityEffort(value) }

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

func UpdateCheckArgs(assistant string) []string { return project.UpdateCheckArgs(assistant) }

// ShellCommand is ProviderLaunchPlan.shellCommand: `env -u …` first, so the
// program runs as its own process with nothing in front of it in `ps`.
func (l Launch) ShellCommand() string {
	return l.ShellCommandWithEnv(nil)
}

func (l Launch) ShellCommandWithEnv(set []string) string {
	return project.Launch(l).ShellCommandWithEnv(set, filepath.Join(config.Dir(), "bin"))
}

// ShellLine is ProviderLaunchPlan.shellLine: what an iTerm2 tab is typed.
func (l Launch) ShellLine() string {
	return "cd " + ShellQuoted(l.ProjectRoot) + " && " + l.ShellCommand()
}

type TerminalChoice = project.TerminalChoice

const (
	TerminalAuto        = project.TerminalAuto
	TerminalITerm       = project.TerminalITerm
	TerminalTmux        = project.TerminalTmux
	TerminalITermNative = project.TerminalITermNative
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

type TmuxReach = project.TmuxReach

const (
	TmuxAbsent    = project.TmuxAbsent
	TmuxInstalled = project.TmuxInstalled
	TmuxRunning   = project.TmuxRunning
)

type PlanKind = project.PlanKind

const (
	PlanITerm        = project.PlanITerm
	PlanTmux         = project.PlanTmux
	PlanTmuxDetached = project.PlanTmuxDetached
	PlanNotRunning   = project.PlanNotRunning
	PlanNoTmux       = project.PlanNoTmux
	PlanITermTmux    = project.PlanITermTmux
)

// ITermBundleID is StartPoints.itermBundleID.
const ITermBundleID = "com.googlecode.iterm2"

func ChoosePlan(choice TerminalChoice, itermOpen bool, tmux TmuxReach) PlanKind {
	return project.ChoosePlan(choice, itermOpen, tmux)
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
