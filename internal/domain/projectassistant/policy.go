package projectassistant

import (
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
)

type FeatureState struct{ Enabled, HasData bool }
type Access string

const (
	Hidden      Access = "hidden"
	HistoryOnly Access = "history_only"
	Interactive Access = "interactive"
)

func (s FeatureState) Access() Access {
	if s.Enabled {
		return Interactive
	}
	if s.HasData {
		return HistoryOnly
	}
	return Hidden
}
func (s FeatureState) CheckWrite() error {
	if !s.Enabled {
		return fail(Disabled, "feature")
	}
	return nil
}

func CheckSource(s SourceStatus, write bool) error {
	switch s.State {
	case SourceRevoked:
		return fail(Revoked, "source")
	case SourceUnpaired:
		return fail(Unpaired, "source")
	case SourceUnsupported:
		return fail(Unsupported, "source")
	case SourceOffline:
		if write {
			return fail(Offline, "source")
		}
	case SourceOnline:
	default:
		return fail(Invalid, "source_state")
	}
	if !s.Readable {
		return fail(ScopeDenied, "source_read")
	}
	if write && (!s.Writable || !s.Fresh) {
		return fail(ReadOnly, "source_write")
	}
	if write && s.Access != Interactive {
		return fail(Disabled, "source_feature")
	}
	return nil
}

func ValidateTarget(target ProjectSelection, resolved ProjectResolution) error {
	if target.MachineID == "" || target.ProjectID == "" {
		return fail(Invalid, "target")
	}
	if target.MachineID != resolved.Scope.MachineID || target.ProjectID != resolved.Scope.ProjectID {
		return fail(ScopeDenied, "target")
	}
	if !resolved.Current {
		return fail(StaleVersion, "project_resolution")
	}
	if !resolved.Available || resolved.Directory == "" {
		return fail(NotFound, "project_directory")
	}
	return ValidateScope(resolved.Scope)
}

func ValidateScope(s ProjectScope) error {
	if s.MachineID == "" || s.ProjectID == "" || s.CanonicalID == "" {
		return fail(Invalid, "project")
	}
	switch s.Kind {
	case RepositoryProject, PlaceProject:
		if IsPersonalWorkspaceID(s.ProjectID) {
			return fail(Invalid, "project_kind")
		}
	case PersonalWorkspace:
		if !IsPersonalWorkspaceID(s.ProjectID) || s.ProjectID != s.CanonicalID {
			return fail(Invalid, "personal_workspace")
		}
	default:
		return fail(Invalid, "project_kind")
	}
	return nil
}

var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func ValidateAppearance(a Appearance) error {
	switch a.Shape {
	case Blob, Squircle, Wedge, Pebble, Tablet, Hex, Cloud, Teardrop:
	default:
		return fail(Invalid, "shape")
	}
	if !colorPattern.MatchString(a.Color) {
		return fail(Invalid, "color")
	}
	return nil
}
func validateSettings(name string, appearance Appearance, instructions string) error {
	if !utf8.ValidString(name) || strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > MaxNameRunes {
		return fail(Invalid, "name")
	}
	if !utf8.ValidString(instructions) || len(instructions) > MaxInstructionBytes {
		return fail(CapacityFull, "instructions")
	}
	return ValidateAppearance(appearance)
}

