package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app/tmuxview"
	personas "github.com/sainteye/clawdline/internal/domain/persona"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// The hand-over routes (broker-design B8; the dispatch role contract in this
// machine's dispatch policy):
//
//   - a **handoff** continues an existing line of work in a new session: the
//     sender writes a package, and the receiver is told to walk its
//     REFERENCES, answer its VERIFICATION and continue from its OPEN THREADS;
//   - a **Root Assignment** opens an ordinary, independently owned root for a
//     new Feature, briefed with only an objective, scope, constraints,
//     references and acceptance — and nothing that makes it anybody's child:
//     no secret, no timeout, no result, no parent, no landing.
//
// Both open a tab and type one line into it, and both type that line at most
// once: the attempt is recorded before the keystroke, and a broker that died
// between the two finds the attempt and does not type again (the Swift app's
// O5: "Root Assignment was typed into the same root twice").

// --- opening a session --------------------------------------------------------

// openedSession is a tab this broker opened for somebody who is not its child.
type openedSession struct {
	TerminalID string `json:"terminal_id"`
	Backend    string `json:"backend"`
	OpenedAt   int64  `json:"opened_at"`
	// AutoCompactWindow is the window a Claude session was opened with, 0
	// for none; null for Codex, which is never given one, and on a record
	// from before it was kept (compact.go).
	AutoCompactWindow *int64 `json:"auto_compact_window"`
}

// openSession opens a new session running assistant in cwd, in a tmux session
// of its own named name, or an iTerm2 tab — whichever the machine's terminal
// setting and what is running choose, exactly as a child's tab is chosen.
// addDirs are the directories outside cwd the session is told it may read;
// persona is the built-in persona it is launched as, "" for none.
func (b *Broker) openSession(ctx context.Context, cwd, name, assistant, model, persona string, addDirs []string) (openedSession, error) {
	if err := outside(); err != nil {
		return openedSession{}, err
	}
	if model == "" && b.DefaultModel != nil {
		model = b.DefaultModel(assistant)
	}
	if assistant == projects.AssistantGrok {
		if b.OpenOwnedSessionFor == nil {
			return openedSession{}, errors.New("grok session host unavailable")
		}
		row, err := b.OpenOwnedSessionFor(ctx, cwd, name, model, persona, addDirs, assistant)
		if err != nil {
			return openedSession{}, err
		}
		return openedSession{TerminalID: row.ID, Backend: string(row.Backend), OpenedAt: b.now().Unix()}, nil
	}
	if assistant == projects.AssistantAntigravity {
		if b.OpenOwnedSession == nil {
			return openedSession{}, errors.New("antigravity session host unavailable")
		}
		s, err := b.OpenOwnedSession(ctx, cwd, name, model, persona, addDirs)
		if err != nil {
			return openedSession{}, err
		}
		return openedSession{TerminalID: s.ID, Backend: string(s.Backend), OpenedAt: b.now().Unix()}, nil
	}
	if b.Launcher == nil {
		return openedSession{}, errors.New("this daemon cannot open a terminal")
	}
	effort := ""
	if assistant == projects.AssistantCodex && b.DefaultReasoningEffort != nil {
		effort = b.DefaultReasoningEffort(assistant)
	}
	preflightPersona := persona
	if b.ResolveSquadSnapshot != nil && persona != "" {
		preflightPersona = ""
	}
	memory := b.memoryFor(cwd)
	preparedWorkflow, err := b.prepareWorkflow(ctx, cwd, "")
	if err != nil {
		return openedSession{}, err
	}
	workflowOpened := false
	defer func() {
		if !workflowOpened {
			preparedWorkflow.Fail(ctx)
		}
	}()
	integrations := ""
	if b.PrepareWorkflowForAudience != nil || b.PrepareWorkflow != nil {
		integrations = preparedWorkflow.Text
	} else {
		integrations, err = b.integrationInstructions(ctx, cwd)
	}
	if err != nil {
		return openedSession{}, err
	}
	launch, err := projects.Admit(projects.LaunchRequest{ProjectRoot: cwd, Assistant: assistant, Model: model, ReasoningEffort: effort,
		Language: b.SessionLanguage(assistant), Persona: preflightPersona, PersonaDir: b.PersonaDir(), Memory: memory, IntegrationInstructions: integrations})
	if err != nil {
		return openedSession{}, err
	}
	prepared, err := b.prepareSquadLaunch(ctx, persona, cwd, nil)
	if err != nil {
		return openedSession{}, err
	}
	if prepared.files.PromptPath != "" {
		launch, err = projects.Admit(projects.LaunchRequest{ProjectRoot: cwd, Assistant: assistant, Model: model, ReasoningEffort: effort,
			Language: b.SessionLanguage(assistant), Persona: persona,
			SquadPromptPath: prepared.files.PromptPath, Memory: memory, IntegrationInstructions: integrations})
		if err != nil {
			_ = b.Store.FailSquadLaunch(ctx, prepared.launch.ID)
			return openedSession{}, err
		}
	}
	args := append([]string{}, launch.Arguments...)
	for _, dir := range addDirs {
		args = append(args, "--add-dir", projects.ShellQuoted(dir))
	}
	// The same answer a child's launch carries: Codex asks whether to trust
	// the directory before it draws anything, and a session nobody can type
	// into is a hand-over nobody receives (trustArgs).
	args = append(args, trustArgs(launch.Assistant, cwd)...)
	args = append(args, projects.UpdateCheckArgs(launch.Assistant)...)
	// Claude Code has no such flag, so the answer is recorded where Claude
	// Code keeps it — for the project folder a session was asked for, never a
	// child's disposable checkout (projects.TrustClaudeProject). A folder that
	// could not be recorded still opens: its dialog is then what the briefing
	// reports, as it was before.
	if launch.Assistant == projects.AssistantClaude && b.TrustClaudeProject != nil {
		if err := b.TrustClaudeProject(cwd); err != nil {
			log.Printf("broker: %s was not recorded as a folder Claude Code trusts: %v", cwd, err)
		}
		// Each --add-dir folder is a package this broker wrote, one per
		// handoff, root assignment or remote task under a root it owns.
		// Claude Code 2.1.329 asks "Adding a new directory … trust?" for it,
		// with "No, exit" selected, before the composer exists, so a handoff
		// line can never arrive (2026-11-20). Trusting the owning root once
		// covers every package below it, as Claude Code reads trust; a folder
		// outside this broker's own state is never recorded.
		for _, root := range packageRoots(b.Dir, addDirs) {
			if err := b.TrustClaudeProject(root); err != nil {
				log.Printf("broker: %s was not recorded as a folder Claude Code trusts: %v", root, err)
			}
		}
	}
	// A session this broker opens is started with the machine's compaction
	// window, as a child is; nobody's task names one here.
	window := b.autoCompactFor(launch.Assistant, nil)
	set := autoCompactEnv(window)
	if prepared.files.PromptPath != "" {
		set = append(set, prepared.files.PrivateEnv())
	}
	command := preparedWorkflow.Wrap(envPrefix(launch.Assistant, set) +
		strings.Join(append([]string{launch.Assistant}, args...), " "))

	if b.Lanes != nil {
		release, err := b.Lanes.Acquire(ctx, "open:"+name)
		if err != nil {
			if prepared.launch.ID != "" {
				_ = b.Store.FailSquadLaunch(ctx, prepared.launch.ID)
			}
			return openedSession{}, refuseWith(http.StatusTooManyRequests, "terminal_busy",
				"This machine already has as many terminal writes in hand as it admits; nothing was opened.",
				map[string]any{"retry_after": 5})
		}
		defer release()
	}
	itermOpen, _ := b.Launcher.ITermRunning(ctx)
	reach := projects.TmuxReach(b.Launcher.TmuxReach(ctx))
	choice := projects.TerminalAuto
	if b.Terminal != nil {
		choice = b.Terminal()
	}
	plan := projects.ChoosePlan(choice, itermOpen, reach)
	out := openedSession{AutoCompactWindow: window}
	switch plan {
	case projects.PlanITerm:
		out.TerminalID, err = b.Launcher.NewITermTab(ctx, "cd "+projects.ShellQuoted(cwd)+" && "+command)
		out.Backend = "iterm"
	case projects.PlanTmux, projects.PlanTmuxDetached:
		out.TerminalID, err = b.Launcher.NewTmuxSession(ctx, cwd, name, command)
		out.Backend = "tmux"
	case projects.PlanITermTmux:
		var viewed tmuxview.Opened
		viewed, err = tmuxview.Open(ctx, b.Launcher, cwd, name, command)
		out.TerminalID, out.Backend = viewed.PaneID, tmuxview.Backend
	default:
		err = terminal.Failure{Message: (childPlan{kind: plan, choice: choice, reach: reach}).failure(runtime.GOOS)}
	}
	if err != nil {
		if prepared.launch.ID != "" {
			_ = b.Store.FailSquadLaunch(ctx, prepared.launch.ID)
		}
		return openedSession{}, err
	}
	b.recordSquadTerminal(ctx, prepared, out.TerminalID)
	workflowOpened = true
	if err := preparedWorkflow.Record(ctx, out.TerminalID); err != nil {
		log.Printf("workflow terminal binding pending recovery: %v", err)
	}
	out.OpenedAt = b.now().Unix()
	return out, nil
}

