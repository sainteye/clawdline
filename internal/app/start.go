package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"runtime"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app/launchplan"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/tmuxview"
	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
)

// Starter is StartPoints.start and StartPoints.resume: open a terminal where a
// place is and run an assistant in it.
//
// This is the only thing on this daemon that creates execution from a request,
// and its shape is the Swift app's for that reason: a place is an id resolved
// against a list built now, the assistant is one of the admitted literals, a
// model is a closed name, a conversation is a UUID this machine just listed for that
// place, and the terminal is chosen here from what is running rather than
// named by the caller.
type Starter struct {
	// PrepareAntigravity is the composition root's validated standalone,
	// permission and immutable-context preparer. It receives the original
	// resume snapshot path, not a fresh mutable role catalog. Nil fails closed.
	// Returned environment values are private launch capability assignments.
	PrepareAntigravity func(context.Context, projects.LaunchRequest) (PreparedAntigravity, error)
	// RestoreAntigravity verifies native historical evidence and original files
	// before a resume can publish a fresh Squad capability. Nil refuses resumes.
	RestoreAntigravity func(context.Context, string, string) (projects.AntigravityContext, error)
	// Places is the place list, built at the moment of asking.
	Places func(ctx context.Context) []projects.Place
	// Terminal is the machine's `terminal` setting.
	Terminal func() projects.TerminalChoice
	Launcher ports.Launcher
	// Past lists what an assistant has already recorded in a place.
	Past func(ctx context.Context, place projects.Place, assistant string) []projects.Past
	// VerifyPast checks a selected conversation without listing its whole project.
	VerifyPast func(context.Context, projects.Place, string, string) (bool, error)
	// Recorded is whether the assistant's own record of a conversation is on
	// disk for a place (projects.Recorded). Only ResumeRecorded asks it; nil
	// admits nothing beyond Past.
	Recorded func(place projects.Place, assistant, id string) bool
	// Language is the launch-time language instruction for assistant, or "" to
	// leave it as the assistant starts. Nil is "", which only a test wants.
	Language func(assistant string) string
	// GeminiStepExplanations determines whether Gemini (Antigravity) step-by-step
	// explanation prompt is injected. Nil means enabled (true).
	GeminiStepExplanations func() bool
	// DefaultModel is the machine setting for a new session of assistant.
	// It is consulted only when a new launch did not name a model; resumes and
	// explicit per-session choices keep their own model. Nil is provider default.
	DefaultModel func(assistant string) string
	// DefaultReasoningEffort selects the provider's own validated setting.
	// Resumes retain their original context rather than reading a new default.
	DefaultReasoningEffort func(assistant string) string
	// CodexSessionPermission is the machine's permission choice for new
	// interactive Codex Sessions. Nil leaves Codex to its own configuration.
	CodexSessionPermission func() string
	// PersonaDir is where the daemon wrote the persona texts
	// (persona.Dir). Empty refuses every persona, which only a test wants.
	PersonaDir string
	// Squad is the durable launch snapshot store. ResolveSquadSnapshot is the
	// effective catalog/settings resolver, injected by the HTTP composition
	// root. Nil keeps isolated legacy tests on the old launch path.
	Squad                StarterSquadRepository
	SquadDir             string
	ResolveSquadSnapshot func(context.Context, string, string) (json.RawMessage, error)
	// Memory is the shared memory a session launched in a place is given
	// (memory.Store.LaunchText): "" for a Project with none, which launches
	// exactly as before it existed. Nil gives none, which only a test wants.
	Memory func(dir string) string
	// IntegrationInstructions reads this machine's explicit opt-ins once for
	// a new assistant launch, across every Project. Resumes do not read it.
	IntegrationInstructions func(context.Context, string) (string, error)
	PrepareWorkflow         func(context.Context, string, string, string) (workflowlaunch.Prepared, error)
}

// PreparedAntigravity is one private durable launch intent. AttachTerminal
// closes over that intent's ID; it must never allocate another intent or open a
// terminal. Nil refuses admission before the terminal can be created.
type PreparedAntigravity = launchplan.PreparedAntigravity

// Started is StartPoints.Outcome.started. Attach is filled for the one plan
// that puts a session where nobody is looking: a tmux server started detached.
type Started struct {
	ID      string
	Backend string
	Attach  string
	// Model is the explicit or machine-default model handed to the provider,
	// empty when the provider was left to choose.
	Model string
	// BindingPending means the terminal exists but its durable native binding
	// could not be recorded. It is not a failed open and must not be replayed.
	// Native actions remain unavailable until the exact terminal is verified.
	BindingPending bool
}

