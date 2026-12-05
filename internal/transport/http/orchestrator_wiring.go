package http

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Where the broker gets its hands.
//
// Every dependency below is a function rather than a held value, and that is
// the point: the broker's questions — which sessions are live, is that one
// showing a menu, which terminal does this machine open — are all about *now*,
// and a held answer is wrong by the time the next beat asks.
//
// *Now* is not one thing, though, and the two words for it are `freshReading`
// and `reading` (server.go). The beat's own reading of the machine decides
// whether a child's tab is still there, so it is taken for that call and never
// answered from one already on the shelf; everything the pass then asks about
// a row it has already read is answered from that same reading, because asking
// the machine again per task both costs a full scan and puts two decisions in
// one pass at two different moments.

// outboxFault is CLAWDLINE_NEXT_OUTBOX_FAULT: the name of an effect point
// (orchestrator effects.go — "committed", "started") at which this daemon
// kills itself, so that "the process died after the commit and before the
// effect" can be made to happen on the real daemon rather than argued about.
// Unset in every ordinary run.
func outboxFault() func(point string, e store.Effect) {
	want := os.Getenv("CLAWDLINE_NEXT_OUTBOX_FAULT")
	if want == "" {
		return nil
	}
	return func(point string, e store.Effect) {
		if point != want {
			return
		}
		log.Printf("orchestrator: CLAWDLINE_NEXT_OUTBOX_FAULT=%s: killing this daemon at effect %d", point, e.ID)
		if self, err := os.FindProcess(os.Getpid()); err == nil {
			_ = self.Kill()
		}
		select {}
	}
}