// waitComposer waits, at most within, for the session in terminalID to be an
// assistant drawing a composer — never a dialog (composer.go). Which composer
// it is waiting for is the assistant the session was opened with: the two CLIs
// draw different ones, and asking a Codex session for Claude Code's is waiting
// for something it never draws.
func (b *Broker) waitComposer(ctx context.Context, terminalID, assistant string, within time.Duration) (session.Session, error) {
	deadline := b.now().Add(within)
	var last error
	for b.now().Before(deadline) {
		if s, ok := b.sessionByTerminal(ctx, terminalID); ok && s.IsAssistant() {
			ready, why := b.composerReady(ctx, terminalID, assistant)
			if ready {
				return s, nil
			}
			if why != nil {
				last = why
			}
		}
		select {
		case <-ctx.Done():
			return session.Session{}, ctx.Err()
		case <-time.After(b.screenReadEvery()):
		}
	}
	if last == nil {
		last = errors.New("the session did not reach a prompt")
	}
	return session.Session{}, last
}

// composerWait is how long a new session has to draw a prompt before the line
// meant for it is recorded as not typed.
const composerWait = 150 * time.Second

// sessionName is the tmux session a hand-over opens: its kind and eight hex
// of its id, like a child's.
func sessionName(kind, id string) string {
	short := id
	if len(short) > 8 {
		short = short[:8]
	}
	return "clawdline-" + kind + "-" + short
}

var uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// --- handoffs -----------------------------------------------------------------

// Handoff states, the Swift app's (Orchestrator.swift:1127-1131).
const (
	HandoffOpening     = "opening"
	HandoffDelivered   = "delivered"
	HandoffSpawnFailed = "spawn_failed"
)

// HandoffRequest is the closed body of POST /v1/orchestrator/handoffs.
type HandoffRequest struct {
	ID          string `json:"handoff_id"`
	ProjectDir  string `json:"project_dir"`
	Assistant   string `json:"assistant"`
	Model       string `json:"model"`
	Title       string `json:"title"`
	FromSession string `json:"from_session"`
	// Plain is the sender's word that this is a plain handoff and not the
	// machine role's succession. Only the JSON value true is that word. The
	// word is still asked for although succession is not implemented: the
	// sender is saying what it means, and a build that gains succession must
	// not inherit a pile of handoffs that never said.
	Plain *bool `json:"coordinator_plain_handoff"`
	// Milestone says handoff.md is a milestone summary (milestone.go): it is
	// checked before anything opens, and the daemon writes obligations.md.
	Milestone *bool `json:"milestone,omitempty"`
	// Summary lets sandboxed callers upload a milestone instead of writing
	// outside their workspace. Nil retains the prewritten-package protocol.
	Summary *string `json:"summary,omitempty"`
}

// Handoff is one handoff as this broker keeps it.
type Handoff struct {
	ID          string `json:"handoff_id"`
	State       string `json:"state"`
	ProjectDir  string `json:"project_dir"`
	Dir         string `json:"dir"`
	Title       string `json:"title,omitempty"`
	FromSession string `json:"from_session"`
	// BoardItems is the open work owned by the sender in this Project when the
	// handoff was opened. Later assignments are not part of this handoff.
	BoardItems    []string              `json:"board_items,omitempty"`
	SessionBoards *handoffSessionBoards `json:"session_boards,omitempty"`
	// BoardTransferredAt is set with the ownership writes, once the receiver
	// has a conversation id and has begun reading the handoff.
	BoardTransferredAt int64          `json:"board_transferred_at,omitempty"`
	FromTerm           string         `json:"from_terminal,omitempty"`
	Plain              bool           `json:"coordinator_plain_handoff"`
	Assistant          string         `json:"assistant"`
	Model              string         `json:"model,omitempty"`
	CreatedAt          int64          `json:"created"`
	Opened             *openedSession `json:"opened,omitempty"`
	// TypeAttemptedAt is recorded before the line is typed, and is the reason
	// it is never typed twice. DeliveredAt is when it was typed into a
	// composer: typed, not read — the receipt that it was read is the
	// receiver's first turn, which the session list shows.
	TypeAttemptedAt int64  `json:"type_attempted_at,omitempty"`
	DeliveredAt     int64  `json:"delivered_at,omitempty"`
	Failure         string `json:"failure,omitempty"`
	// Receipt is what the sender was told, once.
	Receipt string `json:"receipt,omitempty"`
	// Milestone is a handoff whose package passed CheckMilestoneSummary.
	Milestone bool `json:"milestone,omitempty"`
	// Carried is the sender's child tasks obligations.md named: running,
	// unacknowledged or owed a landing. They stay the sender's.
	Carried []string `json:"carried_tasks,omitempty"`
	// Receiver is the receiving Session's conversation, once it has one.
	Receiver string `json:"receiver_session,omitempty"`
	// PackageRemovedAt is when the package directory was removed, 24 hours
	// after the handoff ended (handoff_retention.go). Its files are gone.
	PackageRemovedAt int64 `json:"package_removed_at,omitempty"`
}

// Handoff limits, the Swift app's (OrchestratorHandoffSender.swift:42-98).
const (
	handoffTitleLimit = 200
	handoffFromLimit  = 200
	// handoffListLimit is the most rows one read of the list answers.
	handoffListLimit = 200
)

// HandoffRoot is where handoff packages are written: beside the task
// directories, never inside one.
func (b *Broker) HandoffRoot() string { return filepath.Join(b.Dir, "handoffs") }

// HandoffLine is the one line typed into the receiver (Orchestrator.swift:3252).
func HandoffLine(path string) string {
	return "You are picking up a Clawdline handoff. Read " + path + " before anything else and follow it: " +
		"walk its REFERENCES, answer its VERIFICATION questions from those sources, say plainly what you could " +
		"not reach, then continue from OPEN THREADS."
}

func badHandoff(message string) error {
	return refuse(http.StatusUnprocessableEntity, "bad_task", message)
}

func badHandoffRaw(message string) error {
	return refuseRaw(http.StatusUnprocessableEntity, "bad_task", message)
}

// OpenHandoff is the route. The order of the refusals is the Swift app's, so a
// caller correcting one at a time meets them in the same sequence.
// handoffSender is the one live terminal handing its work over. A Bot's own
// agent has no terminal and no Session work to hand over; it opens a Root
// with its dispatch_work tool instead.
func (b *Broker) handoffSender(ctx context.Context, from string) (session.Session, error) {
	sender, err := b.terminalFor(ctx, from, "")
	var ref Refusal
	if err == nil || !errors.As(err, &ref) {
		return sender, err
	}
	switch ref.Code {
	case "conversation_not_found":
		if _, bot := b.botCaller(ctx, from); bot {
			return session.Session{}, refuse(http.StatusConflict, "sender_is_bot",
				"That conversation is a Bot's own agent, which has no Session work to hand over. "+
					"Open the Root with the Bot's dispatch_work tool in Root mode; its delivery arrives in the Bot's chat.")
		}
		return session.Session{}, refuse(http.StatusNotFound, "sender_not_found",
			"No live session is bound to that conversation id; a handoff is sent by a session that is here.")
	case "conversation_ambiguous":
		return session.Session{}, refuse(http.StatusConflict, "sender_ambiguous",
			"More than one live session claims that conversation id; none was chosen.")
	}
	return session.Session{}, err
}

