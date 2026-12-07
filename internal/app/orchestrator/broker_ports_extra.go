package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/project"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

var (
	errSquadPortUnavailable        = errors.New("broker squad port does not support requested operation")
	errNotificationPortUnavailable = errors.New("broker notification port does not support requested operation")
	errSessionObserverUnavailable  = errors.New("broker session observer port does not support requested operation")
	errProcessPortUnavailable      = errors.New("broker process port does not support requested operation")
)

// processStartTolerance accounts for clock granularity when matching a launch
// record to a running process start time.
const processStartTolerance = 5 * time.Second

// SquadPort encapsulates squad catalog lookup and auto-dispatch policy queries.
type SquadPort interface {
	squadLaunchFiles
	SupportsAutoDispatch() bool
	AutoDispatchEnabled(ctx context.Context) (bool, error)
	SupportsAutoAssignable() bool
	AutoAssignable(ctx context.Context, personaID, projectPath string) (bool, error)
	SupportsResolveSnapshot() bool
	ResolveSnapshot(ctx context.Context, personaID, projectPath string) (json.RawMessage, error)
}

// SquadPortFuncs adapts function callbacks to SquadPort for tests.
type SquadPortFuncs struct {
	squadLaunchFiles
	OnAutoDispatchEnabled func(ctx context.Context) (bool, error)
	OnAutoAssignable      func(ctx context.Context, personaID, projectPath string) (bool, error)
	OnResolveSnapshot     func(ctx context.Context, personaID, projectPath string) (json.RawMessage, error)
}

func (f SquadPortFuncs) SupportsAutoDispatch() bool { return f.OnAutoDispatchEnabled != nil }
func (f SquadPortFuncs) AutoDispatchEnabled(ctx context.Context) (bool, error) {
	if f.OnAutoDispatchEnabled == nil {
		return false, errSquadPortUnavailable
	}
	return f.OnAutoDispatchEnabled(ctx)
}

func (f SquadPortFuncs) SupportsAutoAssignable() bool { return f.OnAutoAssignable != nil }
func (f SquadPortFuncs) AutoAssignable(ctx context.Context, personaID, projectPath string) (bool, error) {
	if f.OnAutoAssignable == nil {
		return false, errSquadPortUnavailable
	}
	return f.OnAutoAssignable(ctx, personaID, projectPath)
}

func (f SquadPortFuncs) SupportsResolveSnapshot() bool { return f.OnResolveSnapshot != nil }
func (f SquadPortFuncs) ResolveSnapshot(ctx context.Context, personaID, projectPath string) (json.RawMessage, error) {
	if f.OnResolveSnapshot == nil {
		return nil, errSquadPortUnavailable
	}
	return f.OnResolveSnapshot(ctx, personaID, projectPath)
}

// PushDestination carries optional Bot routing metadata for a push delivery
// without coupling orchestrator to internal/adapters/push context helpers.
type PushDestination struct {
	Bot          string
	Conversation string
	Message      string
	Permission   string
	Quiet        bool
}

// NotificationPort encapsulates push delivery, push preference toggles, Bot
// reply language, and live Bot permission inspection.
type NotificationPort interface {
	SupportsPush() bool
	Send(ctx context.Context, title, body, terminal, tag string, dest PushDestination) (sent, failed int, err error)
	NotifyEnabled() bool
	SupportsPushEnabled() bool
	PushEnabled(key string) bool
	BotReplyLanguage() (string, bool)
	SupportsBotPermission() bool
	BotPermission(ctx context.Context, key pa.BotKey, permissionID string) (pa.PermissionOffer, error)
}

// NotificationPortFuncs adapts function callbacks to NotificationPort for tests.
// Nil NotifyEnabled defaults to true; PushEnabled falls back to the caller's
// default (true for push_on_* switches, false for smart_notifications).
type NotificationPortFuncs struct {
	OnSend             func(ctx context.Context, title, body, terminal, tag string, dest PushDestination) (sent, failed int, err error)
	OnPush             func(ctx context.Context, title, body, terminal, tag string) (sent, failed int, err error)
	OnNotifyEnabled    func() bool
	OnPushEnabled      func(key string) bool
	OnBotReplyLanguage func() string
	OnBotPermission    func(ctx context.Context, key pa.BotKey, permissionID string) (pa.PermissionOffer, error)
}

func (f NotificationPortFuncs) SupportsPush() bool {
	return f.OnSend != nil || f.OnPush != nil
}

func (f NotificationPortFuncs) Send(ctx context.Context, title, body, terminal, tag string, dest PushDestination) (int, int, error) {
	if f.OnSend != nil {
		return f.OnSend(ctx, title, body, terminal, tag, dest)
	}
	if f.OnPush != nil {
		return f.OnPush(ctx, title, body, terminal, tag)
	}
	return 0, 0, errNotificationPortUnavailable
}