// StartRefusal is StartPoints.Outcome.refused: an HTTP status, the code a page
// branches on, an English sentence, and the terminal's name when the refusal
// is about one.
type StartRefusal struct {
	Status  int
	Code    string
	Message string
	App     string
}

func (r StartRefusal) Error() string { return r.Code + ": " + r.Message }

func notFound(message string) StartRefusal {
	return StartRefusal{Status: http.StatusNotFound, Code: "not_found", Message: message}
}

// Place is StartPoints.place(withID:): resolved against a list built now, so a
// directory deleted since the page last looked is the same 404 as an id that
// was never real.
func (s Starter) Place(ctx context.Context, id string) (projects.Place, bool) {
	if id == "" {
		return projects.Place{}, false
	}
	for _, p := range s.Places(ctx) {
		if p.ID == id {
			return p, true
		}
	}
	return projects.Place{}, false
}

// Start is StartPoints.start(_:assistant:model:…resume:), with the persona
// the session is launched as ("" for none).
func (s Starter) Start(ctx context.Context, place projects.Place, assistant, model, resume, persona string) (result Started, resultErr error) {
	var preparedWorkflow workflowlaunch.Prepared
	defer func() {
		if resultErr != nil {
			preparedWorkflow.Fail(ctx)
		} else if result.ID != "" {
			if err := preparedWorkflow.Record(ctx, result.ID); err != nil {
				log.Printf("workflow terminal binding pending recovery: %v", err)
			}
		}
	}()
	if model == "" && resume != "" && assistant == projects.AssistantCodex {
		model = projects.CodexResumeModel(resume)
	}
	if model == "" && resume == "" && s.DefaultModel != nil {
		model = s.DefaultModel(assistant)
	}
	effort := ""
	if (assistant == projects.AssistantCodex || assistant == projects.AssistantAntigravity) && resume == "" && s.DefaultReasoningEffort != nil {
		effort = s.DefaultReasoningEffort(assistant)
	}
	language := ""
	if s.Language != nil && (assistant != projects.AssistantAntigravity || resume == "") {
		language = s.Language(assistant)
	}
	preflightPersona := persona
	if s.ResolveSquadSnapshot != nil && persona != "" {
		preflightPersona = ""
	}
	memory := ""
	if s.Memory != nil && (assistant != projects.AssistantAntigravity || resume == "") {
		memory = s.Memory(place.Path)
	}
	integrations := ""
	if s.PrepareWorkflow != nil {
		var err error
		preparedWorkflow, err = s.PrepareWorkflow(ctx, place.Path, resume, "")
		if err != nil {
			return Started{}, err
		}
		integrations = preparedWorkflow.Text
	} else if resume == "" && s.IntegrationInstructions != nil {
		var err error
		integrations, err = s.IntegrationInstructions(ctx, place.Path)
		if err != nil {
			return Started{}, err
		}
	}
	if assistant == projects.AssistantAntigravity {
		return s.startAntigravity(ctx, place, projects.LaunchRequest{ProjectRoot: place.Path, Assistant: assistant,
			Model: model, ReasoningEffort: effort, Resume: resume, Language: language, Persona: persona, Memory: memory, IntegrationInstructions: integrations}, preparedWorkflow)
	}
	launch, err := projects.Admit(projects.LaunchRequest{ProjectRoot: place.Path, Assistant: assistant,
		Model: model, ReasoningEffort: effort, Resume: resume, Language: language, Persona: preflightPersona, PersonaDir: s.PersonaDir,
		Memory: memory, IntegrationInstructions: integrations})
	if err != nil {
		if errors.Is(err, modelcatalog.ErrOpenRouterKeyMissing) {
			return Started{}, StartRefusal{Status: http.StatusConflict, Code: "openrouter_key_missing", Message: "Save the shared OpenRouter key in Settings."}
		}
		if errors.Is(err, projects.ErrUnknownPersona) {
			return Started{}, StartRefusal{Status: http.StatusBadRequest, Code: "unknown_persona", Message: err.Error()}
		}
		if errors.Is(err, projects.ErrInvalidLaunch) {
			return Started{}, StartRefusal{Status: http.StatusBadRequest, Code: "invalid_launch", Message: err.Error()}
		}
		return Started{}, err
	}
	if !placeIsDirectory(place.Path) {
		return Started{}, notFound("No place named that")
	}
	choice, plan := s.chooseTerminalPlan(ctx)
	launchArgs := projects.UpdateCheckArgs(assistant)
	if assistant == projects.AssistantCodex && resume == "" && s.CodexSessionPermission != nil {
		launchArgs = append(launchArgs, projects.CodexSessionPermissionArgs(s.CodexSessionPermission())...)
	}
	if plan == projects.PlanITerm || plan == projects.PlanITermTmux || plan == projects.PlanTmux ||
		plan == projects.PlanTmuxDetached {
		prepared, err := s.prepareSquadLaunch(ctx, place.Path, persona, resume)
		if err != nil {
			return Started{}, err
		}
		if prepared.files.PromptPath != "" {
			launch, err = projects.Admit(projects.LaunchRequest{ProjectRoot: place.Path, Assistant: assistant,
				Model: model, ReasoningEffort: effort, Resume: resume, Language: language, Persona: persona,
				SquadPromptPath: prepared.files.PromptPath, Memory: memory, IntegrationInstructions: integrations})
			if err != nil {
				_ = s.Squad.FailSquadLaunch(ctx, prepared.launch.ID)
				return Started{}, err
			}
			launch.Arguments = append(launch.Arguments, launchArgs...)
			return s.openSquadTerminal(ctx, place, model, plan, prepared,
				preparedWorkflow.Wrap(launch.ShellCommandWithEnv([]string{prepared.files.PrivateEnv()})))
		}
	}
	launch.Arguments = append(launch.Arguments, launchArgs...)

	switch plan {
	case projects.PlanITerm:
		id, err := s.Launcher.NewITermTab(ctx, "cd "+projects.ShellQuoted(place.Path)+" && "+preparedWorkflow.Wrap(launch.ShellCommand()))
		if err != nil {
			return Started{}, openRefusal(err, "iTerm2")
		}
		return Started{ID: id, Backend: "iterm", Model: model}, nil
	case projects.PlanITermTmux:
		return s.openViewed(ctx, place, model, preparedWorkflow.Wrap(launch.ShellCommand()))
	case projects.PlanTmux:
		id, err := s.Launcher.NewTmuxWindow(ctx, place.Path, preparedWorkflow.Wrap(launch.ShellCommand()))
		if err != nil {
			return Started{}, openRefusal(err, "")
		}
		return Started{ID: id, Backend: "tmux", Model: model}, nil
	case projects.PlanTmuxDetached:
		id, err := s.Launcher.NewTmuxSession(ctx, place.Path, projects.TmuxStartedSessionName, preparedWorkflow.Wrap(launch.ShellCommand()))
		if err != nil {
			return Started{}, openRefusal(err, "")
		}
		return Started{ID: id, Backend: "tmux", Attach: projects.TmuxAttachCommand(), Model: model}, nil
	case projects.PlanNotRunning:
		return Started{}, unavailableTerminal(choice, runtime.GOOS)
	default:
		return Started{}, StartRefusal{Status: http.StatusConflict, Code: "terminal_unsupported",
			Message: "tmux is the terminal for new sessions in Settings, and there is no tmux on this machine. " +
				"Install tmux, or pick a different terminal in Settings — see docs/remote.md."}
	}
}