func (b *Broker) OpenHandoff(ctx context.Context, req HandoffRequest) (Handoff, bool, error) {
	if len(req.ID) != 36 || !uuidShape.MatchString(req.ID) {
		return Handoff{}, false, badHandoff("handoff_id must be a lowercase UUID.")
	}
	// A handoff that exists is answered as it is: a resend is not a second
	// handoff, and nothing about the sender is asked again.
	if o, err := b.Store.ReadOpened(ctx, store.TableHandoffs, req.ID); err == nil {
		h, derr := decodeHandoff(o)
		if derr != nil {
			return Handoff{}, false, derr
		}
		return h, true, nil
	} else if !errors.Is(err, store.ErrNoOpened) {
		return Handoff{}, false, storeError(err)
	}

	from := strings.TrimSpace(req.FromSession)
	switch {
	case from == "":
		return Handoff{}, false, refuse(http.StatusBadRequest, "from_session_required",
			"from_session is required: the conversation id of the session handing its work over.")
	case utf8.RuneCountInString(from) > handoffFromLimit:
		return Handoff{}, false, refuse(http.StatusBadRequest, "from_session_invalid",
			"from_session is at most 200 characters.")
	}
	sender, err := b.handoffSender(ctx, from)
	if err != nil {
		return Handoff{}, false, err
	}
	// A plain handoff from the role's holder would leave the crown behind
	// with nobody under it. Succession — moving the crown with the work — is
	// what would answer that, and this daemon does not have it: the refusal
	// says so plainly rather than naming a route that answers 501 (remedy.go).
	rec, status, err := b.Store.Coordinator(ctx)
	switch {
	case err != nil:
		return Handoff{}, false, refuseWith(http.StatusConflict, "coordinator_store_unreadable",
			"Whether the sender holds the machine role could not be read; nothing was opened.",
			map[string]any{"cause": err.Error()})
	case status == store.CoordinatorCorrupt || status == store.CoordinatorUnsupported:
		return Handoff{}, false, refuse(http.StatusConflict, "coordinator_store_unreadable",
			"The machine role is stored in a form this daemon cannot read; nothing was opened.")
	case rec != nil && rec.ConversationID == from:
		return Handoff{}, false, refuseWith(http.StatusConflict, "succession_required",
			"The sender holds the machine role, and a plain handoff would leave the role behind with nobody "+
				"under it. Moving the role with the work is not something this daemon can do; the remediation "+
				"in this refusal says what is missing and what can be done instead.",
			withRemedy(map[string]any{"coordinator_id": rec.ID, "expected_generation": rec.Generation,
				"sender_session_id": from}, "succession_required"))
	}
	if err := b.admitDispatch(); err != nil {
		return Handoff{}, false, err
	}
	refund := true
	defer func() {
		if refund {
			b.refundDispatch()
		}
	}()

	if req.Plain == nil || !*req.Plain {
		return Handoff{}, false, badHandoff("coordinator_plain_handoff must be the JSON value true.")
	}
	project := filepath.Clean(strings.TrimSpace(req.ProjectDir))
	if !filepath.IsAbs(project) || !dirExists(project) {
		return Handoff{}, false, badHandoff("project_dir must be an absolute path to an existing directory.")
	}
	assistant := strings.TrimSpace(req.Assistant)
	if assistant == "" {
		assistant = "claude"
	}
	if !session.KnownAssistant(assistant) {
		return Handoff{}, false, badHandoff("assistant must be claude, codex, antigravity or grok.")
	}
	model := strings.TrimSpace(req.Model)
	if model != "" && !modelName(model) {
		return Handoff{}, false, badHandoff("model must be a model name: lower-case letters, digits, . _ -, at most 64 characters.")
	}
	title := strings.TrimSpace(req.Title)
	if utf8.RuneCountInString(title) > handoffTitleLimit {
		return Handoff{}, false, badHandoff("title is at most 200 characters.")
	}
	dir := filepath.Join(b.HandoffRoot(), req.ID)
	pkg := filepath.Join(dir, "handoff.md")
	if req.Summary != nil {
		if req.Milestone == nil || !*req.Milestone {
			return Handoff{}, false, refuse(http.StatusUnprocessableEntity, "bad_milestone_summary",
				"An uploaded summary requires milestone: true; nothing was opened.")
		}
		if problems := CheckMilestoneSummary([]byte(*req.Summary)); len(problems) > 0 {
			return Handoff{}, false, refuseWith(http.StatusUnprocessableEntity, "bad_milestone_summary",
				"The uploaded milestone summary is invalid; nothing was opened.", map[string]any{"problems": problems})
		}
		if err := b.writeHandoffSummary(req.ID, []byte(*req.Summary)); err != nil {
			return Handoff{}, false, err
		}
	}
	if info, err := os.Lstat(pkg); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return Handoff{}, false, refuseRawWith(http.StatusUnprocessableEntity, "bad_task",
			"Write the handoff package first: "+pkg+
				" must be a non-empty regular file (REFERENCES, VERIFICATION, OPEN THREADS). Then send the same request again.",
			withRemedy(map[string]any{"package": pkg, "handoff_id": req.ID, "project_dir": project,
				"from_session": from, "coordinator_plain_handoff": true}, "bad_task"))
	}

	milestone := req.Milestone != nil && *req.Milestone
	if milestone {
		data, err := readBounded(pkg, MilestoneSummaryLimit+1)
		if err != nil {
			return Handoff{}, false, badHandoffRaw("The milestone summary " + pkg + " could not be read: " + err.Error())
		}
		if problems := CheckMilestoneSummary(data); len(problems) > 0 {
			return Handoff{}, false, refuseRawWith(http.StatusUnprocessableEntity, "bad_milestone_summary",
				fmt.Sprintf("%s is not a milestone summary (%d problems). It needs the sections %s, at most %d bytes, "+
					"evidence as links, and no credential or conversation text. Fix it and send the same request again.",
					pkg, len(problems), strings.Join(MilestoneSections, ", "), MilestoneSummaryLimit),
				map[string]any{"package": pkg, "problems": problems})
		}
	}

	now := b.now()
	h := Handoff{
		ID: req.ID, State: HandoffOpening, ProjectDir: project, Dir: dir, Title: title,
		FromSession: from, FromTerm: sender.ID, Plain: true, Assistant: assistant, Model: model, CreatedAt: now.Unix(),
		Milestone: milestone,
	}
	if h.SessionBoards, err = b.captureHandoffSessionBoards(ctx, sender, project); err != nil {
		return Handoff{}, false, storeError(err)
	}
	items, _, err := b.Store.WorkV2ItemsPage(ctx, "", from, "open", "", 0, "", store.WorkV2OpenLimit)
	if err != nil {
		return Handoff{}, false, storeError(err)
	}
	for _, item := range items {
		if filepath.Clean(item.ProjectPath) == project {
			h.BoardItems = append(h.BoardItems, item.ID)
		}
	}
	if milestone {
		obligations := b.gatherMilestoneObligations(ctx, from, h.BoardItems)
		if err := writeMilestoneObligations(dir, renderMilestoneObligations(from, obligations)); err != nil {
			return Handoff{}, false, refuse(http.StatusInternalServerError, "handoff_package_unwritable",
				"obligations.md could not be written beside the summary; nothing was opened.")
		}
		h.Carried = obligations.Carried()
	}
	if err := b.createOpened(ctx, store.TableHandoffs, h.ID, h.State, h, "handoff.opening", now); err != nil {
		if errors.Is(err, store.ErrOpenedExists) {
			if o, rerr := b.Store.ReadOpened(ctx, store.TableHandoffs, req.ID); rerr == nil {
				if replay, derr := decodeHandoff(o); derr == nil {
					return replay, true, nil
				}
			}
		}
		return Handoff{}, false, storeError(err)
	}
	refund = false

	// A handoff carries no persona in this version: the receiver continues
	// the sender's work, whatever the sender was launched as.
	opened, openErr := b.openSession(ctx, project, sessionName("handoff", h.ID), assistant, model, "", []string{dir})
	if openErr != nil {
		var ref Refusal
		if errors.As(openErr, &ref) {
			_, _ = b.updateHandoff(ctx, h.ID, "handoff.spawn_failed", func(x *Handoff) {
				x.State, x.Failure = HandoffSpawnFailed, ref.Message
			})
			return Handoff{}, false, ref
		}
		out, _ := b.updateHandoff(ctx, h.ID, "handoff.spawn_failed", func(x *Handoff) {
			x.State, x.Failure = HandoffSpawnFailed, openErr.Error()
		})
		b.handoffReceipt(ctx, out)
		return out, false, nil
	}
	h, _ = b.updateHandoff(ctx, h.ID, "handoff.opened", func(x *Handoff) { x.Opened = &opened })

	line := HandoffLine(pkg)
	if milestone {
		line = MilestoneHandoffLine(dir)
	}
	typed := b.typeOnce(ctx, opened.TerminalID, assistant, line, func(receiver session.Session) error {
		if h.SessionBoards != nil && !b.pinHandoffSessionBoardReceiver(h.SessionBoards, receiver, h.Assistant) {
			return errors.New("handoff_receiver_unverified")
		}
		_, err := b.updateHandoff(ctx, h.ID, "handoff.typing", func(x *Handoff) {
			x.TypeAttemptedAt, x.SessionBoards = b.now().Unix(), h.SessionBoards
		})
		return err
	})
	if typed != nil {
		h, _ = b.updateHandoff(ctx, h.ID, "handoff.spawn_failed", func(x *Handoff) {
			x.State, x.Failure = HandoffSpawnFailed, typed.Error()
		})
	} else {
		h, _ = b.updateHandoff(ctx, h.ID, "handoff.delivered", func(x *Handoff) {
			x.State, x.DeliveredAt = HandoffDelivered, b.now().Unix()
		})
	}
	b.handoffReceipt(ctx, h)
	return h, false, nil
}