// ValidateCreate has no Runtime dependency: creation records configuration only.
func ValidateCreate(in CreateBot, resolved ProjectResolution) error {
	target := in.Target
	if target.ProjectID == "" {
		if resolved.Scope.Kind != PersonalWorkspace {
			return fail(Invalid, "personal_workspace")
		}
		target.ProjectID = resolved.Scope.ProjectID
	}
	if err := ValidateTarget(target, resolved); err != nil {
		return err
	}
	if in.Model != "" {
		m, ok := modelcatalog.RouterChoice(in.Model)
		if in.Agent != Codex || !ok || in.Model != m.Slug {
			return fail(Unsupported, "model")
		}
	}
	if !in.Agent.Valid() {
		return fail(Unsupported, "agent")
	}
	if in.PermissionPolicy != Ask && in.PermissionPolicy != AutoRead && in.PermissionPolicy != Approve {
		return fail(Invalid, "permission_policy")
	}
	if err := ValidateMode(in.Agent, in.Mode); err != nil {
		return err
	}
	if len(in.FallbackSteps) > 0 && len(in.FallbackAgents) > 0 {
		return fail(Invalid, "fallback_conflict")
	}
	if err := ValidateFallbackSteps(FallbackStep{Agent: in.Agent}, in.FallbackSteps); err != nil {
		return err
	}
	if err := ValidateFallbacks(in.Agent, in.FallbackAgents); err != nil {
		return err
	}
	return validateSettings(in.Name, in.Appearance, in.Instructions)
}
func applyRosterEdit(bot *Bot, edit RosterEdit) error {
	if edit.Section != nil {
		name := strings.TrimSpace(*edit.Section)
		if !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxNameRunes || strings.ContainsFunc(name, unicode.IsControl) {
			return fail(Invalid, "sidebar_section")
		}
		bot.SidebarSection = name
	}
	if edit.Pinned != nil {
		bot.SidebarPinned = edit.Pinned
	}
	if edit.DesignateLead {
		if bot.Hidden {
			return fail(ScopeDenied, "lead_sidebar")
		}
		bot.Lead = true
	}
	return nil
}