func (f NotificationPortFuncs) NotifyEnabled() bool {
	if f.OnNotifyEnabled == nil {
		return true
	}
	return f.OnNotifyEnabled()
}

func (f NotificationPortFuncs) SupportsPushEnabled() bool {
	return f.OnPushEnabled != nil
}

func (f NotificationPortFuncs) PushEnabled(key string) bool {
	if f.OnPushEnabled == nil {
		return true
	}
	return f.OnPushEnabled(key)
}

func (f NotificationPortFuncs) BotReplyLanguage() (string, bool) {
	if f.OnBotReplyLanguage == nil {
		return "", false
	}
	return f.OnBotReplyLanguage(), true
}

func (f NotificationPortFuncs) SupportsBotPermission() bool {
	return f.OnBotPermission != nil
}

func (f NotificationPortFuncs) BotPermission(ctx context.Context, key pa.BotKey, permissionID string) (pa.PermissionOffer, error) {
	if f.OnBotPermission == nil {
		return pa.PermissionOffer{}, errNotificationPortUnavailable
	}
	return f.OnBotPermission(ctx, key, permissionID)
}

// SessionObserverPort encapsulates read-only session inspection, transcript
// checks, root launch matching, and owned-root absence pinning.
type SessionObserverPort interface {
	WorkSessionTail(session.Session) string
	MessageSourceLabel(session.Session) string
	WithAbsentOwnedRoot(ctx context.Context, assistant session.Assistant, terminal string, record func() error) error
	SupportsAbsentOwnedRoot() bool
	MatchRootWorkProcess(a RootAssignment, target session.Session) bool
	SupportsNoticeRead() bool
	NoticeRead(ctx context.Context, root session.Session, noticeID string) (bool, error)
}

// SessionObserverPortFuncs adapts function callbacks to SessionObserverPort for tests.
type SessionObserverPortFuncs struct {
	OnWorkSessionTail      func(session.Session) string
	OnMessageSourceLabel   func(session.Session) string
	OnWithAbsentOwnedRoot  func(ctx context.Context, assistant session.Assistant, terminal string, record func() error) error
	OnMatchRootWorkProcess func(a RootAssignment, target session.Session) bool
	OnNoticeRead           func(ctx context.Context, root session.Session, noticeID string) (bool, error)
}

func (f SessionObserverPortFuncs) WorkSessionTail(s session.Session) string {
	if f.OnWorkSessionTail == nil {
		return ""
	}
	return f.OnWorkSessionTail(s)
}

func (f SessionObserverPortFuncs) MessageSourceLabel(s session.Session) string {
	if f.OnMessageSourceLabel == nil {
		return ""
	}
	return f.OnMessageSourceLabel(s)
}

func (f SessionObserverPortFuncs) SupportsAbsentOwnedRoot() bool {
	return f.OnWithAbsentOwnedRoot != nil
}

func (f SessionObserverPortFuncs) WithAbsentOwnedRoot(ctx context.Context, assistant session.Assistant, terminal string, record func() error) error {
	if f.OnWithAbsentOwnedRoot == nil {
		return nil
	}
	return f.OnWithAbsentOwnedRoot(ctx, assistant, terminal, record)
}

func (f SessionObserverPortFuncs) MatchRootWorkProcess(a RootAssignment, target session.Session) bool {
	if f.OnMatchRootWorkProcess == nil {
		return false
	}
	return f.OnMatchRootWorkProcess(a, target)
}

func (f SessionObserverPortFuncs) SupportsNoticeRead() bool {
	return f.OnNoticeRead != nil
}

func (f SessionObserverPortFuncs) NoticeRead(ctx context.Context, root session.Session, noticeID string) (bool, error) {
	if f.OnNoticeRead == nil {
		return false, errSessionObserverUnavailable
	}
	return f.OnNoticeRead(ctx, root, noticeID)
}

// SettingsPolicyPort encapsulates live-read machine settings, dispatch policy,
// language preferences, and model/linger defaults so orchestrator does not
// depend directly on nextconfig or whisper adapters.
type SettingsPolicyPort interface {
	Terminal() project.TerminalChoice
	SupportsPolicy() bool
	Policy() (base, local string)
	ClaudeSetsLanguage() bool
	ChildLinger() (time.Duration, bool)
	AutoCompactWindow() int64
	DefaultModel(assistant string) string
	DefaultReasoningEffort(assistant string) string
	LanguageSetting() string
	ProductLanguage() string
	MachineLanguages(ctx context.Context) []string
	DispatchPermission() (string, error)
	BotWorkContinuationEnabled() bool
}

