package dispatchsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	orchmodel "github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/tmuxview"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

// OpenSession opens a new session running assistant in cwd, in a tmux session
// of its own named name, or an iTerm2 tab — whichever the machine's terminal
// setting and what is running choose, exactly as a child's tab is chosen.
// addDirs are the directories outside cwd the session is told it may read;
// persona is the built-in persona it is launched as, "" for none.
func (b *Coordination) OpenSession(ctx context.Context, cwd, name, assistant, model, persona string, addDirs []string) (orchmodel.OpenedSession, error) {
	if err := outboxsvc.Outside(); err != nil {
		return orchmodel.OpenedSession{}, err
	}
	if model == "" {
		model = b.host.DefaultModel(assistant)
	}
	if assistant == project.AssistantGrok {
		if !b.host.CanOpenOwnedSessionFor() {
			return orchmodel.OpenedSession{}, errors.New("grok session host unavailable")
		}
		row, err := b.host.OwnedChildren.OpenSessionFor(ctx, cwd, name, model, persona, addDirs, assistant)
		if err != nil {
			return orchmodel.OpenedSession{}, err
		}
		return orchmodel.OpenedSession{TerminalID: row.ID, Backend: string(row.Backend), OpenedAt: b.tasks.Now().Unix()}, nil
	}
	if assistant == project.AssistantAntigravity {
		if !b.host.CanOpenOwnedSession() {
			return orchmodel.OpenedSession{}, errors.New("antigravity session host unavailable")
		}
		s, err := b.host.OwnedChildren.OpenSession(ctx, cwd, name, model, persona, addDirs)
		if err != nil {
			return orchmodel.OpenedSession{}, err
		}
		return orchmodel.OpenedSession{TerminalID: s.ID, Backend: string(s.Backend), OpenedAt: b.tasks.Now().Unix()}, nil
	}
	if b.host.Launcher == nil {
		return orchmodel.OpenedSession{}, errors.New("this daemon cannot open a terminal")
	}
	effort := rootLaunchEffort(ctx)
	if effort == "" && (assistant == project.AssistantCodex || assistant == project.AssistantAntigravity) {
		effort = b.host.DefaultReasoningEffort(assistant)
	}
	preflightPersona := persona
	if b.dispatch.Squad != nil && b.dispatch.Squad.SupportsResolveSnapshot() && persona != "" {
		preflightPersona = ""
	}
	memory := b.MemoryFor(cwd)
	preparedWorkflow, err := b.dispatch.PrepareWorkflow(ctx, cwd, "")
	if err != nil {
		return orchmodel.OpenedSession{}, err
	}
	workflowOpened := false
	defer func() {
		if !workflowOpened {
			preparedWorkflow.Fail(ctx)
		}
	}()
	integrations := ""
	if b.host.SupportsWorkflow() {
		integrations = preparedWorkflow.Text
	} else {
		integrations, err = b.dispatch.integrationInstructions(ctx, cwd)
	}
	if err != nil {
		return orchmodel.OpenedSession{}, err
	}
	launch, err := b.tasks.Resources.Projects.Admit(project.LaunchRequest{ProjectRoot: cwd, Assistant: assistant, Model: model, ReasoningEffort: effort,
		Language: b.host.SessionLanguage(assistant), Persona: preflightPersona, PersonaDir: b.PersonaDir(), Memory: memory, IntegrationInstructions: integrations})
	if err != nil {
		return orchmodel.OpenedSession{}, err
	}
	prepared, err := b.dispatch.prepareSquadLaunch(ctx, persona, cwd, nil)
	if err != nil {
		return orchmodel.OpenedSession{}, err
	}
	if prepared.files.PromptPath != "" {
		launch, err = b.tasks.Resources.Projects.Admit(project.LaunchRequest{ProjectRoot: cwd, Assistant: assistant, Model: model, ReasoningEffort: effort,
			Language: b.host.SessionLanguage(assistant), Persona: persona,
			SquadPromptPath: prepared.files.PromptPath, Memory: memory, IntegrationInstructions: integrations})
		if err != nil {
			_ = b.tasks.Store.Launches.FailSquadLaunch(ctx, prepared.launch.ID)
			return orchmodel.OpenedSession{}, err
		}
	}
	args := append([]string{}, launch.Arguments...)
	for _, dir := range addDirs {
		args = append(args, "--add-dir", project.ShellQuoted(dir))
	}
	// The same answer a child's launch carries: Codex asks whether to trust
	// the directory before it draws anything, and a session nobody can type
	// into is a hand-over nobody receives (trustArgs).
	args = append(args, trustArgs(launch.Assistant, cwd)...)
	args = append(args, project.UpdateCheckArgs(launch.Assistant)...)
	// Claude Code has no such flag, so the answer is recorded where Claude
	// Code keeps it — for the project folder a session was asked for, never a
	// child's disposable checkout (project.TrustClaudeProject). A folder that
	// could not be recorded still opens: its dialog is then what the briefing
	// reports, as it was before.
	if launch.Assistant == project.AssistantClaude && b.host.Launch != nil {
		if err := b.dispatch.TrustClaudeProject(cwd); err != nil {
			log.Printf("broker: %s was not recorded as a folder Claude Code trusts: %v", cwd, err)
		}
		// Each --add-dir folder is a package this broker wrote, one per
		// handoff, root assignment or remote task under a root it owns.
		// Claude Code 2.1.329 asks "Adding a new directory … trust?" for it,
		// with "No, exit" selected, before the composer exists, so a handoff
		// line can never arrive (2026-11-20). Trusting the owning root once
		// covers every package below it, as Claude Code reads trust; a folder
		// outside this broker's own state is never recorded.
		for _, root := range packageRoots(b.tasks.Dir, addDirs) {
			if err := b.dispatch.TrustClaudeProject(root); err != nil {
				log.Printf("broker: %s was not recorded as a folder Claude Code trusts: %v", root, err)
			}
		}
	}
	// A session this broker opens is started with the machine's compaction
	// window, as a child is; nobody's task names one here.
	window := b.dispatch.AutoCompactFor(launch.Assistant, nil)
	set := autoCompactEnv(window)
	if prepared.files.PromptPath != "" {
		set = append(set, prepared.files.PrivateEnv())
	}
	command := preparedWorkflow.Wrap(EnvPrefix(launch.Assistant, set) +
		strings.Join(append([]string{launch.Assistant}, args...), " "))

	if b.dispatch.Lanes != nil {
		release, err := b.dispatch.Lanes.Acquire(ctx, "open:"+name)
		if err != nil {
			if prepared.launch.ID != "" {
				_ = b.tasks.Store.Launches.FailSquadLaunch(ctx, prepared.launch.ID)
			}
			return orchmodel.OpenedSession{}, orchmodel.RefuseWith(http.StatusTooManyRequests, "terminal_busy",
				"This machine already has as many terminal writes in hand as it admits; nothing was opened.",
				map[string]any{"retry_after": 5})
		}
		defer release()
	}
	itermOpen, _ := b.host.Launcher.ITermRunning(ctx)
	reach := project.TmuxReach(b.host.Launcher.TmuxReach(ctx))
	choice := b.host.TerminalChoice()
	plan := project.ChoosePlan(choice, itermOpen, reach)
	out := orchmodel.OpenedSession{AutoCompactWindow: window}
	switch plan {
	case project.PlanITerm:
		out.TerminalID, err = b.host.Launcher.NewITermTab(ctx, "cd "+project.ShellQuoted(cwd)+" && "+command)
		out.Backend = "iterm"
	case project.PlanTmux, project.PlanTmuxDetached:
		out.TerminalID, err = b.host.Launcher.NewTmuxSession(ctx, cwd, name, command)
		out.Backend = "tmux"
	case project.PlanITermTmux:
		var viewed tmuxview.Opened
		viewed, err = tmuxview.Open(ctx, b.host.Launcher, cwd, name, command)
		out.TerminalID, out.Backend = viewed.PaneID, tmuxview.Backend
	default:
		err = terminal.Failure{Message: (ChildPlan{Kind: plan, Choice: choice, Reach: reach}).failure(runtime.GOOS)}
	}
	if err != nil {
		if prepared.launch.ID != "" {
			_ = b.tasks.Store.Launches.FailSquadLaunch(ctx, prepared.launch.ID)
		}
		return orchmodel.OpenedSession{}, err
	}
	b.dispatch.recordSquadTerminal(ctx, prepared, out.TerminalID)
	workflowOpened = true
	if err := preparedWorkflow.Record(ctx, out.TerminalID); err != nil {
		log.Printf("workflow terminal binding pending recovery: %v", err)
	}
	out.OpenedAt = b.tasks.Now().Unix()
	return out, nil
}