func ApplyEdit(bot Bot, in EditBot) (Bot, error) {
	previous := bot
	if in.Agent != "" && in.Agent != bot.Agent {
		if !in.Agent.Valid() {
			return bot, fail(Unsupported, "agent")
		}
		bot.Agent = in.Agent
		bot.Mode = ""
		bot.RuntimeSettings = RuntimeSettings{}
		bot.LoginProfile = ""
		bot.Extensions = ExtensionSelection{}
		bot.FallbackAgents = FallbackConfig{}
		bot.FallbackSteps = FallbackStepConfig{}
	}
	if in.RuntimeSettings != nil {
		if err := ValidateRuntimeSettings(*in.RuntimeSettings); err != nil {
			return bot, err
		}
		bot.RuntimeSettings = *in.RuntimeSettings
	}
	if in.LoginProfile != nil {
		if !ValidLoginProfileID(*in.LoginProfile) {
			return bot, fail(Invalid, "login_profile")
		}
		bot.LoginProfile = *in.LoginProfile
	}
	if in.Extensions != nil {
		if err := ValidateExtensions(*in.Extensions); err != nil {
			return bot, err
		}
		bot.Extensions = ExtensionSelection{Skills: slices.Clone(in.Extensions.Skills), Connectors: slices.Clone(in.Extensions.Connectors)}
	}
	if in.Notify != "" {
		if in.Notify != "on" && in.Notify != "off" {
			return bot, fail(Invalid, "notify")
		}
		bot.Notify = in.Notify
	}
	if in.WorkReview != "" {
		if in.WorkReview != "on" && in.WorkReview != "off" {
			return bot, fail(Invalid, "work_review")
		}
		bot.WorkReview = in.WorkReview
	}
	if in.Tools != nil {
		tools, err := NormalizeTools(*in.Tools)
		if err != nil {
			return bot, err
		}
		bot.Tools = tools
	}
	if !in.ReplyInput.Valid() {
		return bot, fail(Invalid, "reply_input")
	}
	if in.ReplyInput != "" {
		bot.ReplyInput = in.ReplyInput
	}
	if in.ExpectedVersion != bot.Version {
		return bot, fail(StaleVersion, "bot")
	}
	if in.Roster != nil {
		if err := applyRosterEdit(&bot, *in.Roster); err != nil {
			return previous, err
		}
	}
	if err := validateSettings(in.Name, in.Appearance, in.Instructions); err != nil {
		return bot, err
	}
	if in.PermissionPolicy != "" {
		if in.PermissionPolicy != Ask && in.PermissionPolicy != AutoRead && in.PermissionPolicy != Approve {
			return bot, fail(Invalid, "permission_policy")
		}
		if err := ValidateMode(bot.Agent, in.Mode); err != nil {
			return bot, err
		}
		bot.PermissionPolicy, bot.Mode = in.PermissionPolicy, in.Mode
	}
	if in.FallbackSteps != nil {
		if len(*in.FallbackSteps) > 0 && in.FallbackAgents != nil && len(*in.FallbackAgents) > 0 {
			return bot, fail(Invalid, "fallback_conflict")
		}
		if err := ValidateFallbackSteps(FallbackStep{Agent: bot.Agent, LoginProfile: bot.LoginProfile}, *in.FallbackSteps); err != nil {
			return bot, err
		}
		bot.FallbackSteps = FallbackStepConfigOf(*in.FallbackSteps)
		if len(*in.FallbackSteps) > 0 {
			bot.FallbackAgents = FallbackConfig{}
		}
	}
	if in.FallbackAgents != nil {
		if len(*in.FallbackAgents) > 0 && len(bot.FallbackSteps.Steps()) > 0 {
			return bot, fail(Invalid, "fallback_conflict")
		}
		if err := ValidateFallbacks(bot.Agent, *in.FallbackAgents); err != nil {
			return bot, err
		}
		bot.FallbackAgents = FallbackConfigOf(*in.FallbackAgents)
	}
	if err := ValidateFallbackSteps(FallbackStep{Agent: bot.Agent, LoginProfile: bot.LoginProfile}, bot.FallbackSteps.Steps()); err != nil {
		return bot, err
	}
	if in.BackgroundThreads != 0 {
		if in.BackgroundThreads < 1 || in.BackgroundThreads > MaxBackgroundThreads {
			return previous, fail(Invalid, "background_threads")
		}
		bot.BackgroundThreads = in.BackgroundThreads
	}
	if in.ManageTeam != nil {
		bot.ManageTeam = *in.ManageTeam
	}
	bot = applyComputerEdit(bot, in.Computer)
	bot.Name = in.Name
	bot.Appearance = in.Appearance
	if bot.Agent != previous.Agent || bot.LoginProfile != previous.LoginProfile {
		bot.EngineLimit = nil
	}
	if bot.Instructions.Text != in.Instructions || bot.Agent != previous.Agent || bot.LoginProfile != previous.LoginProfile || bot.FallbackSteps != previous.FallbackSteps || bot.FallbackAgents != previous.FallbackAgents || !SameExtensions(bot.Extensions, previous.Extensions) || !SameRuntimeSettings(bot.RuntimeSettings, previous.RuntimeSettings) {
		bot.Instructions.Text = in.Instructions
		bot.Instructions.Revision++
	}
	bot.Version++
	return bot, nil
}

// CaptureInstructions is called only while claiming the next queued turn.
// Edits never mutate an already captured Turn.Instructions.
func CaptureInstructions(bot Bot, activeTurnID string) (InstructionSnapshot, error) {
	if activeTurnID != "" {
		return InstructionSnapshot{}, fail(StaleVersion, "active_turn")
	}
	return bot.Instructions, nil
}
func ValidateMessage(text string) error {
	if !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return fail(Invalid, "text")
	}
	if len(text) > MaxMessageBytes {
		return fail(CapacityFull, "text")
	}
	return nil
}

// ValidateUserMessage admits ordinary chat text within the transcript wire budget.
func ValidateUserMessage(text string) error { return validateUserText(text, true) }

func validateUserText(text string, required bool) error {
	if !utf8.ValidString(text) || required && strings.TrimSpace(text) == "" {
		return fail(Invalid, "text")
	}
	if len(text) > MaxUserMessageBytes {
		return fail(CapacityFull, "text")
	}
	return nil
}

// ValidateSend admits a message with text, pictures or both.
func ValidateSend(text string, attachments []Attachment) error {
	if err := validateUserText(text, len(attachments) == 0); err != nil {
		return err
	}
	for _, a := range attachments {
		if !attachmentID.MatchString(a.ID) || a.Bytes <= 0 || a.Bytes > MaxAttachmentBytes {
			return fail(Invalid, "attachment")
		}
		switch a.MediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			return fail(Invalid, "attachment_type")
		}
	}
	return nil
}