func newBroker(s *Server) *orchestrator.Broker {
	return &orchestrator.Broker{
		EffectFault: outboxFault(),
		Store:       s.store,
		// A task's admission and end, for the token ledger's work-unit
		// cursors (docs/token-ledger.md "One unit of work").
		WorkUnitEdge: s.workUnitEdge(),
		// A written task row, for the Cloud publisher that carries the task
		// list on its machine descriptor and otherwise has no way to know the
		// list moved but to read it (cloud.go, noteTaskListChanged).
		TaskListChanged:          s.noteTaskListChanged,
		SquadActorRequired:       true,
		SquadAutoDispatchEnabled: s.squadAutoDispatchEnabled,
		ResolveSquadSnapshot:     s.resolveSquadSnapshot,
		SquadAutoAssignable: func(ctx context.Context, personaID, projectPath string) (bool, error) {
			snapshot, err := s.ResolveSquadLaunch(ctx, personaID, projectPath)
			if err != nil {
				return false, err
			}
			return snapshot.AutoAssignEnabled, nil
		},
		OwnedChildAvailable: func(context.Context) bool { return s.antigravitySessions.Load() != nil },
		OpenOwnedChild:      s.openOwnedAntigravityChild,
		OwnedProviderAvailable: func(_ context.Context, assistant string) bool {
			return s.ownedHost(session.Assistant(assistant)) != nil
		},
		OpenOwnedSessionFor: func(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error) {
			return s.openOwnedAssistant(ctx, s.starter(s.readForStart(ctx)), projects.Place{Path: cwd, Label: name}, persona, model, addDirs, assistant)
		},
		OpenOwnedSession: func(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error) {
			place := projects.Place{Path: cwd, Label: name}
			starter := s.starter(s.readForStart(ctx))
			return s.openOwnedAntigravity(ctx, starter, place, persona, model, addDirs)
		},
		CloseOwnedChild: s.stopOwnedAntigravityChild,
		Tasks:           taskdir.New(s.cfg.Dir),
		Git:             git.New(),
		AssistantQuotas: func(now time.Time) ([]orchestrator.AssistantQuotaSnapshot, error) {
			rows := make([]orchestrator.AssistantQuotaSnapshot, 0, len(limits.Assistants))
			for _, id := range limits.Assistants {
				q := s.quotaReader().Quota(id, now)
				row := orchestrator.AssistantQuotaSnapshot{
					ID: id, Label: assistantLabel(id), Installed: q.Installed,
					Availability: string(q.Availability), ObservedAt: q.ObservedAt,
					Stale: q.Stale, ResetsAt: q.ResetsAt, Detail: q.Detail,
					LastKnown: string(q.LastKnown), UnknownReason: string(q.Reason),
					Windows: []orchestrator.AssistantQuotaWindow{},
				}
				if q.ObservedAt != nil {
					row.AgeSeconds = ageSeconds(*q.ObservedAt, now)
				}
				if q.FreshFor > 0 {
					fresh := q.FreshFor
					row.FreshForSeconds = &fresh
				}
				for _, window := range q.Windows {
					row.Windows = append(row.Windows, orchestrator.AssistantQuotaWindow{
						Name: window.Name, UsedPercent: window.UsedPercent,
						ResetsAt: window.ResetsAt, Hit: window.Hit,
					})
				}
				rows = append(rows, row)
			}
			return rows, nil
		},
		// The beat's own reading, and the only consumer that may not be
		// answered from a held one: it decides from this whether a child's tab
		// is still there, and that decision settles a task and closes a
		// session. A snapshot taken before the tab opened would be evidence of
		// something nobody observed (D05 ③).
		Live: func(ctx context.Context) []session.Session {
			return s.freshReading(ctx).Sessions
		},
		Reading: func(ctx context.Context) session.Inventory {
			return s.freshReading(ctx)
		},
		WorkSessionTail: s.rootReminderTail,
		WithAbsentOwnedRoot: func(ctx context.Context, assistant session.Assistant, terminal string, record func() error) error {
			if h := s.ownedHost(assistant); h != nil {
				return h.WithAbsentTerminal(ctx, terminal, record)
			}
			return nil
		},
		MessageSourceLabel: s.publishedSessionLabel,
		// A Bot's own agent is a caller, never a terminal (bot_agent_caller.go),
		// and a Bot closes or cancels Roots/Children through the agent close audit.
		BotHost:           botLifecycleHost{s},
		CallbackDaemonEnv: s.callbackDaemonEnv,
		Fault:             beatFault(),
		// Every line the broker types — a briefing, a completion notice, a
		// relayed message — goes through the same Actions.Send a person's send
		// does, and so through that terminal's one lane (D22): the broker and a
		// person can no longer type into one terminal at once.
		Type: func(ctx context.Context, terminalID, text string) error {
			_, err := s.actions().Send(ctx, terminalID, text)
			return err
		},
		TypeBoundWork: func(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error {
			return s.actions().SendBoundWork(ctx, target, text, before)
		},
		MatchRootWorkProcess: func(a orchestrator.RootAssignment, target session.Session) bool {
			return ownOpenedIdentity(a.Executor.TerminalID, a.Assistant, a.Executor.OpenedAt, a.BriefedAt,
				map[string]ownrecords.Live{target.ID: liveOf(target)}) != nil
		},
		// A child's briefing still held in its composer is pressed the way a
		// phone presses Enter on words a send left typed: read first, inside
		// the same lane, and refused unless the composer holds them.
		SubmitHeld: func(ctx context.Context, terminalID, typed string) error {
			_, err := s.actions().SubmitTyped(ctx, terminalID, typed)
			return err
		},
		// The completion notice's way past Claude Code's composer
		// (orchestrator stash.go): the same send, with a keystroke and a look
		// first, inside the same lane turn.
		TypePrepared: func(ctx context.Context, terminalID, text string, prepare orchestrator.Prepare) error {
			_, err := s.actions().SendPrepared(ctx, terminalID, text, prepare)
			return err
		},
		// Read at every stash, so a binding the person adds needs no restart.
		// Absent or unreadable is Claude Code's defaults.
		StashRebound: func() bool {
			home, err := os.UserHomeDir()
			if err != nil {
				return false
			}
			data, err := os.ReadFile(filepath.Join(home, ".claude", "keybindings.json"))
			return err == nil && orchestrator.StashReboundIn(data)
		},
		// A session showing a menu is read from the reading this daemon has
		// already taken, rather than by capturing its screen again: a second
		// capture is a second subprocess against a terminal somebody is typing
		// in, and the answer would be from a different moment anyway.
		//
		// Both of these are asked once per task inside a pass that has just
		// taken a reading of its own, so they read the held one. Scanning the
		// machine again per task was the amplification this change is about,
		// and the answer would be from a different moment than the one the
		// pass decided everything else on.
		Choosing: func(ctx context.Context, terminalID string) bool {
			for _, item := range s.reading(ctx).Sessions {
				if item.ID == terminalID {
					return item.Menu != nil
				}
			}
			return false
		},
		// The row is found in the held reading; the screen itself is captured
		// live, because what this answers is whether a briefing may be typed
		// into that tab now.
		Screen: func(ctx context.Context, terminalID string) (string, bool) {
			for _, item := range s.reading(ctx).Sessions {
				if item.ID == terminalID {
					return s.inventory.Screen.Capture(ctx, item)
				}
			}
			return "", false
		},
		// Whether a delivered completion notice is already in the root's
		// conversation, read from the root's own record by the same host that
		// names sessions. A daemon whose identity port is not that host reads
		// no records, and its notices are resent as before.
		NoticeRead: func(ctx context.Context, root session.Session, noticeID string) (bool, error) {
			if root.Backend == session.BackendOwned && root.Binding == session.BindingProtocol && (root.Assistant == session.AssistantAntigravity || root.Assistant == session.AssistantGrok) {
				if h := s.ownedHost(root.Assistant); h != nil {
					return h.NoticeRead(ctx, root, noticeID)
				}
				return false, ownedAntigravityUnavailable()
			}
			h, ok := s.inventory.Identity.(*transcript.Host)
			if !ok {
				return false, transcript.ErrNoNoticeRecord
			}
			return h.NoticeRead(ctx, root, noticeID)
		},
		Launcher: newLauncher(),
		// Every session the broker opens in a Project — a child, a handoff,
		// a Board item's Session — is given that Project's shared memory.
		Memory:                     s.memoryLaunchText,
		PrepareWorkflow:            s.prepareWorkflow,
		PrepareWorkflowForAudience: s.prepareWorkflowForAudience,
		// The person decided that asking for a new Claude Code session in a
		// registered project answers Claude Code's workspace-trust question
		// for that folder (projects.TrustClaudeProject).
		TrustClaudeProject: func(dir string) error {
			config, err := projects.ClaudeConfigPath()
			if err != nil {
				return err
			}
			_, err = projects.TrustClaudeProject(config, dir)
			return err
		},
		// A Board item's new Session that stopped on a dialog is finished
		// once the person answered it or closed its tab. Off the beat: the
		// finish waits up to two seconds for the Session's conversation id.
		RootAssignmentSettled: func(ctx context.Context, _ orchestrator.RootAssignment) {
			go s.settleAwaitedAssignments(context.WithoutCancel(ctx))
		},
		// A scheduled Codex run's conversation leaves Codex's list once its
		// tab is closed, when its schedule asks (conversation_archive.go).
		ArchiveConversation: func(ctx context.Context, assistant, conversation string) error {
			if assistant != projects.AssistantCodex {
				return errors.New("archiving is supported for Codex conversations only")
			}
			return projects.CodexArchive(ctx, conversation)
		},
		RecordPlanReview: func(ctx context.Context, taskID string) error {
			_, err := s.workV2().AddPlanReviewFromTask(ctx, taskID)
			return err
		},
		// A Claude session this broker opens answers in Clawdline's language
		// unless the person chose one in Claude Code (projects.ClaudeLanguage).
		ClaudeSetsLanguage: claudeSetsLanguage,
		// What this machine's terminals can do, asked before a dispatch is
		// admitted (orchestrator capability.go, W7).
		TerminalCapabilities: terminal.NewLauncher().Capabilities,
		Lanes:                app.TerminalLanes(),
		Terminal: func() projects.TerminalChoice {
			values, err := nextconfig.Open(s.cfg.Dir).Read()
			if err != nil {
				return projects.TerminalAuto
			}
			choice, _ := values.String("terminal")
			return projects.ParseTerminalChoice(choice)
		},
		Policy: func() (string, string) { return dispatchPolicy(s.cfg.Dir) },
		// Both of the broker's pushes — a child's own /notify and a dead
		// letter (D24) — go the way every push from this daemon goes: the
		// subscription store with its register limit, the sender with its
		// bounded retries (push.go, after C2).
		Push: func(ctx context.Context, title, body, terminal, tag string) (int, int, error) {
			d, err := s.PushSend(ctx, title, body, terminal, tag, "")
			return d.Sent, d.Failed, err
		},
		// The person's switch for agent-authored pushes, read at every
		// notification so turning it off needs no restart. Absent or
		// unreadable is the setting's default, on.
		NotifyEnabled: s.agentNotifyEnabled,
		PushEnabled:   s.notificationEnabled,
		BotPresence:   &orchestrator.BotPresence{},
		ProcessStart:  ownrecords.ProcessStart,
		LeaseLine:     int(CapacityLimit(capacity.LeasesQueue)),
		OpenWaits:     int(CapacityLimit(capacity.WaitsOpen)),
		Port:          s.cfg.Port,
		Dir:           s.cfg.Dir,
		Language:      brokerLanguage(s),
		MaxChildren:   brokerMaxChildren(s),
		// W6 (handover.go): the finished child's linger, and the sweep.
		ChildLinger: func() time.Duration { return brokerChildLinger(s) },
		// Read at every launch, so a change restarts nothing (compact.go).
		AutoCompactWindow: func() int64 { return brokerAutoCompactWindow(s) },
		// The same live-read rule as terminal and compaction: the next launch
		// sees a saved default without restarting the daemon.
		DefaultModel:   func(assistant string) string { return brokerDefaultModel(s, assistant) },
		ModelAdmission: orchestrator.ModelAdmission{ModelOffered: s.modelOffered},
		DefaultReasoningEffort: func(assistant string) string {
			values, err := nextconfig.Open(s.cfg.Dir).Read()
			if err != nil {
				return ""
			}
			return nextconfig.DefaultEffort(values, assistant)
		},

		ReclaimAuto:            os.Getenv("CLAWDLINE_NEXT_RECLAIM") != "off",
		AsyncResourceAdmission: true,
		ReclaimGrace:           reclaimGrace(),
	}
}

// brokerDefaultModel reads one assistant's machine-wide launch default. A
// broken or hand-edited invalid value is provider default, never a failed
// launch; the settings route refuses such a value before it reaches the file.
func brokerDefaultModel(s *Server, assistant string) string {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err != nil {
		return ""
	}
	return nextconfig.DefaultModel(values, assistant)
}

// claudeSetsLanguage is whether the person's Claude Code settings file names a
// response language. A home that cannot be found counts as one that does, so
// nothing is overridden on a guess.
func claudeSetsLanguage() bool {
	path, err := projects.ClaudeSettingsPath()
	if err != nil {
		return true
	}
	return projects.ClaudeSetsLanguage(path)
}

// brokerChildLinger is the `orchestrator_child_linger` setting in seconds;
// -1 leaves a finished child open for good, and absent is the Swift app's
// three minutes.
func brokerChildLinger(s *Server) time.Duration {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err == nil {
		if n, ok := values.Number("orchestrator_child_linger"); ok {
			if n < 0 {
				return -1
			}
			return time.Duration(n) * time.Second
		}
	}
	return orchestrator.LingerDefault
}

// brokerAutoCompactWindow is the `claude_auto_compact_window` setting: the
// window Claude sessions this daemon opens compact at, 0 for none. Absent,
// unreadable or not a whole number is none, the setting's default; the broker
// reads a value out of range as none too.
func brokerAutoCompactWindow(s *Server) int64 {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err != nil {
		return 0
	}
	n, ok := values.Number("claude_auto_compact_window")
	if !ok || n != float64(int64(n)) {
		return 0
	}
	return int64(n)
}

// reclaimGrace is CLAWDLINE_NEXT_RECLAIM_GRACE, for a disposable daemon's
// walk of the sweep: a Go duration, where "0s" is no grace at all. Unset is
// the broker's default of twenty-four hours.
func reclaimGrace() time.Duration {
	raw := os.Getenv("CLAWDLINE_NEXT_RECLAIM_GRACE")
	if raw == "" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		log.Printf("orchestrator: CLAWDLINE_NEXT_RECLAIM_GRACE=%q is not a duration; the default grace stands", raw)
		return 0
	}
	if d == 0 {
		return -1
	}
	return d
}

