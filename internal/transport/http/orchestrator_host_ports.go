package http

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type serverSquadPort struct {
	s *Server
}

func (serverSquadPort) SupportsAutoDispatch() bool   { return true }
func (serverSquadPort) SupportsAutoAssignable() bool { return true }
func (serverSquadPort) SupportsResolveSnapshot() bool {
	return true
}

func (p serverSquadPort) AutoDispatchEnabled(ctx context.Context) (bool, error) {
	return p.s.squadAutoDispatchEnabled(ctx)
}

func (p serverSquadPort) AutoAssignable(ctx context.Context, personaID, projectPath string) (bool, error) {
	snapshot, err := p.s.ResolveSquadLaunch(ctx, personaID, projectPath)
	if err != nil {
		return false, err
	}
	return snapshot.AutoAssignEnabled, nil
}

func (p serverSquadPort) ResolveSnapshot(ctx context.Context, personaID, projectPath string) (json.RawMessage, error) {
	return p.s.resolveSquadSnapshot(ctx, personaID, projectPath)
}

type serverNotificationPort struct {
	s *Server
}

func (serverNotificationPort) SupportsPush() bool          { return true }
func (serverNotificationPort) SupportsPushEnabled() bool   { return true }
func (serverNotificationPort) SupportsBotPermission() bool { return false }

func applyPushDestination(ctx context.Context, dest orchestrator.PushDestination) context.Context {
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

func (p serverNotificationPort) Send(ctx context.Context, title, body, terminal, tag string, dest orchestrator.PushDestination) (int, int, error) {
	d, err := p.s.PushSend(applyPushDestination(ctx, dest), title, body, terminal, tag, "")
	return d.Sent, d.Failed, err
}

func (p serverNotificationPort) NotifyEnabled() bool {
	return p.s.agentNotifyEnabled()
}

func (p serverNotificationPort) PushEnabled(key string) bool {
	return p.s.notificationEnabled(key)
}

func (p serverNotificationPort) BotReplyLanguage() (string, bool) {
	return p.s.botReplyLanguage(), true
}

func (serverNotificationPort) BotPermission(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
	return pa.PermissionOffer{}, errors.New("bot permission reader unavailable")
}

type serverSessionObserverPort struct {
	s *Server
}

func (p serverSessionObserverPort) WorkSessionTail(row session.Session) string {
	return p.s.rootReminderTail(row)
}

func (p serverSessionObserverPort) MessageSourceLabel(row session.Session) string {
	return p.s.publishedSessionLabel(row)
}

func (serverSessionObserverPort) SupportsAbsentOwnedRoot() bool { return true }

func (p serverSessionObserverPort) WithAbsentOwnedRoot(ctx context.Context, assistant session.Assistant, terminal string, record func() error) error {
	if h := p.s.ownedHost(assistant); h != nil {
		return h.WithAbsentTerminal(ctx, terminal, record)
	}
	return nil
}

func (p serverSessionObserverPort) MatchRootWorkProcess(a orchestrator.RootAssignment, target session.Session) bool {
	if match := p.s.orchestratorHooks().MatchRootWorkProcess; match != nil {
		return match(a, liveOf(target))
	}
	return false
}

func (serverSessionObserverPort) SupportsNoticeRead() bool { return true }

func (p serverSessionObserverPort) NoticeRead(ctx context.Context, root session.Session, noticeID string) (bool, error) {
	if root.Backend == session.BackendOwned && root.Binding == session.BindingProtocol && (root.Assistant == session.AssistantAntigravity || root.Assistant == session.AssistantGrok) {
		if h := p.s.ownedHost(root.Assistant); h != nil {
			return h.NoticeRead(ctx, root, noticeID)
		}
		return false, ownedAntigravityUnavailable()
	}
	h, ok := p.s.inventory.Identity.(*transcript.Host)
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

// serverTerminalPort adapts Server's terminal lanes, keybinding check, and
// held/live screen readings to orchestrator.TerminalPort.
type serverTerminalPort struct {
	s *Server
}

func (serverTerminalPort) Supports(op orchestrator.TerminalOp) bool {
	switch op {
	case orchestrator.TerminalOpType,
		orchestrator.TerminalOpTypeBoundWork,
		orchestrator.TerminalOpSubmitHeld,
		orchestrator.TerminalOpTypePrepared,
		orchestrator.TerminalOpScreen:
		return true
	default:
		return false
	}
}

func (p serverTerminalPort) Type(ctx context.Context, terminalID, text string) error {
	_, err := p.s.actions().Send(ctx, terminalID, text)
	return err
}

func (p serverTerminalPort) TypeBoundWork(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error {
	return p.s.actions().SendBoundWork(ctx, target, text, before)
}

func (p serverTerminalPort) SubmitHeld(ctx context.Context, terminalID, typed string) error {
	_, err := p.s.actions().SubmitTyped(ctx, terminalID, typed)
	return err
}

func (p serverTerminalPort) TypePrepared(ctx context.Context, terminalID, text string, prepare orchestrator.Prepare) error {
	_, err := p.s.actions().SendPrepared(ctx, terminalID, text, prepare)
	return err
}

func (serverTerminalPort) StashRebound() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude", "keybindings.json"))
	return err == nil && orchestrator.StashReboundIn(data)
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
			return p.s.inventory.Screen.Capture(ctx, item)
		}
	}
	return "", false
}