var attachmentID = regexp.MustCompile(`^[0-9a-f]{64}$`)

func CheckPage(size int, events bool) error {
	bound := MaxPageRows
	if events {
		bound = MaxEventPageRows
	}
	if size < 1 || size > bound {
		return fail(Invalid, "page_size")
	}
	return nil
}
func CheckFence(got, current Fence) error {
	if current.Key.MachineID == "" || current.Key.BotID == "" || current.ConversationID == "" || current.BindingID == "" || current.Generation < 1 {
		return fail(Invalid, "current_fence")
	}
	if err := ValidateScope(current.Project); err != nil {
		return err
	}
	if current.Key.MachineID != current.Project.MachineID {
		return fail(ScopeDenied, "current_source")
	}
	if got.Key != current.Key || got.Project != current.Project || got.ConversationID != current.ConversationID {
		return fail(ScopeDenied, "fence")
	}
	if got.Generation != current.Generation || got.BindingID != current.BindingID {
		return fail(StaleGeneration, "fence")
	}
	return nil
}

// The only unbound request is first-send admission. PA-02 atomically mints
// generation 1 and a binding before execution; all later requests use CheckFence.
func CheckSendFence(got, current Fence) error {
	if current.BindingID != "" || current.Generation != 0 {
		return CheckFence(got, current)
	}
	if current.Key.MachineID == "" || current.Key.BotID == "" || current.ConversationID == "" {
		return fail(Invalid, "initial_fence")
	}
	if err := ValidateScope(current.Project); err != nil {
		return err
	}
	if current.Key.MachineID != current.Project.MachineID || got != current {
		return fail(ScopeDenied, "initial_fence")
	}
	return nil
}

func CheckPermission(offer PermissionOffer, answer PermissionAnswer, context PermissionContext) error {
	current := context.Fence
	if err := context.Feature.CheckWrite(); err != nil {
		return err
	}
	if context.BindingRevoked {
		return fail(Revoked, "binding")
	}
	if context.Source.MachineID != current.Key.MachineID {
		return fail(ScopeDenied, "source")
	}
	if err := CheckSource(context.Source, true); err != nil {
		return err
	}
	if err := CheckFence(offer.Fence, current); err != nil {
		return err
	}
	if err := CheckFence(answer.Fence, current); err != nil {
		return err
	}
	if context.ActiveTurnID == "" || offer.TurnID != context.ActiveTurnID || answer.TurnID != offer.TurnID {
		return fail(StaleVersion, "permission_turn")
	}
	if answer.OfferID != offer.ID || offer.ID == "" {
		return fail(NotFound, "permission")
	}
	if offer.NativeRequestID == "" {
		return fail(Invalid, "native_request")
	}
	if offer.State == PermissionExpired {
		return fail(Expired, "permission")
	}
	if offer.State != PermissionPending {
		return fail(StaleVersion, "permission_answered")
	}
	if !offer.ExpiresAt.IsZero() && !context.Now.Before(offer.ExpiresAt) {
		return fail(Expired, "permission")
	}
	for _, option := range offer.Options {
		if option.ID == answer.OptionID {
			// As in Codync, the person may also allow or refuse requests like
			// this one for good; the agent defines and keeps that rule, and the
			// Bot's settings show the Project's rules so one can be revoked.
			allow := option.Kind == AllowOnce || option.Kind == AllowAlways
			known := option.Kind == AllowOnce || option.Kind == RejectOnce || option.Kind == AllowAlways || option.Kind == RejectAlways
			if !known || option.Allow != allow {
				return fail(Invalid, "permission_kind")
			}
			return nil
		}
	}
	return fail(Invalid, "permission_option")
}