// waitComposer waits, at most within, for the session in terminalID to be an
// assistant drawing a composer — never a dialog (composer.go). Which composer
// it is waiting for is the assistant the session was opened with: the two CLIs
// draw different ones, and asking a Codex session for Claude Code's is waiting
// for something it never draws.
func (b *Coordination) waitComposer(ctx context.Context, terminalID, assistant string, within time.Duration) (session.Session, error) {
	deadline := b.tasks.Now().Add(within)
	var last error
	for b.tasks.Now().Before(deadline) {
		if s, ok := b.host.SessionByTerminal(ctx, terminalID); ok && s.IsAssistant() {
			ready, why := b.dispatch.ComposerReady(ctx, terminalID, assistant)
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
		case <-time.After(b.dispatch.screenReadEvery()):
		}
	}
	if last == nil {
		last = errors.New("the session did not reach a prompt")
	}
	return session.Session{}, last
}

// ComposerWait is how long a new session has to draw a prompt before the line
// meant for it is recorded as not typed.
const ComposerWait = 150 * time.Second

// SessionName is the tmux session a hand-over opens: its kind and eight hex
// of its id, like a child's.
func SessionName(kind, id string) string {
	short := id
	if len(short) > 8 {
		short = short[:8]
	}
	return "clawdline-" + kind + "-" + short
}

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