// typeOnce waits for a composer, records the attempt, then types — the
// attempt is durable before the keystroke, so it is never made twice.
func (b *Broker) typeOnce(ctx context.Context, terminalID, assistant, line string, attempt func(session.Session) error) error {
	receiver, err := b.waitComposer(ctx, terminalID, assistant, composerWait)
	if err != nil {
		return err
	}
	if err := attempt(receiver); err != nil {
		return err
	}
	return b.typeLine(ctx, terminalID, line)
}

// handoffReceipt tells the sender, once, whether the receiver was given the
// line: the Swift app's `handoff_receipt` notice, in its envelope.
func (b *Broker) handoffReceipt(ctx context.Context, h Handoff) {
	if h.FromTerm == "" || b.Type == nil {
		return
	}
	state, body := "picked_up", "The handoff line was typed into the receiver's composer."
	if h.State != HandoffDelivered {
		state, body = "first_line_failed", "The receiver was not given the handoff line: "+h.Failure
	}
	notice := map[string]any{
		"protocol": NoticeProtocol, "version": NoticeVersion, "kind": "handoff_receipt", "audience": "source",
		"handoff_id": h.ID, "assistant": h.Assistant, "project_dir": h.ProjectDir, "state": state, "body": body,
	}
	if h.Title != "" {
		notice["title"] = h.Title
	}
	encoded, err := json.Marshal(notice)
	if err != nil || strings.ContainsAny(string(encoded), "\n\r") {
		return
	}
	payload, _ := json.Marshal(messageEffect{Target: h.FromTerm, Source: "clawdline", Accepted: b.now().Unix(),
		Wire: "<clawdline-notice>" + string(encoded) + "</clawdline-notice>"})
	accepted, _ := json.Marshal(map[string]any{"handoff": h.ID, "state": state})
	ids, err := b.Store.RecordIntent(ctx,
		[]store.Event{{Kind: "handoff.receipt", Subject: h.ID, Payload: accepted}},
		[]store.Effect{{Kind: EffectHandoffReceipt, Subject: h.FromTerm, Payload: payload}})
	if err != nil {
		return
	}
	outcome := ""
	for _, res := range b.runRecorded(ctx, ids) {
		outcome = res.outcome
	}
	_, _ = b.updateHandoff(ctx, h.ID, "handoff.receipt."+state, func(x *Handoff) { x.Receipt = state + ": " + outcome })
}

// EffectHandoffReceipt types the handoff receipt into its sender. It is the
// message effect's handler under a name of its own, so a count of receipts is
// not a count of messages.
const EffectHandoffReceipt = "handoff.receipt"

func init() {
	effectHandlers[EffectHandoffReceipt] = effectHandler{idempotent: false, run: runMessage}
}

// Handoffs is the newest handoffs first.
func (b *Broker) Handoffs(ctx context.Context) ([]Handoff, error) {
	rows, err := b.Store.ListOpened(ctx, store.TableHandoffs, handoffListLimit)
	if err != nil {
		return nil, storeError(err)
	}
	out := make([]Handoff, 0, len(rows))
	for _, o := range rows {
		if h, err := decodeHandoff(o); err == nil {
			out = append(out, h)
		}
	}
	return out, nil
}

// HandoffByID reads one handoff.
func (b *Broker) HandoffByID(ctx context.Context, id string) (Handoff, error) {
	o, err := b.Store.ReadOpened(ctx, store.TableHandoffs, id)
	if errors.Is(err, store.ErrNoOpened) {
		return Handoff{}, refuse(http.StatusNotFound, "not_found", "No handoff named that.")
	}
	if err != nil {
		return Handoff{}, storeError(err)
	}
	return decodeHandoff(o)
}

func decodeHandoff(o store.Opened) (Handoff, error) {
	var h Handoff
	if err := json.Unmarshal(o.Record, &h); err != nil {
		return Handoff{}, refuseWith(http.StatusConflict, "handoff_unreadable",
			"A handoff with this id is stored and cannot be read; nothing was changed.",
			map[string]any{"handoff_id": o.ID, "cause": err.Error()})
	}
	return h, nil
}

func (b *Broker) updateHandoff(ctx context.Context, id, kind string, change func(*Handoff)) (Handoff, error) {
	var out Handoff
	_, err := b.Store.UpdateOpened(ctx, store.TableHandoffs, id, func(o store.Opened) (*store.Opened, []store.Event, error) {
		h, err := decodeHandoff(o)
		if err != nil {
			return nil, nil, err
		}
		change(&h)
		out = h
		body, _ := json.Marshal(h)
		payload, _ := json.Marshal(map[string]any{"handoff": id, "state": h.State})
		return &store.Opened{ID: id, State: h.State, Record: body, CreatedAt: o.CreatedAt, UpdatedAt: b.now()},
			[]store.Event{{Kind: kind, Subject: id, Payload: payload}}, nil
	})
	return out, err
}

func (b *Broker) createOpened(ctx context.Context, table, id, state string, record any, kind string, now time.Time) error {
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"id": id, "state": state})
	return b.Store.CreateOpened(ctx, table, store.Opened{ID: id, State: state, Record: body, CreatedAt: now, UpdatedAt: now},
		[]store.Event{{Kind: kind, Subject: id, Payload: payload}})
}

// --- Root Assignments -----------------------------------------------------------

// Root Assignment states, the Swift app's (OrchestratorRootAssignmentShape.swift:23-26)
// less the three this daemon does not observe yet (`prompt_ready` is folded
// into the wait, `active` and `inactive` are a session list's reading).
const (
	AssignmentAccepted       = "accepted"
	AssignmentTerminalOpened = "terminal_opened"
	AssignmentBriefed        = "briefed"
	AssignmentFailed         = "failed"
	// AssignmentAwaitingDialog is a Feature Root whose first screen was a
	// dialog, left in its tab for a person to answer (root_dialog.go).
	AssignmentAwaitingDialog = "awaiting_dialog"
)

// ScopeRootAssignments is the receipt scope of the route (D03).
const ScopeRootAssignments = "orchestrator.root_assignments"

// Assignment is the five things a Feature Root is briefed with, and nothing
// else.
type Assignment struct {
	Objective          string `json:"objective"`
	Scope              string `json:"scope"`
	Constraints        string `json:"constraints"`
	RelevantReferences string `json:"relevant_references"`
	Acceptance         string `json:"acceptance"`
}