func AdvanceRead(current ReadCursor, incoming ReadCursor, lastSeq int64) (ReadCursor, error) {
	if current.Key != incoming.Key || current.ConversationID != incoming.ConversationID || current.ReaderID != incoming.ReaderID || current.ReaderID == "" {
		return current, fail(ScopeDenied, "reader")
	}
	if incoming.MessageSeq < 0 || incoming.MessageSeq > lastSeq || lastSeq < current.MessageSeq {
		return current, fail(Invalid, "read_seq")
	}
	if incoming.MessageSeq > current.MessageSeq {
		current.MessageSeq = incoming.MessageSeq
	}
	return current, nil
}

type ReplayDecision string

const (
	Execute        ReplayDecision = "execute"
	ReturnReceipt  ReplayDecision = "return_receipt"
	InspectUnknown ReplayDecision = "inspect_unknown"
)

func DecideReplay(command Command, receipt *Receipt) (ReplayDecision, error) {
	if command.Key.MachineID == "" || command.Key.BotID == "" || command.Operation == "" || command.IdempotencyKey == "" || len(command.ContentHash) != 64 {
		return "", fail(Invalid, "command")
	}
	if _, err := hex.DecodeString(command.ContentHash); err != nil {
		return "", fail(Invalid, "content_hash")
	}
	switch command.Operation {
	case ReactOperation, NetworkSettingsOperation, ConnectorCredentialOperation, LoginProfileOperation, SecretHandoffOperation, RenameArtifactOperation, LibraryPruneOperation, CreateOperation, EditOperation, SendOperation, StopOperation, SendNowOperation, QueueEditOperation, RuleRemoveOperation, DeleteOperation, VisibilityOperation, AnswerOperation, ReadOperation, ObserveOperation, ForgetOperation, MemorySaveOperation, DispatchOperation:
	default:
		return "", fail(Invalid, "operation")
	}
	if receipt == nil {
		return Execute, nil
	}
	if receipt.Command != command {
		return "", fail(IdempotencyConflict, "command")
	}
	if receipt.State == EffectUnknown || receipt.State == EffectExecuting {
		return InspectUnknown, nil
	}
	return ReturnReceipt, nil
}
func CanTransition(from, to TurnState) bool {
	switch from {
	case TurnAccepted:
		return to == TurnQueued || to == TurnCancelled
	case TurnQueued:
		// Succeeded only when Send now joined it to the running turn; the
		// store checks JoinedTurnID names that turn.
		return to == TurnRunning || to == TurnCancelled || to == TurnFailed || to == TurnSucceeded
	case TurnRunning:
		return to == TurnWaitingPermission || to == TurnSucceeded || to == TurnFailed || to == TurnCancelled || to == TurnUnknown
	case TurnWaitingPermission:
		return to == TurnRunning || to == TurnCancelled || to == TurnFailed || to == TurnUnknown
	case TurnUnknown:
		// An explicit follow-up or a completed restart continuation can
		// settle the queue barrier. The original receipt stays unknown.
		return to == TurnFailed
	}
	return false
}

// VisibleReply is applied transactionally once per turn completion. Explicit
// messages are already durable; final text is promoted only when none exist.
func VisibleReply(explicitMessageIDs []string, finalText string, stopped bool) (string, bool) {
	if len(explicitMessageIDs) > 0 || stopped || strings.TrimSpace(finalText) == "" {
		return "", false
	}
	return finalText, true
}

func CheckCapabilities(c Capabilities) error {
	if !c.Agent.Valid() {
		return fail(Unsupported, "agent")
	}
	if c.Unavailable != nil {
		return c.Unavailable
	}
	// Native tools act in the Bot's Project as in CodyNC; a change needs the
	// person's per-action approval rather than an enforced read-only boundary.
	if c.CLIVersion == "" || c.AdapterVersion == "" || c.Evidence == "" {
		return fail(AdapterNotFound, "native_evidence")
	}
	if !c.NativeMemoryVerified || (c.NativeMemory != NativeMemoryDisabled && c.NativeMemory != NativeMemoryIsolated) {
		return fail(MemoryIsolationUnverified, "native_memory")
	}
	return nil
}