// HandoffRoot is where handoff packages are written: beside the task
// directories, never inside one.
func (b *Coordination) HandoffRoot() string { return filepath.Join(b.tasks.Dir, "handoffs") }

// HandoffLine is the one line typed into the receiver (Orchestrator.swift:3252).
func HandoffLine(path string) string {
	return "You are picking up a Clawdline handoff. Read " + path + " before anything else and follow it: " +
		"walk its REFERENCES, answer its VERIFICATION questions from those sources, say plainly what you could " +
		"not reach, then continue from OPEN THREADS."
}

func BadHandoff(message string) error {
	return orchmodel.Refuse(http.StatusUnprocessableEntity, "bad_task", message)
}

func badHandoffRaw(message string) error {
	return orchmodel.RefuseRaw(http.StatusUnprocessableEntity, "bad_task", message)
}

// OpenHandoff is the route. The order of the refusals is the Swift app's, so a
// caller correcting one at a time meets them in the same sequence.
// handoffSender is the one live terminal handing its work over. A Bot's own
// agent has no terminal and no Session work to hand over; it opens a Root
// with its dispatch_work tool instead.
func (b *Coordination) handoffSender(ctx context.Context, from string) (session.Session, error) {
	sender, err := b.host.TerminalFor(ctx, from, "")
	var ref orchmodel.Refusal
	if err == nil || !errors.As(err, &ref) {
		return sender, err
	}
	switch ref.Code {
	case "conversation_not_found":
		if _, bot := b.bots.BotCaller(ctx, from); bot {
			return session.Session{}, orchmodel.Refuse(http.StatusConflict, "sender_is_bot",
				"That conversation is a Bot's own agent, which has no Session work to hand over. "+
					"Open the Root with the Bot's dispatch_work tool in Root mode; its delivery arrives in the Bot's chat.")
		}
		return session.Session{}, orchmodel.Refuse(http.StatusNotFound, "sender_not_found",
			"No live session is bound to that conversation id; a handoff is sent by a session that is here.")
	case "conversation_ambiguous":
		return session.Session{}, orchmodel.Refuse(http.StatusConflict, "sender_ambiguous",
			"More than one live session claims that conversation id; none was chosen.")
	}
	return session.Session{}, err
}

