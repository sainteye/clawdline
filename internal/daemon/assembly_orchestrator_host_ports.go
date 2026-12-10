package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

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
	a *orchestratorAssembly
}

func (serverSquadPort) SupportsAutoDispatch() bool { return true }

func (serverSquadPort) SupportsAutoAssignable() bool { return true }

func (serverSquadPort) SupportsResolveSnapshot() bool { return true }

func (p serverSquadPort) AutoDispatchEnabled(ctx context.Context) (bool, error) {
	return p.a.integrations.squadAutoDispatchEnabled(ctx)
}

func (p serverSquadPort) AutoAssignable(ctx context.Context, personaID, projectPath string) (bool, error) {
	snapshot, err := p.a.integrations.resolveSquadLaunch(ctx, personaID, projectPath)
	if err != nil {
		return false, err
	}
	return snapshot.AutoAssignEnabled, nil
}

func (p serverSquadPort) ResolveSnapshot(ctx context.Context, personaID, projectPath string) (json.RawMessage, error) {
	return p.a.integrations.resolveSquadSnapshot(ctx, personaID, projectPath)
}

type serverNotificationPort struct {
	a *orchestratorAssembly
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
	d, err := p.a.configCloud.pushSend(applyPushDestination(ctx, dest), title, body, terminal, tag, "")
	return d.Sent, d.Failed, err
}

func (p serverNotificationPort) NotifyEnabled() bool {
	return p.a.configCloud.agentNotifyEnabled()
}

func (p serverNotificationPort) PushEnabled(key string) bool {
	return p.a.configCloud.notificationEnabled(key)
}

func (p serverNotificationPort) BotReplyLanguage() (string, bool) {
	if p.a.ext != nil && p.a.ext.projectAssistants != nil {
		return p.a.ext.projectAssistants.BotReplyLanguage(), true
	}
	return p.a.configCloud.productLanguage(), true
}

func (serverNotificationPort) BotPermission(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
	return pa.PermissionOffer{}, errors.New("bot permission reader unavailable")
}

type serverSessionObserverPort struct {
	a *orchestratorAssembly
}

func (p serverSessionObserverPort) WorkSessionTail(row session.Session) string {
	if p.a.ext != nil && p.a.ext.work.RootReminderTail != nil {
		return p.a.ext.work.RootReminderTail(row)
	}
	return ""
}

func (p serverSessionObserverPort) MessageSourceLabel(row session.Session) string {
	if p.a.ext != nil && p.a.ext.sessionFeatures.PublishedLabel != nil {
		return p.a.ext.sessionFeatures.PublishedLabel(row)
	}
	return ""
}

func (serverSessionObserverPort) SupportsAbsentOwnedRoot() bool { return true }

func (p serverSessionObserverPort) WithAbsentOwnedRoot(ctx context.Context, assistant session.Assistant, terminal string, record func() error) error {
	if h := p.a.integrations.ownedHost(assistant); h != nil {
		return h.WithAbsentTerminal(ctx, terminal, record)
	}
	return nil
}

func (p serverSessionObserverPort) MatchRootWorkProcess(a orchmodel.RootAssignment, target session.Session) bool {
	if p.a.ext != nil && p.a.ext.orchestrator.MatchRootWorkProcess != nil {
		return p.a.ext.orchestrator.MatchRootWorkProcess(a, daemonports.SessionLive(target))
	}
	return false
}

func (serverSessionObserverPort) SupportsNoticeRead() bool { return true }

func (p serverSessionObserverPort) NoticeRead(ctx context.Context, root session.Session, noticeID string) (bool, error) {
	if root.Backend == session.BackendOwned && root.Binding == session.BindingProtocol && (root.Assistant == session.AssistantAntigravity || root.Assistant == session.AssistantGrok) {
		if h := p.a.integrations.ownedHost(root.Assistant); h != nil {
			return h.NoticeRead(ctx, root, noticeID)
		}
		return false, ownedAntigravityUnavailable()
	}
	h, ok := p.a.host.sessionProviders().Inventory().Identity.(*transcript.Host)
	if !ok {
		return false, transcript.ErrNoNoticeRecord
	}
	return h.NoticeRead(ctx, root, noticeID)
}