// SettingsPolicyPortFuncs adapts function callbacks to SettingsPolicyPort for tests.
type SettingsPolicyPortFuncs struct {
	OnTerminal                   func() project.TerminalChoice
	OnPolicy                     func() (base, local string)
	OnClaudeSetsLanguage         func() bool
	OnChildLinger                func() time.Duration
	OnAutoCompactWindow          func() int64
	OnDefaultModel               func(assistant string) string
	OnDefaultReasoningEffort     func(assistant string) string
	OnLanguageSetting            func() string
	OnProductLanguage            func() string
	OnMachineLanguages           func(ctx context.Context) []string
	OnDispatchPermission         func() (string, error)
	OnBotWorkContinuationEnabled func() bool
}

func (f SettingsPolicyPortFuncs) Terminal() project.TerminalChoice {
	if f.OnTerminal == nil {
		return project.TerminalAuto
	}
	return f.OnTerminal()
}

func (f SettingsPolicyPortFuncs) SupportsPolicy() bool {
	return f.OnPolicy != nil
}

func (f SettingsPolicyPortFuncs) Policy() (string, string) {
	if f.OnPolicy == nil {
		return "", ""
	}
	return f.OnPolicy()
}

func (f SettingsPolicyPortFuncs) ClaudeSetsLanguage() bool {
	if f.OnClaudeSetsLanguage == nil {
		return true
	}
	return f.OnClaudeSetsLanguage()
}

func (f SettingsPolicyPortFuncs) ChildLinger() (time.Duration, bool) {
	if f.OnChildLinger == nil {
		return 0, false
	}
	return f.OnChildLinger(), true
}

func (f SettingsPolicyPortFuncs) AutoCompactWindow() int64 {
	if f.OnAutoCompactWindow == nil {
		return 0
	}
	return f.OnAutoCompactWindow()
}

func (f SettingsPolicyPortFuncs) DefaultModel(assistant string) string {
	if f.OnDefaultModel == nil {
		return ""
	}
	return f.OnDefaultModel(assistant)
}

func (f SettingsPolicyPortFuncs) DefaultReasoningEffort(assistant string) string {
	if f.OnDefaultReasoningEffort == nil {
		return ""
	}
	return f.OnDefaultReasoningEffort(assistant)
}

func (f SettingsPolicyPortFuncs) LanguageSetting() string {
	if f.OnLanguageSetting == nil {
		return ""
	}
	return f.OnLanguageSetting()
}

func (f SettingsPolicyPortFuncs) ProductLanguage() string {
	if f.OnProductLanguage == nil {
		return "en"
	}
	return f.OnProductLanguage()
}

func (f SettingsPolicyPortFuncs) MachineLanguages(ctx context.Context) []string {
	if f.OnMachineLanguages == nil {
		return nil
	}
	return f.OnMachineLanguages(ctx)
}

func (f SettingsPolicyPortFuncs) DispatchPermission() (string, error) {
	if f.OnDispatchPermission == nil {
		return "full", nil
	}
	return f.OnDispatchPermission()
}

func (f SettingsPolicyPortFuncs) BotWorkContinuationEnabled() bool {
	if f.OnBotWorkContinuationEnabled == nil {
		return true
	}
	return f.OnBotWorkContinuationEnabled()
}

// ProcessPort encapsulates OS process start-time lookup, working directory
// inspection, and resource usage checks.
type ProcessPort interface {
	Gone(pid int) (gone, known bool)
	SupportsStart() bool
	Start(pid int) time.Time
	SupportsCWDs() bool
	CWDs(ctx context.Context) ([]string, error)
	SupportsUses() bool
	Uses(ctx context.Context, path string) string
}

// ProcessPortFuncs adapts function callbacks to ProcessPort for tests.
type ProcessPortFuncs struct {
	OnGone  func(pid int) (gone, known bool)
	OnStart func(pid int) time.Time
	OnCWDs  func(ctx context.Context) ([]string, error)
	OnUses  func(ctx context.Context, path string) string
}

func (f ProcessPortFuncs) Gone(pid int) (gone, known bool) {
	if f.OnGone == nil {
		return false, false
	}
	return f.OnGone(pid)
}

func (f ProcessPortFuncs) SupportsStart() bool { return f.OnStart != nil }
func (f ProcessPortFuncs) Start(pid int) time.Time {
	if f.OnStart == nil {
		return time.Time{}
	}
	return f.OnStart(pid)
}

func (f ProcessPortFuncs) SupportsCWDs() bool { return f.OnCWDs != nil }
func (f ProcessPortFuncs) CWDs(ctx context.Context) ([]string, error) {
	if f.OnCWDs == nil {
		return nil, errProcessPortUnavailable
	}
	return f.OnCWDs(ctx)
}

func (f ProcessPortFuncs) SupportsUses() bool { return f.OnUses != nil }
func (f ProcessPortFuncs) Uses(ctx context.Context, path string) string {
	if f.OnUses == nil {
		return ""
	}
	return f.OnUses(ctx, path)
}