func (b *Coordination) OpenHandoff(ctx context.Context, req HandoffRequest) (brokerstate.Handoff, bool, error) {
	if len(req.ID) != 36 || !brokerstate.UuidShape.MatchString(req.ID) {
		return brokerstate.Handoff{}, false, BadHandoff("handoff_id must be a lowercase UUID.")
	}
	// A handoff that exists is answered as it is: a resend is not a second
	// handoff, and nothing about the sender is asked again.
	if o, err := b.tasks.Store.Handovers.ReadOpened(ctx, ledger.TableHandoffs, req.ID); err == nil {
		h, derr := brokerstate.DecodeHandoff(o)
		if derr != nil {
			return brokerstate.Handoff{}, false, derr
		}
		return h, true, nil
	} else if !errors.Is(err, ledger.ErrNoOpened) {
		return brokerstate.Handoff{}, false, orchmodel.StoreError(err)
	}

	from := strings.TrimSpace(req.FromSession)
	switch {
	case from == "":
		return brokerstate.Handoff{}, false, orchmodel.Refuse(http.StatusBadRequest, "from_session_required",
			"from_session is required: the conversation id of the session handing its work over.")
	case utf8.RuneCountInString(from) > brokerstate.HandoffFromLimit:
		return brokerstate.Handoff{}, false, orchmodel.Refuse(http.StatusBadRequest, "from_session_invalid",
			"from_session is at most 200 characters.")
	}
	sender, err := b.handoffSender(ctx, from)
	if err != nil {
		return brokerstate.Handoff{}, false, err
	}
	// A plain handoff from the role's holder would leave the crown behind
	// with nobody under it. Succession — moving the crown with the work — is
	// what would answer that, and this daemon does not have it: the refusal
	// says so plainly rather than naming a route that answers 501 (remedy.go).
	rec, status, err := b.tasks.Store.Coord.Coordinator(ctx)
	switch {
	case err != nil:
		return brokerstate.Handoff{}, false, orchmodel.RefuseWith(http.StatusConflict, "coordinator_store_unreadable",
			"Whether the sender holds the machine role could not be read; nothing was opened.",
			map[string]any{"cause": err.Error()})
	case status == ledger.CoordinatorCorrupt || status == ledger.CoordinatorUnsupported:
		return brokerstate.Handoff{}, false, orchmodel.Refuse(http.StatusConflict, "coordinator_store_unreadable",
			"The machine role is stored in a form this daemon cannot read; nothing was opened.")
	case rec != nil && rec.ConversationID == from:
		return brokerstate.Handoff{}, false, orchmodel.RefuseWith(http.StatusConflict, "succession_required",
			"The sender holds the machine role, and a plain handoff would leave the role behind with nobody "+
				"under it. Moving the role with the work is not something this daemon can do; the remediation "+
				"in this refusal says what is missing and what can be done instead.",
			beatsvc.WithRemedy(map[string]any{"coordinator_id": rec.ID, "expected_generation": rec.Generation,
				"sender_session_id": from}, "succession_required"))
	}
	if err := b.dispatch.admitDispatch(); err != nil {
		return brokerstate.Handoff{}, false, err
	}
	refund := true
	defer func() {
		if refund {
			b.dispatch.refundDispatch()
		}
	}()

	if req.Plain == nil || !*req.Plain {
		return brokerstate.Handoff{}, false, BadHandoff("coordinator_plain_handoff must be the JSON value true.")
	}
	project := filepath.Clean(strings.TrimSpace(req.ProjectDir))
	if !filepath.IsAbs(project) || !resourcesvc.DirExists(project) {
		return brokerstate.Handoff{}, false, BadHandoff("project_dir must be an absolute path to an existing directory.")
	}
	assistant := strings.TrimSpace(req.Assistant)
	if assistant == "" {
		assistant = "claude"
	}
	if !session.KnownAssistant(assistant) {
		return brokerstate.Handoff{}, false, BadHandoff("assistant must be claude, codex, antigravity or grok.")
	}
	model := strings.TrimSpace(req.Model)
	if model != "" && !modelName(model) {
		return brokerstate.Handoff{}, false, BadHandoff("model must be a model name: lower-case letters, digits, . _ -, at most 64 characters.")
	}
	title := strings.TrimSpace(req.Title)
	if utf8.RuneCountInString(title) > brokerstate.HandoffTitleLimit {
		return brokerstate.Handoff{}, false, BadHandoff("title is at most 200 characters.")
	}
	dir := filepath.Join(b.HandoffRoot(), req.ID)
	pkg := filepath.Join(dir, "handoff.md")
	if req.Summary != nil {
		if req.Milestone == nil || !*req.Milestone {
			return brokerstate.Handoff{}, false, orchmodel.Refuse(http.StatusUnprocessableEntity, "bad_milestone_summary",
				"An uploaded summary requires milestone: true; nothing was opened.")
		}
		if problems := brokerstate.CheckMilestoneSummary([]byte(*req.Summary)); len(problems) > 0 {
			return brokerstate.Handoff{}, false, orchmodel.RefuseWith(http.StatusUnprocessableEntity, "bad_milestone_summary",
				"The uploaded milestone summary is invalid; nothing was opened.", map[string]any{"problems": problems})
		}
		if err := b.WriteHandoffSummary(req.ID, []byte(*req.Summary)); err != nil {
			return brokerstate.Handoff{}, false, err
		}
	}
	if info, err := os.Lstat(pkg); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return brokerstate.Handoff{}, false, orchmodel.RefuseRawWith(http.StatusUnprocessableEntity, "bad_task",
			"Write the handoff package first: "+pkg+
				" must be a non-empty regular file (REFERENCES, VERIFICATION, OPEN THREADS). Then send the same request again.",
			beatsvc.WithRemedy(map[string]any{"package": pkg, "handoff_id": req.ID, "project_dir": project,
				"from_session": from, "coordinator_plain_handoff": true}, "bad_task"))
	}

	milestone := req.Milestone != nil && *req.Milestone
	if milestone {
		data, err := outboxsvc.ReadBounded(pkg, brokerstate.MilestoneSummaryLimit+1)
		if err != nil {
			return brokerstate.Handoff{}, false, badHandoffRaw("The milestone summary " + pkg + " could not be read: " + err.Error())
		}
		if problems := brokerstate.CheckMilestoneSummary(data); len(problems) > 0 {
			return brokerstate.Handoff{}, false, orchmodel.RefuseRawWith(http.StatusUnprocessableEntity, "bad_milestone_summary",
				fmt.Sprintf("%s is not a milestone summary (%d problems). It needs the sections %s, at most %d bytes, "+
					"evidence as links, and no credential or conversation text. Fix it and send the same request again.",
					pkg, len(problems), strings.Join(brokerstate.MilestoneSections, ", "), brokerstate.MilestoneSummaryLimit),
				map[string]any{"package": pkg, "problems": problems})
		}
	}

	now := b.tasks.Now()
	h := brokerstate.Handoff{
		ID: req.ID, State: brokerstate.HandoffOpening, ProjectDir: project, Dir: dir, Title: title,
		FromSession: from, FromTerm: sender.ID, Plain: true, Assistant: assistant, Model: model, CreatedAt: now.Unix(),
		Milestone: milestone,
	}
	if h.SessionBoards, err = b.captureHandoffSessionBoards(ctx, sender, project); err != nil {
		return brokerstate.Handoff{}, false, orchmodel.StoreError(err)
	}
	items, _, err := b.tasks.Store.WorkItems.WorkV2ItemsPage(ctx, "", from, "open", "", 0, "", ledger.WorkV2OpenLimit)
	if err != nil {
		return brokerstate.Handoff{}, false, orchmodel.StoreError(err)
	}
	for _, item := range items {
		if filepath.Clean(item.ProjectPath) == project {
			h.BoardItems = append(h.BoardItems, item.ID)
		}
	}
	if milestone {
		obligations := b.dispatch.beatService.GatherMilestoneObligations(ctx, from, h.BoardItems)
		if err := outboxsvc.WriteMilestoneObligations(dir, outboxsvc.RenderMilestoneObligations(from, obligations)); err != nil {
			return brokerstate.Handoff{}, false, orchmodel.Refuse(http.StatusInternalServerError, "handoff_package_unwritable",
				"obligations.md could not be written beside the summary; nothing was opened.")
		}
		h.Carried = obligations.Carried()
	}
	if err := b.CreateOpened(ctx, ledger.TableHandoffs, h.ID, h.State, h, "handoff.opening", now); err != nil {
		if errors.Is(err, ledger.ErrOpenedExists) {
			if o, rerr := b.tasks.Store.Handovers.ReadOpened(ctx, ledger.TableHandoffs, req.ID); rerr == nil {
				if replay, derr := brokerstate.DecodeHandoff(o); derr == nil {
					return replay, true, nil
				}
			}
		}
		return brokerstate.Handoff{}, false, orchmodel.StoreError(err)
	}
	refund = false

	// A handoff carries no persona in this version: the receiver continues
	// the sender's work, whatever the sender was launched as.
	opened, openErr := b.OpenSession(ctx, project, SessionName("handoff", h.ID), assistant, model, "", []string{dir})
	if openErr != nil {
		var ref orchmodel.Refusal
		if errors.As(openErr, &ref) {
			_, _ = b.UpdateHandoff(ctx, h.ID, "handoff.spawn_failed", func(x *brokerstate.Handoff) {
				x.State, x.Failure = brokerstate.HandoffSpawnFailed, ref.Message
			})
			return brokerstate.Handoff{}, false, ref
		}
		out, _ := b.UpdateHandoff(ctx, h.ID, "handoff.spawn_failed", func(x *brokerstate.Handoff) {
			x.State, x.Failure = brokerstate.HandoffSpawnFailed, openErr.Error()
		})
		b.HandoffReceipt(ctx, out)
		return out, false, nil
	}
	h, _ = b.UpdateHandoff(ctx, h.ID, "handoff.opened", func(x *brokerstate.Handoff) { x.Opened = &opened })

	line := HandoffLine(pkg)
	if milestone {
		line = outboxsvc.MilestoneHandoffLine(dir)
	}
	typed := b.typeOnce(ctx, opened.TerminalID, assistant, line, func(receiver session.Session) error {
		if h.SessionBoards != nil && !b.pinHandoffSessionBoardReceiver(h.SessionBoards, receiver, h.Assistant) {
			return errors.New("handoff_receiver_unverified")
		}
		_, err := b.UpdateHandoff(ctx, h.ID, "handoff.typing", func(x *brokerstate.Handoff) {
			x.TypeAttemptedAt, x.SessionBoards = b.tasks.Now().Unix(), h.SessionBoards
		})
		return err
	})
	if typed != nil {
		h, _ = b.UpdateHandoff(ctx, h.ID, "handoff.spawn_failed", func(x *brokerstate.Handoff) {
			x.State, x.Failure = brokerstate.HandoffSpawnFailed, typed.Error()
		})
	} else {
		h, _ = b.UpdateHandoff(ctx, h.ID, "handoff.delivered", func(x *brokerstate.Handoff) {
			x.State, x.DeliveredAt = brokerstate.HandoffDelivered, b.tasks.Now().Unix()
		})
	}
	b.HandoffReceipt(ctx, h)
	return h, false, nil
}