// RootAssignmentRequest is the closed body.
type RootAssignmentRequest struct {
	RequestID  string     `json:"request_id"`
	Assistant  string     `json:"assistant"`
	Model      string     `json:"model"`
	ProjectDir string     `json:"project_dir"`
	Label      string     `json:"label"`
	Assignment Assignment `json:"assignment"`
	// Persona is the built-in persona the Feature Root is launched as, empty
	// for none. Omitted from the JSON when empty, so the digest of a request
	// without one is the digest it had before the field existed.
	Persona string `json:"persona,omitempty"`
	// Handoff, when set, is a takeover of an in-flight Board item: the broker
	// writes a handoff pack beside ASSIGNMENT.md and the brief points to it.
	// It is in-process only, so neither the wire contract nor the digest of a
	// request changes.
	Handoff *HandoffInput `json:"-"`
	// BotOwner names the Bot that opened this Root through dispatch_work
	// mode "root" (DispatchAssistantRoot). It is ownership provenance, not
	// parentage: the Root is still nobody's child. Omitted when empty, so
	// the digest of every other request is unchanged.
	BotOwner *RootBotOwner `json:"bot_owner,omitempty"`

	assistantActor *pa.AssistantExecutionActor
}

// RootBotOwner records which Bot, turn and request opened a Root, so the
// opening Bot can be told once when the Root reports delivery.
type RootBotOwner struct {
	Fence         pa.Fence      `json:"fence"`
	TurnID        string        `json:"turn_id"`
	Command       pa.Command    `json:"command"`
	RequestHash   string        `json:"request_hash"`
	BotName       string        `json:"bot_name,omitempty"`
	BotAppearance pa.Appearance `json:"bot_appearance,omitzero"`
	BotRequestID  string        `json:"bot_request_id,omitempty"`
	BoardItemID   string        `json:"board_item_id,omitempty"`
	// DeliveredAt is when the opening Bot accepted the delivery notice; it
	// is set on the stored row only, never in a request.
	DeliveredAt int64 `json:"delivered_at,omitempty"`
}

// RootAssignment is one Feature Root as this broker keeps it. It carries no
// child lineage: no task, parent, secret, timeout, result or landing — the
// role contract says so, and a reader must be able to tell by its shape.
type RootAssignment struct {
	ID         string `json:"id"`
	RequestID  string `json:"request_id"`
	Assistant  string `json:"assistant"`
	Model      string `json:"model"`
	ProjectDir string `json:"project_dir"`
	Label      string `json:"label"`
	// AgentNamed distinguishes a Root's own task name from the Board title
	// that was used before the Root had read its assignment.
	AgentNamed bool           `json:"agent_named,omitempty"`
	State      string         `json:"state"`
	Assignment Assignment     `json:"assignment"`
	CreatedAt  int64          `json:"created_at"`
	Ownership  string         `json:"ownership"`
	Executor   *openedSession `json:"executor,omitempty"`
	BriefPath  string         `json:"brief_path"`
	Persona    string         `json:"persona,omitempty"`
	// BriefLanguage preserves the launch preference through a startup dialog.
	BriefLanguage string `json:"brief_language,omitempty"`
	// BriefAttemptedAt is durable before the keystroke (O5).
	BriefAttemptedAt int64  `json:"brief_attempted_at,omitempty"`
	BriefedAt        int64  `json:"briefed_at,omitempty"`
	Failure          string `json:"failure,omitempty"`
	// Closure is a separate receipt: briefed remains a launch state.
	Closure *RootAssignmentClosure `json:"closure,omitempty"`
	// Cleanup is a fresh, read-only projection, never stored with the row.
	Cleanup *RootCleanupEligibility `json:"cleanup,omitempty"`
	// AwaitingDialogSince is when the briefing stopped on a dialog, zero when
	// it never did (root_dialog.go).
	AwaitingDialogSince int64 `json:"awaiting_dialog_since,omitempty"`
	// BotOwner is the Bot that opened this Root, nil for every other door.
	BotOwner *RootBotOwner `json:"bot_owner,omitempty"`
}

