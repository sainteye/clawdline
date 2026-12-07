package project

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/squad"
)

var ErrSquadContextUnavailable = errors.New("squad_context_unavailable")

// AntigravityContext is prepared by the daemon from its original immutable
// Squad snapshot and Project memory, never from hook JSON or browser input.
// Store this exact document with the launch; resume reloads it, not the catalog.
type AntigravityContext struct {
	PromptPath           string         `json:"prompt_path,omitempty"`
	PromptHash           string         `json:"prompt_hash,omitempty"`
	Prompt               string         `json:"prompt,omitempty"`
	Memory               string         `json:"memory,omitempty"`
	MemoryHash           string         `json:"memory_hash"`
	Language             string         `json:"language,omitempty"`
	ExplainSteps         *bool          `json:"explain_steps,omitempty"`
	WorkflowInstructions string         `json:"workflow_instructions,omitempty"`
	Audience             LaunchAudience `json:"audience,omitempty"`
}

func contextHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func (c AntigravityContext) ShouldExplainSteps() bool {
	if c.Audience.IsAutomatedWorker() {
		return false
	}
	if c.ExplainSteps == nil {
		return true
	}
	return *c.ExplainSteps
}

// PrepareAntigravityContext takes only already selected private snapshot bytes.
// It performs no filesystem reads and never replaces the provider base prompt.
func PrepareAntigravityContext(promptPath, prompt, memory, language string) (AntigravityContext, error) {
	return PrepareAntigravityContextForAudience(promptPath, prompt, memory, language, nil, AudienceRoot)
}

// PrepareAntigravityContextWithExplanations preserves the caller's explicit step explanation switch.
func PrepareAntigravityContextWithExplanations(promptPath, prompt, memory, language string, explainSteps *bool) (AntigravityContext, error) {
	return PrepareAntigravityContextForAudience(promptPath, prompt, memory, language, explainSteps, AudienceRoot)
}

// PrepareAntigravityContextForAudience prepares immutable context for a specific
// Session audience, suppressing human-interactive rules for automated workers.
func PrepareAntigravityContextForAudience(promptPath, prompt, memory, language string, explainSteps *bool, audience LaunchAudience) (AntigravityContext, error) {
	c := AntigravityContext{PromptPath: promptPath, Prompt: prompt, Memory: memory, Language: language,
		MemoryHash: contextHash(memory), ExplainSteps: explainSteps, Audience: audience}
	if prompt != "" {
		c.PromptHash = contextHash(prompt)
	}
	if err := c.Validate(); err != nil {
		return AntigravityContext{}, err
	}
	return c, nil
}

func (c AntigravityContext) Validate() error {
	if !c.Audience.Valid() ||
		len(c.Prompt) > squad.MaxSquadRequestBytes || len(c.Memory) > MemoryLaunchLimit || len(c.WorkflowInstructions) > squad.MaxSquadRequestBytes ||
		c.MemoryHash != contextHash(c.Memory) ||
		(c.Language != "" && CodexBoardLanguage(c.Language) != c.Language) {
		return ErrSquadContextUnavailable
	}
	if c.Prompt == "" {
		if c.PromptPath != "" || c.PromptHash != "" {
			return ErrSquadContextUnavailable
		}
	} else if !UsablePath(c.PromptPath) || c.PromptHash != contextHash(c.Prompt) {
		return ErrSquadContextUnavailable
	}
	return nil
}

// Document returns the bytes whose digest must be pinned in the launch record.
func (c AntigravityContext) Document() ([]byte, string, error) {
	if err := c.Validate(); err != nil {
		return nil, "", err
	}
	b, err := json.Marshal(c)
	if len(b) > squad.MaxSquadRequestBytes {
		return nil, "", ErrSquadContextUnavailable
	}
	return b, contextHash(string(b)), err
}