// Nil-safe broker accessors for Squad, Notifications, Sessions, Settings, and Processes.

func (b *Broker) canPush() bool {
	return b.Notifications != nil && b.Notifications.SupportsPush()
}

func (b *Broker) sendPush(ctx context.Context, title, body, terminal, tag string, dest PushDestination) (int, int, error) {
	if !b.canPush() {
		return 0, 0, errNotificationPortUnavailable
	}
	return b.Notifications.Send(ctx, title, body, terminal, tag, dest)
}

func (b *Broker) notifyEnabled() bool {
	if b.Notifications == nil {
		return true
	}
	return b.Notifications.NotifyEnabled()
}

func (b *Broker) pushEnabled(key string, fallback bool) bool {
	if b.Notifications == nil || !b.Notifications.SupportsPushEnabled() {
		return fallback
	}
	return b.Notifications.PushEnabled(key)
}

func (b *Broker) botReplyLanguageSetting() (string, bool) {
	if b.Notifications == nil {
		return "", false
	}
	return b.Notifications.BotReplyLanguage()
}

// AttachBotPermission registers a late-bound Bot permission reader (used when
// the Project Assistant host initializes after the Broker). It only installs fn
// if no reader has been attached yet and is safe under concurrent access.
func (b *Broker) AttachBotPermission(fn func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error)) {
	if fn == nil {
		return
	}
	b.botPermissionReader.CompareAndSwap(nil, &fn)
}

func (b *Broker) canCheckBotPermission() bool {
	if b.Notifications != nil && b.Notifications.SupportsBotPermission() {
		return true
	}
	fn := b.botPermissionReader.Load()
	return fn != nil && *fn != nil
}

func (b *Broker) botPermission(ctx context.Context, key pa.BotKey, permissionID string) (pa.PermissionOffer, error) {
	if b.Notifications != nil && b.Notifications.SupportsBotPermission() {
		return b.Notifications.BotPermission(ctx, key, permissionID)
	}
	if fn := b.botPermissionReader.Load(); fn != nil && *fn != nil {
		return (*fn)(ctx, key, permissionID)
	}
	return pa.PermissionOffer{}, errNotificationPortUnavailable
}

func (b *Broker) canCheckProcessStart() bool {
	return b.Processes != nil && b.Processes.SupportsStart()
}

func (b *Broker) processStartTime(pid int) time.Time {
	if !b.canCheckProcessStart() {
		return time.Time{}
	}
	return b.Processes.Start(pid)
}

func (b *Broker) terminalChoice() project.TerminalChoice {
	if b.Settings == nil {
		return project.TerminalAuto
	}
	return b.Settings.Terminal()
}

func (b *Broker) hasPolicy() bool {
	return b.Settings != nil && b.Settings.SupportsPolicy()
}

func (b *Broker) policyFiles() (string, string) {
	if !b.hasPolicy() {
		return "", ""
	}
	return b.Settings.Policy()
}

func (b *Broker) claudeSetsLanguage() bool {
	if b.Settings == nil {
		return true
	}
	return b.Settings.ClaudeSetsLanguage()
}

func (b *Broker) autoCompactWindow() int64 {
	if b.Settings == nil {
		return 0
	}
	return b.Settings.AutoCompactWindow()
}

func (b *Broker) defaultModel(assistant string) string {
	if b.Settings == nil {
		return ""
	}
	return b.Settings.DefaultModel(assistant)
}

func (b *Broker) defaultReasoningEffort(assistant string) string {
	if b.Settings == nil {
		return ""
	}
	return b.Settings.DefaultReasoningEffort(assistant)
}

func (b *Broker) dispatchPermission() (string, error) {
	if b.Settings == nil {
		return "full", nil
	}
	return b.Settings.DispatchPermission()
}

type squadLaunchFiles interface {
	PublishFor(stateDir, launchID, snapshotID, capability string, document json.RawMessage, t squad.LaunchTask) (squad.LaunchFiles, error)
	RecordTerminal(files squad.LaunchFiles, terminal string) error
}

func (f SquadPortFuncs) PublishFor(stateDir, launchID, snapshotID, capability string, document json.RawMessage, t squad.LaunchTask) (squad.LaunchFiles, error) {
	if f.squadLaunchFiles == nil {
		return squad.LaunchFiles{}, errSquadPortUnavailable
	}
	return f.squadLaunchFiles.PublishFor(stateDir, launchID, snapshotID, capability, document, t)
}

func (f SquadPortFuncs) RecordTerminal(files squad.LaunchFiles, terminal string) error {
	if f.squadLaunchFiles == nil {
		return errSquadPortUnavailable
	}
	return f.squadLaunchFiles.RecordTerminal(files, terminal)
}
