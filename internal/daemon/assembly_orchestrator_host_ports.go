package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	orchmodel "github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type serverSquadPort struct {
	squadfiles.Publisher
	s *Server
}

func (serverSquadPort) SupportsAutoDispatch() bool { return true }

func (serverSquadPort) SupportsAutoAssignable() bool { return true }

func (serverSquadPort) SupportsResolveSnapshot() bool {
	return true
}

func (p serverSquadPort) AutoDispatchEnabled(ctx context.Context) (bool, error) {
	return squadAutoDispatchEnabled(p.s, ctx)
}

func (p serverSquadPort) AutoAssignable(ctx context.Context, personaID, projectPath string) (bool, error) {
	snapshot, err := ResolveSquadLaunch(p.s, ctx, personaID, projectPath)
	if err != nil {
		return false, err
	}
	return snapshot.AutoAssignEnabled, nil
}

func (p serverSquadPort) ResolveSnapshot(ctx context.Context, personaID, projectPath string) (json.RawMessage, error) {
	return resolveSquadSnapshot(p.s, ctx, personaID, projectPath)
}

type serverNotificationPort struct {
	s *Server
}

func (serverNotificationPort) SupportsPush() bool { return true }

func (serverNotificationPort) SupportsPushEnabled() bool { return true }

func (serverNotificationPort) SupportsBotPermission() bool { return false }

func applyPushDestination(ctx context.Context, dest outboxsvc.PushDestination) context.Context {
	target := ctx
	if dest.Bot != "" && dest.Conversation != "" {
		target = adapterpush.WithBotDestination(target, dest.Bot, dest.Conversation)
		if dest.Message != "" {
			target = adapterpush.WithBotMessage(target, dest.Message)
		}
		if dest.Permission != "" {
			target = adapterpush.WithBotDecision(target, dest.Permission)
		}
	}
	if dest.Quiet {
		target = adapterpush.WithQuiet(target)
	}
	return target
}

func (p serverNotificationPort) Send(ctx context.Context, title, body, terminal, tag string, dest outboxsvc.PushDestination) (int, int, error) {
	d, err := PushSend(p.s, applyPushDestination(ctx, dest), title, body, terminal, tag, "")
	return d.Sent, d.Failed, err
}

func (p serverNotificationPort) NotifyEnabled() bool {
	return agentNotifyEnabled(p.s)
}

func (p serverNotificationPort) PushEnabled(key string) bool {
	return notificationEnabled(p.s, key)
}

func (p serverNotificationPort) BotReplyLanguage() (string, bool) {
	return botReplyLanguage(p.s), true
}

func (serverNotificationPort) BotPermission(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
	return pa.PermissionOffer{}, errors.New("bot permission reader unavailable")
}

type serverSessionObserverPort struct {
	s *Server
}

func (p serverSessionObserverPort) WorkSessionTail(row session.Session) string {
	return rootReminderTail(p.s, row)
}

func (p serverSessionObserverPort) MessageSourceLabel(row session.Session) string {
	return publishedSessionLabel(p.s, row)
}

func (serverSessionObserverPort) SupportsAbsentOwnedRoot() bool { return true }

func (p serverSessionObserverPort) WithAbsentOwnedRoot(ctx context.Context, assistant session.Assistant, terminal string, record func() error) error {
	if h := ownedHost(p.s, assistant); h != nil {
		return h.WithAbsentTerminal(ctx, terminal, record)
	}
	return nil
}

func (p serverSessionObserverPort) MatchRootWorkProcess(a orchmodel.RootAssignment, target session.Session) bool {
	if match := orchestratorHooks(p.s).MatchRootWorkProcess; match != nil {
		return match(a, daemonports.SessionLive(target))
	}
	return false
}

func (serverSessionObserverPort) SupportsNoticeRead() bool { return true }