// dispatchPolicy is this Mac's house rules, read at every dispatch so that a
// person editing them does not have to restart anything: the base and the
// person's local file, apart, because only the broker's composition knows
// which of the two may be cut (orchestrator.ComposePolicy, D23 ①).
//
// The base is this daemon's own, shipped in the repository and projected into
// its directory at start (orchestrator.ProjectPolicy, D23 ③). The local file
// is the person's and is never written here. The retired Swift app's copy
// under ~/.config/clawdline is no longer a fallback (docs/cutover.md §7). A
// file that cannot be read is an empty one, which was the Swift app's reading
// too: the policy is advice to a child.
func dispatchPolicy(dir string) (base, local string) {
	base, local, _ = orchestrator.ReadPolicy(dir)
	return base, local
}

func brokerLanguage(s *Server) string {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err == nil {
		if lang, ok := values.String("language"); ok && lang != "" {
			return lang
		}
	}
	// Keep the pre-localization authoring fallback independently of product
	// copy. A new English UI default is not an instruction to existing agents.
	return agentVoiceFallbackLanguage
}

func brokerMaxChildren(s *Server) int {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err == nil {
		if n, ok := values.Number("orchestrator_max_children"); ok && n > 0 {
			return int(n)
		}
	}
	return 5
}

// StartBroker runs the beat that collects results and pumps notices, under
// the supervisor that recovers it when it panics (orchestrator/observe.go).
//
// It is started by the daemon rather than by the first request, because a child
// that finished while nobody was looking has still finished, and its root is
// waiting for a line in its own tab.
func (s *Server) StartBroker(ctx context.Context) {
	// The shipped house rules, where a person can read them (D23 ③).
	if wrote, err := orchestrator.ProjectPolicy(s.cfg.Dir); err != nil {
		log.Printf("orchestrator: the dispatch policy could not be projected into %s: %v", s.cfg.Dir, err)
	} else if wrote {
		log.Printf("orchestrator: projected the shipped dispatch policy into %s", s.cfg.Dir)
	}
	tick := 5 * time.Second
	if v := os.Getenv("CLAWDLINE_NEXT_BEAT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			tick = d
		}
	}
	// A Board assignment whose Root was settled while no daemon listened.
	go s.settleAwaitedAssignments(ctx)
	go s.broker.Run(ctx, tick, nil)
	// A Session's own close waiting for its turn to end, on the same beat;
	// a pass with nothing waiting reads nothing.
	go s.runScheduledCloses(ctx, tick)
	go s.runWorkAutoClose(ctx, tick)
}