// openViewed is PlanITermTmux for the start route: a tmux session of its own,
// available to the browser as soon as the pane exists. The optional iTerm2
// viewer opens in the background and cannot delay or alter the start reply.
func (s Starter) openViewed(ctx context.Context, place projects.Place, model, command string) (Started, error) {
	opened, err := tmuxview.Open(ctx, s.Launcher, place.Path, tmuxview.SessionName("session"), command)
	if err != nil {
		return Started{}, openRefusal(err, "")
	}
	return Started{ID: opened.PaneID, Backend: tmuxview.Backend, Attach: opened.Attach, Model: model}, nil
}

// unavailableTerminal names the terminal this platform can actually use.
// PlanNotRunning means iTerm2 is closed on macOS, but off macOS it means auto
// found no tmux at all (or that an impossible iTerm2 setting was carried here).
// Turning both into terminal_closed used to tell a Linux user to open iTerm2
// on a Mac.
func unavailableTerminal(choice projects.TerminalChoice, goos string) StartRefusal {
	if goos == "darwin" {
		// StartPoints.appName: the name as a person says it. This daemon does
		// not ask Launch Services for the display name; iTerm2's is its name.
		return StartRefusal{Status: http.StatusConflict, Code: "terminal_closed",
			Message: "iTerm2 is not running, and this will not launch it for you. Open it on the machine and try again.",
			App:     "iTerm2"}
	}
	if choice.NamesITerm() {
		return StartRefusal{Status: http.StatusConflict, Code: "terminal_unsupported",
			Message: "iTerm2 is selected for new sessions, but " + goos + " has no iTerm2. Choose tmux in Settings."}
	}
	return StartRefusal{Status: http.StatusConflict, Code: "terminal_unsupported",
		Message: "tmux is not installed on this machine. Install tmux and try again."}
}