func (p serverSessionObserverPort) NoticeRead(ctx context.Context, root session.Session, noticeID string) (bool, error) {
	if root.Backend == session.BackendOwned && root.Binding == session.BindingProtocol && (root.Assistant == session.AssistantAntigravity || root.Assistant == session.AssistantGrok) {
		if h := ownedHost(p.s, root.Assistant); h != nil {
			return h.NoticeRead(ctx, root, noticeID)
		}
		return false, ownedAntigravityUnavailable()
	}
	h, ok := p.s.Inventory().Identity.(*transcript.Host)
	if !ok {
		return false, transcript.ErrNoNoticeRecord
	}
	return h.NoticeRead(ctx, root, noticeID)
}

// botLifecycleHost adapts Server's Bot caller identity and session-closure
// handlers to orchestrator.BotLifecycleHost.
type botLifecycleHost struct {
	s *Server
}

func (h botLifecycleHost) BotAgent(ctx context.Context, conversationID string) (botsvc.BotCaller, bool) {
	return brokerBotAgent(h.s, ctx, conversationID)
}

func (h botLifecycleHost) CloseBotRoot(ctx context.Context, a orchmodel.RootAssignment) error {
	return closeBotRoot(h.s, ctx, a)
}

func (h botLifecycleHost) CancelBotRoot(ctx context.Context, a orchmodel.RootAssignment, reason string) error {
	return cancelBotRoot(h.s, ctx, a, reason)
}

func (h botLifecycleHost) CloseBotChild(ctx context.Context, r brokerstate.Record) error {
	return closeBotChild(h.s, ctx, r)
}

// serverTerminalPort adapts Server's terminal lanes, keybinding check, and
// held/live screen readings to orchestrator.TerminalPort.
type serverTerminalPort struct {
	s *Server
}

func (serverTerminalPort) Supports(op brokerstate.TerminalOp) bool {
	switch op {
	case brokerstate.TerminalOpType,
		brokerstate.TerminalOpTypeBoundWork,
		brokerstate.TerminalOpSubmitHeld,
		brokerstate.TerminalOpTypePrepared,
		brokerstate.TerminalOpScreen:
		return true
	default:
		return false
	}
}

func (p serverTerminalPort) Type(ctx context.Context, terminalID, text string) error {
	_, err := actions(p.s).Send(ctx, terminalID, text)
	return err
}

func (p serverTerminalPort) TypeBoundWork(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error {
	return actions(p.s).SendBoundWork(ctx, target, text, before)
}

func (p serverTerminalPort) SubmitHeld(ctx context.Context, terminalID, typed string) error {
	_, err := actions(p.s).SubmitTyped(ctx, terminalID, typed)
	return err
}

func (p serverTerminalPort) TypePrepared(ctx context.Context, terminalID, text string, prepare outboxsvc.Prepare) error {
	_, err := actions(p.s).SendPrepared(ctx, terminalID, text, prepare)
	return err
}

func (serverTerminalPort) StashRebound() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude", "keybindings.json"))
	return err == nil && beatsvc.StashReboundIn(data)
}

func (p serverTerminalPort) Choosing(ctx context.Context, terminalID string) bool {
	for _, item := range p.s.reading(ctx).Sessions {
		if item.ID == terminalID {
			return item.Menu != nil
		}
	}
	return false
}

func (p serverTerminalPort) Screen(ctx context.Context, terminalID string) (string, bool) {
	for _, item := range p.s.reading(ctx).Sessions {
		if item.ID == terminalID {
			return p.s.Inventory().Screen.Capture(ctx, item)
		}
	}
	return "", false
}

// serverOwnedChildPort adapts Server's protocol-owned session and child hosts
// (Antigravity, Grok) to orchestrator.OwnedChildPort.
type serverOwnedChildPort struct {
	s *Server
}

func (serverOwnedChildPort) Supports(op brokerstate.OwnedChildOp) bool {
	switch op {
	case brokerstate.OwnedChildOpOpenChild,
		brokerstate.OwnedChildOpOpenSession,
		brokerstate.OwnedChildOpOpenSessionFor,
		brokerstate.OwnedChildOpCloseChild:
		return true
	default:
		return false
	}
}

func (p serverOwnedChildPort) Available(context.Context) bool {
	return ownedHost(p.s, session.AssistantAntigravity) != nil
}