// RestoreAntigravityContext verifies the launch-record digest before restoring
// original resume bytes. Root's filesystem reader must use the existing Squad
// request byte budget as its read ceiling and refuse symlink/foreign paths.
func RestoreAntigravityContext(document []byte, digest string) (AntigravityContext, error) {
	var c AntigravityContext
	if digest == "" || len(document) > squad.MaxSquadRequestBytes || contextHash(string(document)) != digest ||
		json.Unmarshal(document, &c) != nil || c.Validate() != nil {
		return AntigravityContext{}, ErrSquadContextUnavailable
	}
	return c, nil
}

// TurnReminder is the short step-explanation reminder sent with every prompt
// after the first, or empty when step explanations are off.
func (c AntigravityContext) TurnReminder() string {
	if !c.ShouldExplainSteps() {
		return ""
	}
	if c.Language != "" {
		return fmt.Sprintf("Keep explaining in the language identified by BCP 47 tag %q: say what you are about to do before each tool, and report what you found after it.", c.Language)
	}
	return "Keep explaining: say what you are about to do before each tool, and report what you found after it."
}

// Instructions joins the immutable role, language and shared Project memory.
func (c AntigravityContext) Instructions() string {
	if !c.ShouldExplainSteps() && c.Prompt == "" && (c.Language == "" || c.Audience.IsAutomatedWorker()) && c.Memory == "" && c.WorkflowInstructions == "" {
		return ""
	}
	var parts []string
	if c.Prompt != "" {
		parts = append(parts, c.Prompt)
	}
	if c.Language != "" && !c.Audience.IsAutomatedWorker() {
		parts = append(parts, BoardLanguageInstruction(c.Language))
	}
	if c.ShouldExplainSteps() {
		if c.Language != "" {
			parts = append(parts, fmt.Sprintf("Always converse with the user, describe your plan, and explain your progress in the language identified by BCP 47 tag %q. Before executing tools or modifying code, explain what you are about to do. After executing actions, report your progress step-by-step instead of silently editing files.", c.Language))
		} else {
			parts = append(parts, "Always converse with the user, describe your plan, and explain your progress step-by-step. Before executing tools or modifying code, explain what you are about to do. After executing actions, report your progress step-by-step instead of silently editing files.")
		}
	}
	if c.Memory != "" {
		parts = append(parts, c.Memory)
	}
	if c.WorkflowInstructions != "" {
		parts = append(parts, c.WorkflowInstructions)
	}
	if !c.Audience.IsAutomatedWorker() {
		parts = append(parts, CrossAssistantDispatchInstruction, antigravityNoteInstruction)
	}
	return strings.Join(parts, "\n\n")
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

const (
	noteInstructionPrefix = "When you need the person to choose between concrete options in a Clawdline Session, read `clawdline guide note` and create one answer Note with the question and complete suggested replies before asking in chat. Wait for the person's sent message before acting on the choice. "
	noteInstructionSuffix = " Never act on a suggested or preselected option before the person sends an answer."

	CodexNoteInstruction       = noteInstructionPrefix + "For Codex's non-blocking request_user_input_async, also create one answer Note with the same question and complete replies so the person can return to it later. A blocking question prompt already waits for an answer and needs no duplicate Note." + noteInstructionSuffix
	antigravityNoteInstruction = noteInstructionPrefix + "For Gemini (Antigravity), when asking multiple-choice questions or offering concrete options, create one answer Note with the question and complete suggested replies (with label and draft for each option) using `clawdline note create` so the person can choose from the Note buttons. Do not rely on plain chat text or the native ask_question tool alone." + noteInstructionSuffix

	CrossAssistantDispatchInstruction = "When the person asks another assistant (Codex, Claude, or Gemini/Antigravity) to review, test, or handle a bounded task, load the clawdline skill (`clawdline guide dispatch`) and dispatch an owned child via `clawdline dispatch` (use `--persona code-reviewer` for code reviews) so it belongs to this root Session. Do not run `codex review`, `codex exec`, or `claude -p` directly in a shell as a substitute."
)

// BoardLanguageInstruction is the shared prompt line telling a Root Session
// which BCP 47 language to author Clawdline Board items in.
func BoardLanguageInstruction(tag string) string {
	return fmt.Sprintf("Write every Clawdline Board item title, description, and step you author in the language identified by BCP 47 tag %q.", tag)
}