// typeOnce waits for a composer, records the attempt, then types — the
// attempt is durable before the keystroke, so it is never made twice.
func (b *Coordination) typeOnce(ctx context.Context, terminalID, assistant, line string, attempt func(session.Session) error) error {
	receiver, err := b.waitComposer(ctx, terminalID, assistant, ComposerWait)
	if err != nil {
		return err
	}
	if err := attempt(receiver); err != nil {
		return err
	}
	return b.host.TypeLine(ctx, terminalID, line)
}

// HandoffReceipt tells the sender, once, whether the receiver was given the
// line: the Swift app's `handoff_receipt` notice, in its envelope.
func (b *Coordination) HandoffReceipt(ctx context.Context, h brokerstate.Handoff) {
	if h.FromTerm == "" || !b.host.CanType() {
		return
	}
	state, body := "picked_up", "The handoff line was typed into the receiver's composer."
	if h.State != brokerstate.HandoffDelivered {
		state, body = "first_line_failed", "The receiver was not given the handoff line: "+h.Failure
	}
	notice := map[string]any{
		"protocol": orchmodel.NoticeProtocol, "version": orchmodel.NoticeVersion, "kind": "handoff_receipt", "audience": "source",
		"handoff_id": h.ID, "assistant": h.Assistant, "project_dir": h.ProjectDir, "state": state, "body": body,
	}
	if h.Title != "" {
		notice["title"] = h.Title
	}
	encoded, err := json.Marshal(notice)
	if err != nil || strings.ContainsAny(string(encoded), "\n\r") {
		return
	}
	payload, _ := json.Marshal(outboxsvc.MessageEffect{Target: h.FromTerm, Source: "clawdline", Accepted: b.tasks.Now().Unix(),
		Wire: "<clawdline-notice>" + string(encoded) + "</clawdline-notice>"})
	accepted, _ := json.Marshal(map[string]any{"handoff": h.ID, "state": state})
	ids, err := b.tasks.Store.Outbox.RecordIntent(ctx,
		[]ledger.Event{{Kind: "handoff.receipt", Subject: h.ID, Payload: accepted}},
		[]ledger.Effect{{Kind: EffectHandoffReceipt, Subject: h.FromTerm, Payload: payload}})
	if err != nil {
		return
	}
	outcome := ""
	for _, res := range b.runtime.RunRecorded(ctx, ids) {
		outcome = res.Outcome
	}
	_, _ = b.UpdateHandoff(ctx, h.ID, "handoff.receipt."+state, func(x *brokerstate.Handoff) { x.Receipt = state + ": " + outcome })
}