// Resume is StartPoints.resume(_:sessionID:assistant:): the conversation has to
// be one this machine lists for that place right now, and then it is a start
// with one more flag.
//
// The Swift app also accepts a conversation proven by a terminal schedule run
// (Orchestrator.scheduledResumeTitle) and remembers the resumed title for the
// new terminal (CodexNaming.rememberResumedTitle). This daemon has neither
// record, so a conversation off the ordinary list is the only one it resumes.
//
// A conversation with a recorded squad launch resumes its original immutable
// snapshot. A legacy conversation without that record uses persona as before.
func (s Starter) Resume(ctx context.Context, place projects.Place, sessionID, assistant, persona string) (Started, error) {
	id, ok := projects.SessionName(sessionID)
	if !ok {
		return Started{}, notFound("No conversation named that")
	}
	found := false
	if s.VerifyPast != nil {
		var err error
		found, err = s.VerifyPast(ctx, place, assistant, id)
		if err != nil {
			return Started{}, err
		}
	} else {
		for _, p := range s.Past(ctx, place, assistant) {
			if p.ID == id {
				found = true
				break
			}
		}
	}
	if !found {
		return Started{}, notFound("No conversation named that")
	}
	return s.Start(ctx, place, assistant, "", id, persona)
}

// ResumeRecorded is Resume for a conversation this daemon itself recorded —
// an archived one (docs/session-archive.md) — which is admitted when its
// transcript is on disk even after it has fallen off the past list. That
// list stops at the newest few hundred conversations of a directory, and a
// conversation archived months ago in a busy one is well past it.
func (s Starter) ResumeRecorded(ctx context.Context, place projects.Place, sessionID, assistant, persona string) (Started, error) {
	id, ok := projects.SessionName(sessionID)
	if !ok {
		return Started{}, notFound("No conversation named that")
	}
	if s.Recorded == nil || !s.Recorded(place, assistant, id) {
		return s.Resume(ctx, place, id, assistant, persona)
	}
	return s.Start(ctx, place, assistant, "", id, persona)
}

// openRefusal is the Swift mapping from a terminal failure to a refusal:
// 501 for a platform that cannot open that terminal at all, 502 otherwise.
func openRefusal(err error, app string) StartRefusal {
	var unsupported terminal.Unsupported
	if errors.As(err, &unsupported) {
		return StartRefusal{Status: http.StatusNotImplemented, Code: "capability_unavailable", Message: err.Error()}
	}
	var failure terminal.Failure
	if errors.As(err, &failure) && failure.Attention && app != "" {
		return StartRefusal{Status: http.StatusBadGateway, Code: "iterm_attention_required",
			Message: failure.Message, App: app}
	}
	return StartRefusal{Status: http.StatusBadGateway, Code: "terminal_io_failed", Message: err.Error()}
}

func placeIsDirectory(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// chooseTerminalPlan asks only what the configured terminal choice can branch
// on, and probes iTerm2 and tmux in parallel when auto needs both.
func (s Starter) chooseTerminalPlan(ctx context.Context) (projects.TerminalChoice, projects.PlanKind) {
	choice := s.Terminal()
	var itermOpen bool
	var reach projects.TmuxReach
	switch choice {
	case projects.TerminalTmux:
		reach = projects.TmuxReach(s.Launcher.TmuxReach(ctx))
	case projects.TerminalITermNative:
		itermOpen, _ = s.Launcher.ITermRunning(ctx)
	case projects.TerminalITerm:
		itermOpen, _ = s.Launcher.ITermRunning(ctx)
		if itermOpen {
			reach = projects.TmuxReach(s.Launcher.TmuxReach(ctx))
		}
	default:
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			itermOpen, _ = s.Launcher.ITermRunning(ctx)
		}()
		go func() {
			defer wg.Done()
			reach = projects.TmuxReach(s.Launcher.TmuxReach(ctx))
		}()
		wg.Wait()
	}
	return choice, projects.ChoosePlan(choice, itermOpen, reach)
}