// RootAssignmentClosure records a verified close of this assignment's exact
// executor. A forced close is recorded, but is not completion evidence.
type RootAssignmentClosure struct {
	TerminalID     string `json:"terminal_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	Method         string `json:"method"`
	Forced         bool   `json:"forced"`
	Safe           bool   `json:"safe"`
	ClosedAt       int64  `json:"closed_at"`
}

// RootCleanupEligibility keeps the independent cleanup gates visible. There
// is no aggregate deletion grant; registered resources have independent plans.
type RootCleanupEligibility struct {
	Eligible     bool   `json:"eligible"`
	Reason       string `json:"reason"`
	NextOwner    string `json:"next_owner"`
	Completion   bool   `json:"completion"`
	Owner        string `json:"owner"`
	Scratch      string `json:"scratch"`
	Preservation string `json:"preservation"`
}

// The assignment's limits, the Swift app's (Orchestrator.swift:3398-3466).
const (
	assignmentFieldLimit = 8192
	assignmentTotalLimit = 32768
	assignmentLabelLimit = 200
	assignmentListLimit  = 200
)

// AssignmentFieldLimit is the byte limit for each Root Assignment field.
func AssignmentFieldLimit() int { return assignmentFieldLimit }

// AssignmentLabelLimit is the existing byte limit for a Root's visible label.
func AssignmentLabelLimit() int { return assignmentLabelLimit }

// PersonaDir is where the daemon wrote the persona texts every launch names.
func (b *Broker) PersonaDir() string { return personas.Dir(b.Dir) }

// memoryFor is the shared memory a session launched in dir is given.
func (b *Broker) memoryFor(dir string) string {
	if b.Memory == nil {
		return ""
	}
	return b.Memory(dir)
}

// AssignmentRoot is where Feature Roots' briefs are written.
func (b *Broker) AssignmentRoot() string { return filepath.Join(b.Dir, "root-assignments") }

func badAssignment(message string) error {
	return refuse(http.StatusUnprocessableEntity, "bad_root_assignment", message)
}

func badAssignmentRaw(message string) error {
	return refuseRaw(http.StatusUnprocessableEntity, "bad_root_assignment", message)
}

// validateAssignment is the closed body's checks, in the Swift app's order.
func validateAssignment(req RootAssignmentRequest) error {
	if !uuidShape.MatchString(req.RequestID) {
		return badAssignment("request_id must be a lowercase UUID.")
	}
	if !session.KnownAssistant(req.Assistant) {
		return badAssignment("assistant must be claude, codex, antigravity or grok.")
	}
	if req.Model != "" && req.Model != "default" && !modelName(req.Model) {
		return badAssignment("model must be \"default\" or a model name.")
	}
	if !filepath.IsAbs(req.ProjectDir) || !dirExists(req.ProjectDir) {
		return badAssignment("project_dir must be an absolute path to an existing directory.")
	}
	if req.Persona != "" {
		_, builtin := personas.Known(req.Persona)
		if !builtin && !squad.ValidCustomID(req.Persona) {
			return badAssignmentRaw("persona must be one of: " + strings.Join(personas.IDs(), ", ") + ".")
		}
	}
	label := strings.TrimSpace(req.Label)
	if label == "" || len(req.Label) > assignmentLabelLimit {
		return badAssignment("label must be 1–200 bytes and not blank.")
	}
	total := 0
	for name, v := range map[string]string{
		"objective": req.Assignment.Objective, "scope": req.Assignment.Scope,
		"constraints": req.Assignment.Constraints, "relevant_references": req.Assignment.RelevantReferences,
		"acceptance": req.Assignment.Acceptance,
	} {
		if strings.TrimSpace(v) == "" || len(v) > assignmentFieldLimit || strings.ContainsRune(v, 0) {
			return badAssignmentRaw("assignment." + name + " must be 1–8192 bytes, not blank, with no NUL.")
		}
		total += len(v)
	}
	if total > assignmentTotalLimit {
		return badAssignment("The assignment is at most 32768 bytes altogether.")
	}
	return nil
}

// AssignmentBrief is the file a Feature Root is told to read first.
//
// Every brief ends in HOW TO WORK: the guide part that is its whole ordinary
// path. Investigation and implementation stay with the owning Session by
// default; a child is a deliberate exception with a concrete reason.
//
// With a persona, a PERSONA section names it and the file its definition is
// in: the session was launched with that file already in its system prompt,
// and the section says so where the rest of its brief is.
func AssignmentBrief(id string, a Assignment, persona, personaFile string, language ...string) string {
	tag := "en"
	if len(language) != 0 {
		tag = language[0]
	}
	var sb strings.Builder
	sb.WriteString(productcopy.BoardInstruction(tag, "root_intro", map[string]string{"id": id}))
	for _, s := range []struct{ head, body string }{
		{"OBJECTIVE", a.Objective}, {"SCOPE", a.Scope}, {"CONSTRAINTS", a.Constraints},
		{"RELEVANT REFERENCES", a.RelevantReferences}, {"ACCEPTANCE", a.Acceptance},
	} {
		sb.WriteString(s.head + "\n" + strings.TrimSpace(s.body) + "\n\n")
	}
	sb.WriteString(productcopy.BoardInstruction(tag, "root_work", nil) + "\n\n")
	if p, ok := personas.Known(persona); ok {
		sb.WriteString(productcopy.BoardInstruction(tag, "root_persona", map[string]string{"name": p.Name.En, "id": p.ID, "path": personaFile}))
	}
	return sb.String()
}

// withHandoff puts the HANDOFF section before OBJECTIVE, so it is the first
// thing the Feature Root reads after who it is.
func withHandoff(brief, section string) string {
	return strings.Replace(brief, "\nOBJECTIVE\n", "\n"+section+"OBJECTIVE\n", 1)
}

// AssignmentLine is the one line typed into the Feature Root. The five
// sections are in the file it names rather than typed: a multi-line paste is
// the terminal write most likely to be split by a composer, and a Feature Root
// briefed with half its acceptance is worse than one told where the whole of
// it is.
func AssignmentLine(id, path string, language ...string) string {
	tag := "en"
	if len(language) != 0 {
		tag = language[0]
	}
	return productcopy.BoardInstruction(tag, "root_line", map[string]string{"id": id, "path": path})
}

// assignmentDigest is the request as its receipt keeps it: the canonical
// body, so the same assignment resent is recognised and a different one under
// the same request_id is refused.
func assignmentDigest(req RootAssignmentRequest) string {
	// Display appearance is recorded at first admission and does not alter
	// whether a retry matches an earlier receipt (including pre-appearance rows).
	if req.BotOwner != nil && req.BotOwner.BotAppearance != (pa.Appearance{}) {
		owner := *req.BotOwner
		owner.BotAppearance = pa.Appearance{}
		req.BotOwner = &owner
	}
	body, _ := json.Marshal(req)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// OpenRootAssignment is the route. key is the Idempotency-Key header, which
// must be the request_id.
func (b *Broker) OpenRootAssignment(ctx context.Context, key string, req RootAssignmentRequest) (RootAssignment, bool, error) {
	if err := validateAssignment(req); err != nil {
		return RootAssignment{}, false, err
	}
	if strings.TrimSpace(key) != req.RequestID {
		return RootAssignment{}, false, refuse(http.StatusUnprocessableEntity, "idempotency_mismatch",
			"The Idempotency-Key header must equal request_id.")
	}
	receipt := store.ReceiptKey{Scope: ScopeRootAssignments, Actor: "machine", Key: req.RequestID}
	claim, err := b.Store.ClaimReceipt(ctx, receipt, assignmentDigest(req), store.ReceiptPolicy{}, b.now())
	if err != nil {
		return RootAssignment{}, false, storeError(err)
	}
	switch claim.Outcome {
	case store.ReceiptReplay:
		var answer struct {
			ID string `json:"id"`
		}
		if claim.Answer.Status != http.StatusOK || json.Unmarshal(claim.Answer.Body, &answer) != nil {
			var r storedRefusal
			_ = json.Unmarshal(claim.Answer.Body, &r)
			return RootAssignment{}, false, Refusal{Status: claim.Answer.Status, Code: r.Code, Message: r.Message, RawMessage: true, Extra: r.Extra}
		}
		a, err := b.RootAssignmentByID(ctx, answer.ID)
		return a, true, err
	case store.ReceiptMismatch:
		return RootAssignment{}, false, refuse(http.StatusConflict, "request_conflict",
			"This request_id was already used for a different assignment; nothing was opened.")
	case store.ReceiptNew:
	default:
		_, err, _ := b.claimed(ctx, receipt, claim)
		return RootAssignment{}, false, err
	}
	answered := false
	defer func() {
		if !answered {
			_ = b.Store.ReleaseReceipt(context.WithoutCancel(ctx), receipt)
		}
	}()
	if err := b.admitDispatch(); err != nil {
		return RootAssignment{}, false, err
	}
	now := b.now()
	id := b.newID()
	dir := filepath.Join(b.AssignmentRoot(), id)
	a := RootAssignment{
		ID: id, RequestID: req.RequestID, Assistant: req.Assistant, Model: req.Model,
		ProjectDir: filepath.Clean(req.ProjectDir), Label: strings.TrimSpace(req.Label), State: AssignmentAccepted,
		Assignment: req.Assignment, CreatedAt: now.Unix(), Ownership: "independent_root",
		BriefPath: filepath.Join(dir, "ASSIGNMENT.md"), Persona: req.Persona, BriefLanguage: b.DisplayLanguage(),
		BotOwner: req.BotOwner,
	}
	if req.assistantActor != nil {
		if err := b.recheckAssistantTurn(ctx, *req.assistantActor); err != nil {
			b.refundDispatch()
			return RootAssignment{}, false, err
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "artifacts"), 0o700); err != nil {
		b.refundDispatch()
		return RootAssignment{}, false, refuseRaw(http.StatusServiceUnavailable, "persistence_failed", err.Error())
	}
	brief := AssignmentBrief(id, req.Assignment, req.Persona, personas.Path(b.Dir, req.Persona), a.BriefLanguage)
	if req.Handoff != nil {
		// The pack failing never fails the assignment; the brief says it failed.
		pack, err := b.writeHandoffPack(ctx, dir, *req.Handoff)
		if pack == "" {
			pack = filepath.Join(dir, "handoff")
		}
		brief = withHandoff(brief, HandoffSection(pack, err))
	}
	if req.BotOwner != nil {
		brief += rootBotSection(*req.BotOwner)
	}
	if err := writeFileSync(a.BriefPath, []byte(brief)); err != nil {
		b.refundDispatch()
		return RootAssignment{}, false, refuseRaw(http.StatusServiceUnavailable, "persistence_failed", err.Error())
	}
	if req.assistantActor != nil {
		if err := b.recheckAssistantTurn(ctx, *req.assistantActor); err != nil {
			b.refundDispatch()
			return RootAssignment{}, false, err
		}
	}
	if err := b.acceptRootAssignment(ctx, a, receipt, now); err != nil {
		b.refundDispatch()
		return RootAssignment{}, false, storeError(err)
	}
	answered = true
	b.fault("root_assignment.accepted", store.Effect{Subject: id})
	return b.finishRootAssignment(ctx, a, req, dir), false, nil
}

func (b *Broker) acceptRootAssignment(ctx context.Context, a RootAssignment, receipt store.ReceiptKey, now time.Time) error {
	body, err := json.Marshal(a)
	if err != nil {
		return err
	}
	answer, _ := json.Marshal(map[string]string{"id": a.ID})
	payload, _ := json.Marshal(map[string]any{"id": a.ID, "state": a.State})
	return b.Store.CreateOpenedWithReceipt(ctx, store.TableRootAssignments,
		store.Opened{ID: a.ID, State: a.State, Record: body, CreatedAt: now, UpdatedAt: now},
		[]store.Event{{Kind: "root_assignment.accepted", Subject: a.ID, Payload: payload}},
		receipt, store.ReceiptAnswer{Status: http.StatusOK, Body: answer})
}

func (b *Broker) finishRootAssignment(ctx context.Context, a RootAssignment, req RootAssignmentRequest, dir string) RootAssignment {
	id := a.ID
	model := req.Model
	if model == "default" {
		model = ""
	}
	opened, err := b.openSession(ctx, a.ProjectDir, sessionName("root", id), req.Assistant, model, req.Persona, []string{dir})
	if err != nil {
		out, _ := b.recordAssignmentOutcome(ctx, id, "root_assignment.failed", func(x *RootAssignment) {
			x.State, x.Failure = AssignmentFailed, "terminal_open_failed: "+err.Error()
		})
		return out
	}
	a, _ = b.recordAssignmentOutcome(ctx, id, "root_assignment.terminal_opened", func(x *RootAssignment) {
		x.State, x.Executor = AssignmentTerminalOpened, &opened
	})
	if err := b.waitComposerOrDialog(ctx, opened.TerminalID, req.Assistant, composerWait); err != nil {
		if errors.Is(err, errShowingDialog) {
			a, _ = b.recordAssignmentOutcome(ctx, id, "root_assignment.awaiting_dialog", func(x *RootAssignment) {
				x.State, x.AwaitingDialogSince = AssignmentAwaitingDialog, b.now().Unix()
			})
			return a
		}
		return b.failAssignment(ctx, id, "brief_failed: "+err.Error())
	}
	if briefed, err := b.briefAssignment(ctx, a); err != nil {
		a = b.failAssignment(ctx, id, "brief_failed: "+err.Error())
	} else {
		a = briefed
	}
	return a
}

// briefAssignment records the attempt, then types the line — the attempt is
// durable before the keystroke, so it is never made twice. On an error nothing
// is recorded but the attempt: the caller decides whether it failed, telling
// nothing-typed from maybe-typed.
func (b *Broker) briefAssignment(ctx context.Context, a RootAssignment) (RootAssignment, error) {
	if a.Executor == nil {
		return a, errors.New("the Root Assignment names no terminal to brief")
	}
	if _, err := b.updateAssignment(ctx, a.ID, "root_assignment.briefing", func(x *RootAssignment) {
		x.BriefAttemptedAt = b.now().Unix()
	}); err != nil {
		return a, err
	}
	if err := b.typeLine(ctx, a.Executor.TerminalID, AssignmentLine(a.ID, a.BriefPath, a.BriefLanguage)); err != nil {
		return a, err
	}
	out, _ := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.briefed", func(x *RootAssignment) {
		x.State, x.BriefedAt = AssignmentBriefed, b.now().Unix()
	})
	return out, nil
}

func (b *Broker) failAssignment(ctx context.Context, id, failure string) RootAssignment {
	record, cancel := recordContext(ctx)
	defer cancel()
	var out RootAssignment
	_, effectIDs, err := b.Store.UpdateOpenedWithEffects(record, store.TableRootAssignments, id, func(o store.Opened) (*store.Opened, []store.Event, []store.Effect, error) {
		var a RootAssignment
		if err := json.Unmarshal(o.Record, &a); err != nil {
			return nil, nil, nil, err
		}
		wasFailed := a.State == AssignmentFailed
		a.State, a.Failure = AssignmentFailed, failure
		out = a
		body, _ := json.Marshal(a)
		payload, _ := json.Marshal(map[string]any{"root_assignment": id, "state": a.State})
		var effects []store.Effect
		if !wasFailed && a.BotOwner != nil && a.BotOwner.DeliveredAt == 0 && b.AssistantRootClosed != nil {
			effects = append(effects, store.Effect{Kind: EffectAssistantRootClosed, Subject: id, Payload: payload})
		}
		return &store.Opened{ID: id, State: a.State, Record: body, CreatedAt: o.CreatedAt, UpdatedAt: b.now()},
			[]store.Event{{Kind: "root_assignment.failed", Subject: id, Payload: payload}}, effects, nil
	})
	if err == nil && len(effectIDs) > 0 {
		b.runRecorded(ctx, effectIDs)
	}
	return out
}

// RootAssignments is the newest first.
func (b *Broker) RootAssignments(ctx context.Context) ([]RootAssignment, error) {
	rows, err := b.Store.ListOpened(ctx, store.TableRootAssignments, assignmentListLimit)
	if err != nil {
		return nil, storeError(err)
	}
	out := make([]RootAssignment, 0, len(rows))
	for _, o := range rows {
		var a RootAssignment
		if json.Unmarshal(o.Record, &a) == nil {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// RootAssignmentByID reads one.
func (b *Broker) RootAssignmentByID(ctx context.Context, id string) (RootAssignment, error) {
	o, err := b.Store.ReadOpened(ctx, store.TableRootAssignments, id)
	if errors.Is(err, store.ErrNoOpened) {
		return RootAssignment{}, refuse(http.StatusNotFound, "not_found", "No Root Assignment named that.")
	}
	if err != nil {
		return RootAssignment{}, storeError(err)
	}
	var a RootAssignment
	if err := json.Unmarshal(o.Record, &a); err != nil {
		return RootAssignment{}, refuseWith(http.StatusConflict, "root_assignment_unreadable",
			"A Root Assignment with this id is stored and cannot be read.", map[string]any{"id": id})
	}
	return a, nil
}

func (b *Broker) recordAssignmentOutcome(ctx context.Context, id, kind string, change func(*RootAssignment)) (RootAssignment, error) {
	record, cancel := recordContext(ctx)
	defer cancel()
	return b.updateAssignment(record, id, kind, change)
}

func (b *Broker) updateAssignment(ctx context.Context, id, kind string, change func(*RootAssignment)) (RootAssignment, error) {
	var out RootAssignment
	_, err := b.Store.UpdateOpened(ctx, store.TableRootAssignments, id, func(o store.Opened) (*store.Opened, []store.Event, error) {
		var a RootAssignment
		if err := json.Unmarshal(o.Record, &a); err != nil {
			return nil, nil, err
		}
		change(&a)
		out = a
		body, _ := json.Marshal(a)
		payload, _ := json.Marshal(map[string]any{"root_assignment": id, "state": a.State})
		return &store.Opened{ID: id, State: a.State, Record: body, CreatedAt: o.CreatedAt, UpdatedAt: b.now()},
			[]store.Event{{Kind: kind, Subject: id, Payload: payload}}, nil
	})
	return out, err
}

// packageRoots are the distinct parents of the add-dir folders that lie
// inside the broker's state directory, in order. Any other folder is left to
// Claude Code's own question.
func packageRoots(state string, addDirs []string) []string {
	if state == "" {
		return nil
	}
	base := filepath.Clean(state)
	var roots []string
	seen := map[string]bool{}
	for _, dir := range addDirs {
		parent := filepath.Dir(filepath.Clean(dir))
		rel, err := filepath.Rel(base, parent)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) || seen[parent] {
			continue
		}
		seen[parent] = true
		roots = append(roots, parent)
	}
	return roots
}

// --- a Root a Bot opened -------------------------------------------------------

// EffectAssistantRootDelivered tells the Bot that opened a Root that the Root
// reported delivery with `clawdline session report`.
const EffectAssistantRootDelivered = "bot.root.delivered"

// EffectAssistantRootClosed tells the Bot that opened a Root that the Root
// closed without reporting delivery so its WorkLink stops counting as running.
const EffectAssistantRootClosed = "bot.root.closed"

func init() {
	effectHandlers[EffectAssistantRootDelivered] = effectHandler{idempotent: true, run: runAssistantRootDelivered}
	effectHandlers[EffectAssistantRootClosed] = effectHandler{idempotent: true, run: runAssistantRootClosed}
}

// AssistantRootDelivery is what the Bot host receives once per Bot-opened
// Root: the first delivery report from that Root's own terminal.
type AssistantRootDelivery struct {
	AssignmentID string
	Title        string
	Summary      string
	TerminalID   string
	// At is when the Root reported, the same on every retry.
	At    time.Time
	Owner RootBotOwner
	// LastAttempt is set when the retry window has ended.
	LastAttempt bool
}

type rootDeliveryPayload struct {
	Summary  string `json:"summary"`
	Terminal string `json:"terminal"`
	At       int64  `json:"at"`
}

// rootDeliveryEffects names the notice a delivery report owes the Bot that
// opened this terminal's Root. Only an open Root whose Bot has not yet been
// told qualifies, and nothing is queued while no Bot host receives it.
func (b *Broker) rootDeliveryEffects(ctx context.Context, terminalID, summary string, at time.Time) []store.Effect {
	if b.AssistantRootDelivered == nil {
		return nil
	}
	rows, err := b.RootAssignments(ctx)
	if err != nil {
		log.Printf("orchestrator: Bot Root delivery lookup: %v", err)
		return nil
	}
	for _, a := range rows {
		if a.BotOwner == nil || a.BotOwner.DeliveredAt != 0 || a.Closure != nil || a.Executor == nil || a.Executor.TerminalID != terminalID {
			continue
		}
		payload, _ := json.Marshal(rootDeliveryPayload{Summary: summary, Terminal: terminalID, At: at.Unix()})
		return []store.Effect{{Kind: EffectAssistantRootDelivered, Subject: a.ID, Payload: payload}}
	}
	return nil
}

func runAssistantRootDelivered(ctx context.Context, b *Broker, e store.Effect) effectResult {
	a, err := b.RootAssignmentByID(ctx, e.Subject)
	if err != nil {
		if isNotFound(err) {
			return effectResult{state: store.EffectFailed, outcome: "root_missing"}
		}
		return effectResult{deferErr: err}
	}
	if a.BotOwner == nil {
		return effectResult{state: store.EffectFailed, outcome: "root_not_bot_owned"}
	}
	if a.BotOwner.DeliveredAt != 0 {
		// A second report from the same Root: the Bot was already told.
		return effectResult{state: store.EffectDone, outcome: "bot_already_told"}
	}
	var p rootDeliveryPayload
	_ = json.Unmarshal(e.Payload, &p)
	since := time.Unix(p.At, 0)
	sink := b.AssistantRootDelivered
	if sink == nil {
		if b.now().Sub(since) >= pa.CompletionWakeRetryWindow {
			return effectResult{state: store.EffectFailed, outcome: "bot_host_unavailable"}
		}
		return effectResult{deferErr: errors.New("Bot Root delivery host is unavailable")}
	}
	notice := AssistantRootDelivery{AssignmentID: a.ID, Title: a.Label, Summary: p.Summary, TerminalID: p.Terminal, At: since, Owner: *a.BotOwner,
		LastAttempt: b.now().Sub(since) >= pa.CompletionWakeRetryWindow}
	if err := sink(HostContext(ctx), notice); err != nil {
		if AssistantWorkRefused(pa.Code(err)) || notice.LastAttempt {
			return effectResult{state: store.EffectFailed, outcome: string(pa.Code(err))}
		}
		return effectResult{deferErr: err}
	}
	if _, err := b.updateAssignment(ctx, a.ID, "root_assignment.bot_told", func(x *RootAssignment) {
		if x.BotOwner != nil && x.BotOwner.DeliveredAt == 0 {
			x.BotOwner.DeliveredAt = b.now().Unix()
		}
	}); err != nil {
		log.Printf("orchestrator: Bot Root %s told, receipt not recorded: %v", a.ID, err)
	}
	return effectResult{state: store.EffectDone, outcome: "bot_root_delivery_told"}
}

// AssistantRootClosure is what the Bot host receives when a Bot-opened Root
// closes without having reported delivery.
type AssistantRootClosure struct {
	AssignmentID string
	TerminalID   string
	ClosedAt     time.Time
	Safe         bool
	Forced       bool
	Owner        RootBotOwner
	LastAttempt  bool
}

func runAssistantRootClosed(ctx context.Context, b *Broker, e store.Effect) effectResult {
	a, err := b.RootAssignmentByID(ctx, e.Subject)
	if err != nil {
		if isNotFound(err) {
			return effectResult{state: store.EffectFailed, outcome: "root_missing"}
		}
		return effectResult{deferErr: err}
	}
	if a.BotOwner == nil {
		return effectResult{state: store.EffectFailed, outcome: "root_not_bot_owned"}
	}
	if a.BotOwner.DeliveredAt != 0 {
		return effectResult{state: store.EffectDone, outcome: "bot_already_delivered"}
	}
	if a.Closure == nil && a.State != AssignmentFailed {
		return effectResult{state: store.EffectFailed, outcome: "root_not_closed"}
	}
	closedAt := e.CreatedAt.UTC()
	if closedAt.IsZero() {
		closedAt = time.Unix(a.CreatedAt, 0).UTC()
	}
	var terminalID string
	var safe, forced bool
	if a.Closure != nil {
		terminalID = a.Closure.TerminalID
		safe = a.Closure.Safe
		forced = a.Closure.Forced
		if a.Closure.ClosedAt > 0 {
			closedAt = time.Unix(a.Closure.ClosedAt, 0).UTC()
		}
	} else if a.Executor != nil {
		terminalID = a.Executor.TerminalID
	}
	sink := b.AssistantRootClosed
	if sink == nil {
		if b.now().Sub(closedAt) >= pa.CompletionWakeRetryWindow {
			return effectResult{state: store.EffectFailed, outcome: "bot_host_unavailable"}
		}
		return effectResult{deferErr: errors.New("Bot Root closure host is unavailable")}
	}
	notice := AssistantRootClosure{
		AssignmentID: a.ID,
		TerminalID:   terminalID,
		ClosedAt:     closedAt,
		Safe:         safe,
		Forced:       forced,
		Owner:        *a.BotOwner,
		LastAttempt:  b.now().Sub(closedAt) >= pa.CompletionWakeRetryWindow,
	}
	if err := sink(HostContext(ctx), notice); err != nil {
		if AssistantWorkRefused(pa.Code(err)) || notice.LastAttempt {
			return effectResult{state: store.EffectFailed, outcome: string(pa.Code(err))}
		}
		return effectResult{deferErr: err}
	}
	return effectResult{state: store.EffectDone, outcome: "bot_root_closure_synced"}
}

// AssistantRootLink is the chat strip's projection of a Bot-opened Root. Its
// TaskID is the Root Assignment id: a Root has no task record, so work_status
// does not follow it, and its delivery arrives as AssistantRootDelivery.
func AssistantRootLink(a RootAssignment) pa.WorkLink {
	if a.BotOwner == nil {
		return pa.WorkLink{}
	}
	link := pa.WorkLink{ID: a.ID, TaskID: a.ID, Fence: a.BotOwner.Fence, TurnID: a.BotOwner.TurnID, Title: a.Label,
		BoardItemID: a.BotOwner.BoardItemID, BotRequestID: a.BotOwner.BotRequestID, Project: filepath.Base(a.ProjectDir), State: pa.WorkAccepted}
	if a.Executor != nil {
		link.WorkerTerminal = a.Executor.TerminalID
		link.StartedAt = time.Unix(a.Executor.OpenedAt, 0).UTC()
	}
	switch a.State {
	case AssignmentBriefed:
		link.State = pa.WorkExecuting
	case AssignmentAwaitingDialog:
		link.State = pa.WorkWaitingForPerson
	case AssignmentFailed:
		link.State, link.FailureReason = pa.WorkFailed, a.Failure
	}
	if a.BotOwner.DeliveredAt > 0 {
		link.State = pa.WorkCompleted
		link.ResultMessageID = "work-result-" + a.ID
		link.FinishedAt = time.Unix(a.BotOwner.DeliveredAt, 0).UTC()
	} else if a.State != AssignmentFailed && a.Closure != nil {
		link.State = pa.WorkUnknown
		if a.Closure.ClosedAt > 0 {
			link.FinishedAt = time.Unix(a.Closure.ClosedAt, 0).UTC()
		}
	}
	return link
}

// rootBotSection is appended to a Bot-opened Root's brief. It says who
// opened it and how the Bot hears back, and nothing that makes it a child.
func rootBotSection(owner RootBotOwner) string {
	name := owner.BotName
	if name == "" {
		name = "a Bot"
	}
	return "OPENED BY A BOT\nThe Bot " + name + " opened this Root for the person. You are an independently owned Root, not anybody's child: " +
		"the ordinary Root rules in this repository's instruction files apply, including integrating, pushing and recording landings when your scope calls for it. " +
		"When the work is finished and verified, run `clawdline session report --summary \"...\"`; that receipt is what tells " + name + ".\n\n"
}