// EffectHandoffReceipt types the handoff receipt into its sender. It is the
// message effect's handler under a name of its own, so a count of receipts is
// not a count of messages.
const EffectHandoffReceipt = "handoff.receipt"

// Handoffs is the newest handoffs first.
func (b *Coordination) Handoffs(ctx context.Context) ([]brokerstate.Handoff, error) {
	rows, err := b.tasks.Store.Handovers.ListOpened(ctx, ledger.TableHandoffs, brokerstate.HandoffListLimit)
	if err != nil {
		return nil, orchmodel.StoreError(err)
	}
	out := make([]brokerstate.Handoff, 0, len(rows))
	for _, o := range rows {
		if h, err := brokerstate.DecodeHandoff(o); err == nil {
			out = append(out, h)
		}
	}
	return out, nil
}

// HandoffByID reads one handoff.
func (b *Coordination) HandoffByID(ctx context.Context, id string) (brokerstate.Handoff, error) {
	o, err := b.tasks.Store.Handovers.ReadOpened(ctx, ledger.TableHandoffs, id)
	if errors.Is(err, ledger.ErrNoOpened) {
		return brokerstate.Handoff{}, orchmodel.Refuse(http.StatusNotFound, "not_found", "No handoff named that.")
	}
	if err != nil {
		return brokerstate.Handoff{}, orchmodel.StoreError(err)
	}
	return brokerstate.DecodeHandoff(o)
}

func (b *Coordination) UpdateHandoff(ctx context.Context, id, kind string, change func(*brokerstate.Handoff)) (brokerstate.Handoff, error) {
	var out brokerstate.Handoff
	_, err := b.tasks.Store.Handovers.UpdateOpened(ctx, ledger.TableHandoffs, id, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
		h, err := brokerstate.DecodeHandoff(o)
		if err != nil {
			return nil, nil, err
		}
		change(&h)
		out = h
		body, _ := json.Marshal(h)
		payload, _ := json.Marshal(map[string]any{"handoff": id, "state": h.State})
		return &ledger.Opened{ID: id, State: h.State, Record: body, CreatedAt: o.CreatedAt, UpdatedAt: b.tasks.Now()},
			[]ledger.Event{{Kind: kind, Subject: id, Payload: payload}}, nil
	})
	return out, err
}

func (b *Coordination) CreateOpened(ctx context.Context, table, id, state string, record any, kind string, now time.Time) error {
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"id": id, "state": state})
	return b.tasks.Store.Handovers.CreateOpened(ctx, table, ledger.Opened{ID: id, State: state, Record: body, CreatedAt: now, UpdatedAt: now},
		[]ledger.Event{{Kind: kind, Subject: id, Payload: payload}})
}