// botLifecycleHost adapts the daemon's Bot caller identity and session-closure
// handlers to orchestrator.BotLifecycleHost.
type botLifecycleHost struct {
	a *orchestratorAssembly
}

func (h botLifecycleHost) BotAgent(ctx context.Context, conversationID string) (botsvc.BotCaller, bool) {
	if h.a.ext != nil && h.a.ext.projectAssistants != nil {
		return h.a.ext.projectAssistants.BrokerBotAgent(ctx, conversationID)
	}
	return botsvc.BotCaller{}, false
}

func (h botLifecycleHost) BotCallbackAgent(bindingID string) (botsvc.BotCaller, bool) {
	if h.a.ext != nil && h.a.ext.projectAssistants != nil {
		return h.a.ext.projectAssistants.BrokerBotCallbackAgent(bindingID)
	}
	return botsvc.BotCaller{}, false
}

func (h botLifecycleHost) CloseBotRoot(ctx context.Context, a orchmodel.RootAssignment) error {
	return h.a.lifecycle.closeBotRoot(ctx, a)
}

func (h botLifecycleHost) CancelBotRoot(ctx context.Context, a orchmodel.RootAssignment, reason string) error {
	return h.a.lifecycle.cancelBotRoot(ctx, a, reason)
}

func (h botLifecycleHost) CloseBotChild(ctx context.Context, r brokerstate.Record) error {
	return h.a.lifecycle.closeBotChild(ctx, r)
}

// serverTerminalPort adapts the daemon's terminal lanes, keybinding check, and
// held/live screen readings to orchestrator.TerminalPort.
type serverTerminalPort struct {
	a *orchestratorAssembly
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
	_, err := p.a.sessions.actions().Send(ctx, terminalID, text)
	return err
}