func CheckExecutionCapabilities(c Capabilities, fence Fence) error {
	if err := CheckCapabilities(c); err != nil {
		return err
	}
	if c.Key != fence.Key || c.Project != fence.Project {
		return fail(ScopeDenied, "capability_scope")
	}
	return nil
}
func CheckContext(snapshot ContextSnapshot, current MemoryRevision) error {
	if err := ValidateScope(current.Project); err != nil {
		return err
	}
	if current.Key.MachineID != current.Project.MachineID || current.Key.BotID == "" || current.Revision < 1 || current.ForgottenThrough > current.Revision || current.ForgottenThrough < 0 {
		return fail(Invalid, "memory")
	}
	if snapshot.Memory.Key != current.Key || snapshot.Memory.Project != current.Project {
		return fail(ScopeDenied, "memory")
	}
	if !snapshot.ProvenanceComplete || snapshot.Memory.Revision != current.Revision || snapshot.Memory.ForgottenThrough != current.ForgottenThrough {
		return fail(ContextStale, "memory_revision")
	}
	if strings.TrimSpace(snapshot.Text) != "" && len(snapshot.Sources) == 0 {
		return fail(ContextStale, "memory_provenance")
	}
	for _, source := range snapshot.Sources {
		if source.ID == "" || source.Key != current.Key || source.Project != current.Project || source.Revision < 1 || source.Revision > current.Revision || slices.Contains(current.ForgottenSourceIDs, source.ID) {
			return fail(ContextStale, "memory_source")
		}
	}
	return nil
}

func CheckOpaqueResume(binding ExecutionBinding, current MemoryRevision) error {
	if binding.Fence.Key != current.Key || binding.Fence.Project != current.Project {
		return fail(ScopeDenied, "resume")
	}
	if binding.ForgottenThrough != current.ForgottenThrough {
		return fail(ResumeForbiddenAfterForget, "native_history")
	}
	// As in Codync, a memory that only gained or changed entries keeps the
	// native session; the next prompt carries those entries as an update.
	// Forgetting is checked above and always starts a filtered session.
	if binding.MemoryRevision > current.Revision {
		return fail(ContextStale, "native_history")
	}
	return nil
}

type ResumeDecision string

const (
	ResumeExisting ResumeDecision = "resume"
	StartFiltered  ResumeDecision = "start_filtered"
)

// Forgetting invalidates opaque native history even when an adapter can resume.
// PA-03 supplies a freshly filtered, provenance-complete snapshot; PA-02 mints
// a new binding and generation before sending it. No full-history fallback.
func DecideResume(binding ExecutionBinding, current MemoryRevision, snapshot ContextSnapshot, caps Capabilities) (ResumeDecision, error) {
	if err := CheckExecutionCapabilities(caps, binding.Fence); err != nil {
		return "", err
	}
	if binding.Fence.Key != current.Key || binding.Fence.Project != current.Project || binding.Agent != caps.Agent {
		return "", fail(ScopeDenied, "binding")
	}
	if binding.Revoked {
		return "", fail(Revoked, "binding")
	}
	if err := CheckContext(snapshot, current); err != nil {
		return "", err
	}
	if caps.Resume && binding.NativeSessionID != "" && CheckOpaqueResume(binding, current) == nil {
		return ResumeExisting, nil
	}
	return StartFiltered, nil
}

