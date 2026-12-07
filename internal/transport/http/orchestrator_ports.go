package http

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/adapters/whisper"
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
		if dest.Quiet {
			target = adapterpush.WithQuiet(target)
		}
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

func (serverSessionObserverPort) MatchRootWorkProcess(a orchestrator.RootAssignment, target session.Session) bool {
	return ownOpenedIdentity(a.Executor.TerminalID, a.Assistant, a.Executor.OpenedAt, a.BriefedAt,
		map[string]ownrecords.Live{target.ID: liveOf(target)}) != nil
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

type serverSettingsPolicyPort struct {
	s *Server
}

func (p serverSettingsPolicyPort) Terminal() projects.TerminalChoice {
	values, err := nextconfig.Open(p.s.cfg.Dir).Read()
	if err != nil {
		return projects.TerminalAuto
	}
	choice, _ := values.String("terminal")
	return projects.ParseTerminalChoice(choice)
}

func (serverSettingsPolicyPort) SupportsPolicy() bool { return true }

func (p serverSettingsPolicyPort) Policy() (string, string) {
	return dispatchPolicy(p.s.cfg.Dir)
}

func (serverSettingsPolicyPort) ClaudeSetsLanguage() bool {
	return claudeSetsLanguage()
}

func (p serverSettingsPolicyPort) ChildLinger() (time.Duration, bool) {
	return brokerChildLinger(p.s), true
}

func (p serverSettingsPolicyPort) AutoCompactWindow() int64 {
	return brokerAutoCompactWindow(p.s)
}

func (p serverSettingsPolicyPort) DefaultModel(assistant string) string {
	return brokerDefaultModel(p.s, assistant)
}

func (p serverSettingsPolicyPort) DefaultReasoningEffort(assistant string) string {
	values, err := nextconfig.Open(p.s.cfg.Dir).Read()
	if err != nil {
		return ""
	}
	return nextconfig.DefaultEffort(values, assistant)
}

func (p serverSettingsPolicyPort) LanguageSetting() string {
	values, err := nextconfig.Open(p.s.cfg.Dir).Read()
	if err != nil {
		return ""
	}
	language, _ := values.String("language")
	return language
}

func (p serverSettingsPolicyPort) ProductLanguage() string {
	values, err := nextconfig.Open(p.s.cfg.Dir).Read()
	if err != nil {
		return "en"
	}
	return nextconfig.ProductLanguage(values)
}

func (serverSettingsPolicyPort) MachineLanguages(ctx context.Context) []string {
	answers := (whisper.Machine{}).Languages(ctx)
	out := make([]string, 0, len(answers))
	for _, a := range answers {
		out = append(out, a.Tag)
	}
	return out
}

func (p serverSettingsPolicyPort) DispatchPermission() (string, error) {
	values, err := nextconfig.Open(p.s.cfg.Dir).Read()
	if err != nil {
		return "", err
	}
	return values.DispatchPermission(), nil
}

func (p serverSettingsPolicyPort) BotWorkContinuationEnabled() bool {
	values, err := nextconfig.Open(p.s.cfg.Dir).Read()
	if err != nil {
		return false
	}
	enabled, configured := values.Bool("bot_work_continuation")
	return !configured || enabled
}

type serverProcessPort struct{}

func (serverProcessPort) SupportsStart() bool     { return true }
func (serverProcessPort) Start(pid int) time.Time { return ownrecords.ProcessStart(pid) }
func (serverProcessPort) SupportsCWDs() bool      { return false }
func (serverProcessPort) CWDs(context.Context) ([]string, error) {
	return nil, nil
}
func (serverProcessPort) SupportsUses() bool { return false }
func (serverProcessPort) Uses(context.Context, string) string {
	return ""
}
func (serverProcessPort) SupportsStopGroup() bool { return false }
func (serverProcessPort) StopGroup(int, time.Duration) error {
	return nil
}