func (p serverTerminalPort) TypeBoundWork(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error {
	return p.a.sessions.actions().SendBoundWork(ctx, target, text, before)
}

func (p serverTerminalPort) SubmitHeld(ctx context.Context, terminalID, typed string) error {
	_, err := p.a.sessions.actions().SubmitTyped(ctx, terminalID, typed)
	return err
}

func (p serverTerminalPort) TypePrepared(ctx context.Context, terminalID, text string, prepare outboxsvc.Prepare) error {
	_, err := p.a.sessions.actions().SendPrepared(ctx, terminalID, text, prepare)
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
	for _, item := range p.a.host.sessionProviders().Reading(ctx).Sessions {
		if item.ID == terminalID {
			return item.Menu != nil
		}
	}
	return false
}

func (p serverTerminalPort) Screen(ctx context.Context, terminalID string) (string, bool) {
	providers := p.a.host.sessionProviders()
	for _, item := range providers.Reading(ctx).Sessions {
		if item.ID == terminalID {
			return providers.Inventory().Screen.Capture(ctx, item)
		}
	}
	return "", false
}

// serverOwnedChildPort adapts protocol-owned session and child hosts
// (Antigravity, Grok) to orchestrator.OwnedChildPort.
type serverOwnedChildPort struct {
	a *orchestratorAssembly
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
	return p.a.integrations.ownedHost(session.AssistantAntigravity) != nil
}

func (p serverOwnedChildPort) ProviderAvailable(_ context.Context, assistant string) bool {
	return p.a.integrations.ownedHost(session.Assistant(assistant)) != nil
}

func (p serverOwnedChildPort) OpenChild(ctx context.Context, r brokerstate.Record, cwd, launchID string, files squadfiles.Files, workflow workflowlaunch.Prepared) (brokerstate.OwnedChild, error) {
	if p.a.ext != nil && p.a.ext.antigravity != nil {
		return p.a.ext.antigravity.OpenOwnedChild(ctx, r, cwd, launchID, files, workflow)
	}
	return brokerstate.OwnedChild{}, ownedAntigravityUnavailable()
}

func (p serverOwnedChildPort) OpenSession(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error) {
	place := projects.Place{Path: cwd, Label: name}
	st := p.a.sessions.starter(p.a.sessions.readForStart(ctx))
	return p.a.integrations.openOwnedAssistant(ctx, st, place, persona, model, addDirs, projects.AssistantAntigravity)
}

func (p serverOwnedChildPort) OpenSessionFor(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error) {
	st := p.a.sessions.starter(p.a.sessions.readForStart(ctx))
	return p.a.integrations.openOwnedAssistant(ctx, st, projects.Place{Path: cwd, Label: name}, persona, model, addDirs, assistant)
}

func (p serverOwnedChildPort) CloseChild(ctx context.Context, pane, nativeID, cwd string) error {
	if p.a.ext != nil && p.a.ext.antigravity != nil {
		return p.a.ext.antigravity.StopOwnedChild(ctx, pane, nativeID, cwd)
	}
	return ownedAntigravityUnavailable()
}

// serverLaunchPort adapts project launch preparation helpers to orchestrator.LaunchPort.
type serverLaunchPort struct {
	a *orchestratorAssembly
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
	return p.a.projects.memoryLaunchText(dir)
}

func (serverLaunchPort) IntegrationInstructions(context.Context, string) (string, error) {
	return "", nil
}

func (serverLaunchPort) SupportsWorkflow() bool { return true }

func (p serverLaunchPort) PrepareWorkflow(ctx context.Context, root, model, parent string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error) {
	return p.a.prepareWorkflowForAudience(ctx, root, model, parent, audience)
}

// bindPorts supplies the broker's terminal, Session, Board and notification adapters.
func (a *orchestratorAssembly) bindPorts(b *orchestrator.Broker) {
	b.Ledger.Outbox.WorkUnitEdge = func(taskID, edge, outcome string, at time.Time) {
		if a.ext != nil && a.ext.observability != nil {
			a.ext.observability.WorkUnitEdge(taskID, edge, outcome, at)
		}
	}
	b.Ledger.Outbox.TaskListChanged = a.configCloud.noteTaskListChanged
	b.Dispatch.Squad = serverSquadPort{a: a}
	b.Host.OwnedChildren = serverOwnedChildPort{a: a}
	// The beat needs a fresh reading before it settles work or closes a Session.
	b.Host.Live = func(ctx context.Context) []session.Session {
		return a.host.sessionProviders().FreshReading(ctx).Sessions
	}
	b.Beat.Reading = func(ctx context.Context) session.Inventory { return a.host.sessionProviders().FreshReading(ctx) }
	b.Host.Sessions = serverSessionObserverPort{a: a}
	b.Bots.BotHost = botLifecycleHost{a: a}
	b.Bots.CallbackDaemonEnv = func() map[string]string { return daemonports.CallbackDaemonEnv(a.host.config()) }
	b.Host.TerminalIO = serverTerminalPort{a: a}
	b.Host.Launcher = daemonports.NewSessionLauncher()
	b.Host.Launch = serverLaunchPort{a: a}
	b.Ledger.Outbox.RootAssignmentSettled = func(ctx context.Context, _ orchmodel.RootAssignment) {
		go a.work.settleAwaitedAssignments(context.WithoutCancel(ctx))
	}
	b.Ledger.Outbox.RecordPlanReview = func(ctx context.Context, taskID string) error {
		_, err := a.work.workV2().AddPlanReviewFromTask(ctx, taskID)
		return err
	}
	b.Ledger.Outbox.Notifications = serverNotificationPort{a: a}
	b.Dispatch.ModelAdmission = dispatchsvc.ModelAdmission{ModelOffered: a.configCloud.modelOffered}
}

func (serverTerminalPort) HoldsTyped(screen, typed string) bool {
	return terminal.HoldsTyped(screen, typed)
}