// ValidateEvent prevents payload ambiguity during durable replay. Payload data
// itself is validated against the current aggregate before Repository.Commit.
func ValidateEvent(e Event) error {
	if e.Version != ContractVersion || e.ID == "" || e.Seq < 1 || e.Fence.Key.MachineID == "" || e.Fence.Key.BotID == "" {
		return fail(Invalid, "event")
	}
	if e.WorkAnchorMessageSeq < 0 || e.WorkAnchorMessageSeq > 0 && e.Kind != WorkUpdated {
		return fail(Invalid, "work_anchor_message_seq")
	}
	count := 0
	for _, present := range []bool{e.Message != nil, e.Turn != nil, e.Permission != nil, e.Work != nil, e.Memory != nil, e.Bot != nil, e.Read != nil, e.Trace != nil, e.Source != nil} {
		if present {
			count++
		}
	}
	valid := false
	switch e.Kind {
	case BotCreated, BotUpdated:
		valid = e.Bot != nil
	case MessageCreated, QueuedMessageEdited, ReactionsChanged:
		valid = e.Message != nil
	case FilesDeleted:
		valid = e.Message != nil && (e.Message.Output != nil || len(e.Message.Files) != 0 || len(e.Message.Attachments) != 0)
	case ArtifactRenamed:
		valid = e.Message != nil && e.Message.Output != nil && e.Message.Output.ArtifactID != ""
	case TurnUpdated:
		valid = e.Turn != nil
	case PermissionOffered, PermissionAnswered:
		valid = e.Permission != nil
	case WorkUpdated:
		valid = e.Work != nil
	case MemoryChanged:
		valid = e.Memory != nil
	case ReadAdvanced:
		valid = e.Read != nil
	case TraceUpdated:
		valid = e.Trace != nil
	case SourceUpdated:
		valid = e.Source != nil
	case FeatureDisabled:
		return checkNoPayload(count)
	}
	if !valid || count != 1 {
		return fail(Invalid, "event_payload")
	}
	return nil
}
func checkNoPayload(count int) error {
	if count != 0 {
		return fail(Invalid, "event_payload")
	}
	return nil
}

// Forget is monotonic, optimistic and source-specific; tombstones are durable.
func Forget(current MemoryRevision, expected int64, sourceIDs []string) (MemoryRevision, error) {
	if err := ValidateScope(current.Project); err != nil {
		return current, err
	}
	if current.Key.MachineID != current.Project.MachineID || current.Key.BotID == "" || current.Revision < 1 {
		return current, fail(Invalid, "memory")
	}
	if expected != current.Revision {
		return current, fail(StaleVersion, "memory")
	}
	if len(sourceIDs) == 0 {
		return current, fail(Invalid, "sources")
	}
	for _, id := range sourceIDs {
		if strings.TrimSpace(id) == "" {
			return current, fail(Invalid, "source_id")
		}
	}
	current.ForgottenSourceIDs = slices.Clone(current.ForgottenSourceIDs)
	for _, id := range sourceIDs {
		if !slices.Contains(current.ForgottenSourceIDs, id) {
			current.ForgottenSourceIDs = append(current.ForgottenSourceIDs, id)
		}
	}
	current.Revision++
	current.ForgottenThrough = current.Revision
	return current, nil
}

func ValidateMemoryWrite(entry MemoryEntry, current MemoryRevision, expected int64) error {
	if expected != current.Revision {
		return fail(StaleVersion, "memory")
	}
	if entry.Revision != expected {
		return fail(StaleVersion, "memory_entry_revision")
	}
	if entry.Key != current.Key || entry.Project != current.Project {
		return fail(ScopeDenied, "memory_entry")
	}
	if entry.ID == "" || strings.TrimSpace(entry.Text) == "" || entry.Forgotten || len(entry.Sources) == 0 {
		return fail(Invalid, "memory_entry")
	}
	if err := ValidateMemoryContent(entry); err != nil {
		return err
	}
	if slices.Contains(current.ForgottenSourceIDs, entry.ID) {
		return fail(ContextStale, "forgotten_entry")
	}
	return CheckContext(ContextSnapshot{Memory: current, Text: entry.Text, Sources: entry.Sources, ProvenanceComplete: true}, current)
}

// EntryBadge excludes revoked/unpaired sources. Offline cached data retains its
// separate freshness marker rather than becoming an authoritative empty list.
func EntryBadge(rows []BotSummary) (unread, pending int64) {
	for _, r := range rows {
		if CheckSource(r.Source, false) != nil {
			continue
		}
		unread += r.UnreadCount
		pending += r.PendingPermissions
	}
	return
}