// serverOwnedChildPort adapts Server's protocol-owned session and child hosts
// (Antigravity, Grok) to orchestrator.OwnedChildPort.
type serverOwnedChildPort struct {
	s *Server
}

func (serverOwnedChildPort) Supports(op orchestrator.OwnedChildOp) bool {
	switch op {
	case orchestrator.OwnedChildOpOpenChild,
		orchestrator.OwnedChildOpOpenSession,
		orchestrator.OwnedChildOpOpenSessionFor,
		orchestrator.OwnedChildOpCloseChild:
		return true
	default:
		return false
	}
}

func (p serverOwnedChildPort) Available(context.Context) bool {
	return p.s.ownedHost(session.AssistantAntigravity) != nil
}

func (p serverOwnedChildPort) ProviderAvailable(_ context.Context, assistant string) bool {
	return p.s.ownedHost(session.Assistant(assistant)) != nil
}

func (p serverOwnedChildPort) OpenChild(ctx context.Context, r orchestrator.Record, cwd, launchID string, files squadfiles.Files, workflow workflowlaunch.Prepared) (orchestrator.OwnedChild, error) {
	return p.s.openOwnedAntigravityChild(ctx, r, cwd, launchID, files, workflow)
}

func (p serverOwnedChildPort) OpenSession(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error) {
	place := projects.Place{Path: cwd, Label: name}
	starter := p.s.starter(p.s.readForStart(ctx))
	return p.s.openOwnedAssistant(ctx, starter, place, persona, model, addDirs, projects.AssistantAntigravity)
}

func (p serverOwnedChildPort) OpenSessionFor(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error) {
	return p.s.openOwnedAssistant(ctx, p.s.starter(p.s.readForStart(ctx)), projects.Place{Path: cwd, Label: name}, persona, model, addDirs, assistant)
}

func (p serverOwnedChildPort) CloseChild(ctx context.Context, pane, nativeID, cwd string) error {
	return p.s.stopOwnedAntigravityChild(ctx, pane, nativeID, cwd)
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
	return p.s.memoryLaunchText(dir)
}

func (serverLaunchPort) IntegrationInstructions(context.Context, string) (string, error) {
	return "", nil
}

func (serverLaunchPort) SupportsWorkflow() bool {
	return true
}

func (p serverLaunchPort) PrepareWorkflow(ctx context.Context, root, model, parent string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error) {
	return p.s.prepareWorkflowForAudience(ctx, root, model, parent, audience)
}

// AgentLanguage reads the machine-wide default reply language for Agents.
func AgentLanguage(dir string) string {
	values, err := nextconfig.Open(dir).Read()
	if err == nil {
		if lang, ok := values.String("language"); ok && lang != "" {
			return lang
		}
	}
	// Keep the pre-localization authoring fallback independently of product
	// copy. A new English UI default is not an instruction to existing agents.
	return AgentVoiceFallbackLanguage
}

// BindOrchestratorPorts supplies terminal, Session, Board, and notification adapters
// whose implementations are still shared with core transport handlers.
func (s *Server) BindOrchestratorPorts(b *orchestrator.Broker) {
	b.WorkUnitEdge = s.workUnitEdge()
	b.TaskListChanged = s.noteTaskListChanged
	b.Squad = serverSquadPort{s}
	b.OwnedChildren = serverOwnedChildPort{s}
	// The beat needs a fresh reading before it settles work or closes a Session.
	b.Live = func(ctx context.Context) []session.Session { return s.freshReading(ctx).Sessions }
	b.Reading = s.freshReading
	b.Sessions = serverSessionObserverPort{s}
	b.BotHost = botLifecycleHost{s}
	b.CallbackDaemonEnv = s.callbackDaemonEnv
	b.TerminalIO = serverTerminalPort{s}
	b.Launcher = newLauncher()
	b.Launch = serverLaunchPort{s}
	b.RootAssignmentSettled = func(ctx context.Context, _ orchestrator.RootAssignment) {
		go s.settleAwaitedAssignments(context.WithoutCancel(ctx))
	}
	b.RecordPlanReview = func(ctx context.Context, taskID string) error {
		_, err := s.workV2().AddPlanReviewFromTask(ctx, taskID)
		return err
	}
	b.Notifications = serverNotificationPort{s}
	b.ModelAdmission = orchestrator.ModelAdmission{ModelOffered: s.modelOffered}
}