func (p serverOwnedChildPort) ProviderAvailable(_ context.Context, assistant string) bool {
	return ownedHost(p.s, session.Assistant(assistant)) != nil
}

func (p serverOwnedChildPort) OpenChild(ctx context.Context, r brokerstate.Record, cwd, launchID string, files squadfiles.Files, workflow workflowlaunch.Prepared) (brokerstate.OwnedChild, error) {
	return openOwnedAntigravityChild(p.s, ctx, r, cwd, launchID, files, workflow)
}

func (p serverOwnedChildPort) OpenSession(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error) {
	place := projects.Place{Path: cwd, Label: name}
	starter := starter(p.s, readForStart(p.s, ctx))
	return openOwnedAssistant(p.s, ctx, starter, place, persona, model, addDirs, projects.AssistantAntigravity)
}

func (p serverOwnedChildPort) OpenSessionFor(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error) {
	return openOwnedAssistant(p.s, ctx, starter(p.s, readForStart(p.s, ctx)), projects.Place{Path: cwd, Label: name}, persona, model, addDirs, assistant)
}

func (p serverOwnedChildPort) CloseChild(ctx context.Context, pane, nativeID, cwd string) error {
	return stopOwnedAntigravityChild(p.s, ctx, pane, nativeID, cwd)
}

// serverLaunchPort adapts Server's project launch preparation helpers to
// orchestrator.LaunchPort.
type serverLaunchPort struct {
	s *Server
}

func (serverLaunchPort) TrustClaudeProject(dir string) error {
	config, err := projects.ClaudeConfigPath()
	if err != nil {
		return err
	}
	_, err = projects.TrustClaudeProject(config, dir)
	return err
}

func (p serverLaunchPort) Memory(dir string) string {
	return memoryLaunchText(p.s, dir)
}

func (serverLaunchPort) IntegrationInstructions(context.Context, string) (string, error) {
	return "", nil
}

func (serverLaunchPort) SupportsWorkflow() bool {
	return true
}

func (p serverLaunchPort) PrepareWorkflow(ctx context.Context, root, model, parent string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error) {
	return prepareWorkflowForAudience(p.s, ctx, root, model, parent, audience)
}

// BindOrchestratorPorts supplies the broker's terminal, Session, Board and notification adapters.
func BindOrchestratorPorts(s *Server, b *orchestrator.Broker) {
	b.Outbox.WorkUnitEdge = workUnitEdge(s)
	b.Outbox.TaskListChanged = func() {
		noteTaskListChanged(s)
	}
	b.Squad = serverSquadPort{s: s}
	b.OwnedChildren = serverOwnedChildPort{s}
	// The beat needs a fresh reading before it settles work or closes a Session.
	b.Live = func(ctx context.Context) []session.Session { return s.freshReading(ctx).Sessions }
	b.Reading = s.freshReading
	b.Sessions = serverSessionObserverPort{s}
	b.Bots.BotHost = botLifecycleHost{s}
	b.Bots.CallbackDaemonEnv = func() map[string]string { return daemonports.CallbackDaemonEnv(s.cfg) }
	b.TerminalIO = serverTerminalPort{s}
	b.Launcher = daemonports.NewSessionLauncher()
	b.Launch = serverLaunchPort{s}
	b.Outbox.RootAssignmentSettled = func(ctx context.Context, _ orchmodel.RootAssignment) {
		go settleAwaitedAssignments(s, context.WithoutCancel(ctx))
	}
	b.Outbox.RecordPlanReview = func(ctx context.Context, taskID string) error {
		_, err := workV2(s).AddPlanReviewFromTask(ctx, taskID)
		return err
	}
	b.Outbox.Notifications = serverNotificationPort{s}
	b.ModelAdmission = dispatchsvc.ModelAdmission{ModelOffered: func(agent string, model string) (bool, []string) {
		return modelOffered(s, agent, model)
	}}
}

func (serverTerminalPort) HoldsTyped(screen, typed string) bool {
	return terminal.HoldsTyped(screen, typed)
}