// StartWorkGateCoordinator starts after StartBroker so every durable checker
// intent has a running broker to reconcile with. One pass is bounded by the
// contract; errors delay only the next tick and never discard a due row.
func (s *Server) StartWorkGateCoordinator(ctx context.Context) {
	coordinator := &app.WorkGateCoordinator{Store: s.store, Broker: s.broker,
		SendFeedback: func(ctx context.Context, conversation, body string) error {
			_, err := s.actions().SendIfIdle(ctx, conversation, body)
			return err
		},
		OwnerLive: func(ctx context.Context, conversation string) bool {
			_, err := s.actions().Find(ctx, conversation)
			return err == nil
		},
		NotifyUser: func(ctx context.Context, title, body string) error {
			_, err := s.broker.MachineNotify(ctx, title, body, "")
			return err
		}}
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			if _, err := coordinator.Pass(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("verification coordinator: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// botLifecycleHost adapts Server's Bot caller identity and session-closure
// handlers to orchestrator.BotLifecycleHost.
type botLifecycleHost struct {
	s *Server
}

func (h botLifecycleHost) BotAgent(ctx context.Context, conversationID string) (orchestrator.BotCaller, bool) {
	return h.s.brokerBotAgent(ctx, conversationID)
}

func (h botLifecycleHost) CloseBotRoot(ctx context.Context, a orchestrator.RootAssignment) error {
	return h.s.closeBotRoot(ctx, a)
}

func (h botLifecycleHost) CancelBotRoot(ctx context.Context, a orchestrator.RootAssignment, reason string) error {
	return h.s.cancelBotRoot(ctx, a, reason)
}

func (h botLifecycleHost) CloseBotChild(ctx context.Context, r orchestrator.Record) error {
	return h.s.closeBotChild(ctx, r)
}
