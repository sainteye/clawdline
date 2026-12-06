package http

import (
	"sort"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Wire projections are explicit generated-contract values. Port DTOs have no JSON tags.
// Native binding identities appear only in the authenticated export.

func paWireTime(value time.Time) (string, error) {
	b, err := value.UTC().MarshalText()
	return string(b), err
}

func paWireBotKey(value pa.BotKey) contract.ProjectAssistantBotKey {
	var out contract.ProjectAssistantBotKey
	out.MachineID = value.MachineID
	out.BotID = value.BotID
	return out
}

func paWireProjectScope(value pa.ProjectScope) contract.ProjectAssistantProjectScope {
	var out contract.ProjectAssistantProjectScope
	out.MachineID = value.MachineID
	out.ProjectID = value.ProjectID
	out.CanonicalID = value.CanonicalID
	out.Kind = contract.ProjectAssistantProjectKind(value.Kind)
	return out
}

func paWireProjectSelection(value pa.ProjectSelection) contract.ProjectAssistantProjectSelection {
	var out contract.ProjectAssistantProjectSelection
	out.MachineID = value.MachineID
	out.ProjectID = value.ProjectID
	return out
}

func paWireAppearance(value pa.Appearance) contract.ProjectAssistantAppearance {
	var out contract.ProjectAssistantAppearance
	out.Shape = contract.ProjectAssistantShape(value.Shape)
	out.Color = value.Color
	return out
}

func paWireInstructionSnapshot(value pa.InstructionSnapshot) contract.ProjectAssistantInstructions {
	var out contract.ProjectAssistantInstructions
	out.Revision = value.Revision
	out.Text = value.Text
	out.RoleSnapshotRef = value.RoleSnapshotRef
	return out
}

func paDomainRosterEdit(value *contract.ProjectAssistantRosterEdit) (*pa.RosterEdit, error) {
	if value == nil {
		return nil, nil
	}
	edit := &pa.RosterEdit{DesignateLead: value.DesignateLead, NewSession: value.FreshContext}
	switch value.Pinned {
	case "":
	case contract.ProjectAssistantSidebarPinPinned, contract.ProjectAssistantSidebarPinUnpinned:
		pinned := value.Pinned == contract.ProjectAssistantSidebarPinPinned
		edit.Pinned = &pinned
	default:
		return nil, paHTTPFailure(pa.Invalid, "sidebar_pin")
	}
	if value.Section != nil {
		edit.Section = &value.Section.Name
	}
	return edit, nil
}

func paWireBot(value pa.Bot) (contract.ProjectAssistantBot, error) {
	var out contract.ProjectAssistantBot
	out.Key = paWireBotKey(value.Key)
	out.Project = paWireProjectScope(value.Project)
	out.ConversationID = value.ConversationID
	out.Name = value.Name
	out.Appearance = paWireAppearance(value.Appearance)
	out.Agent = contract.ProjectAssistantAgent(value.Agent)
	out.PermissionPolicy = contract.ProjectAssistantPermissionPolicy(value.PermissionPolicy)
	for _, a := range value.FallbackAgents.Agents() {
		out.FallbackAgents = append(out.FallbackAgents, contract.ProjectAssistantAgent(a))
	}
	for _, step := range value.FallbackSteps.Steps() {
		out.FallbackSteps = append(out.FallbackSteps, contract.ProjectAssistantFallbackStep{Agent: contract.ProjectAssistantAgent(step.Agent), LoginProfile: step.LoginProfile})
	}
	out.Mode = value.Mode
	out.Notify = value.Notify
	out.WorkReview = value.WorkReview
	// Always a list, never null: an absent field is how a console recognises a
	// source older than Bot tools.
	out.Tools = append([]string{}, value.Tools...)
	out.ComputerEnabled = value.ComputerEnabled
	if len(value.ComputerAllowedApps) > 0 {
		out.ComputerAllowedApps = append([]string{}, value.ComputerAllowedApps...)
	}
	out.ReplyInput = string(value.ReplyInput.Effective())
	out.LoginProfile = value.LoginProfile
	if len(value.Extensions.Skills)+len(value.Extensions.Connectors) > 0 {
		out.Extensions = paWireExtensions(value.Extensions)
	}
	if value.RuntimeSettings.Model != "" || len(value.RuntimeSettings.Options) > 0 {
		options := value.RuntimeSettings.Options
		if options == nil {
			options = map[string]string{}
		}
		out.RuntimeSettings = &contract.ProjectAssistantRuntimeSettings{Model: value.RuntimeSettings.Model, Options: options}
	}
	out.Hidden = value.Hidden
	out.Lead = value.Lead
	out.SidebarSection = value.SidebarSection
	if value.SidebarPinned != nil {
		out.SidebarPinned = contract.ProjectAssistantSidebarPinUnpinned
		if *value.SidebarPinned {
			out.SidebarPinned = contract.ProjectAssistantSidebarPinPinned
		}
	}
	out.ManageTeam = value.CanManageTeam()
	out.BackgroundThreads = int64(value.BackgroundConcurrency())
	if value.CreatedBy != nil {
		key := paWireBotKey(*value.CreatedBy)
		out.CreatedBy = &key
	}
	out.Instructions = paWireInstructionSnapshot(value.Instructions)
	out.Version = value.Version
	convertedCreatedAt, err := paWireTime(value.CreatedAt)
	if err != nil {
		return out, err
	}
	out.CreatedAt = convertedCreatedAt
	convertedUpdatedAt, err := paWireTime(value.UpdatedAt)
	if err != nil {
		return out, err
	}
	out.UpdatedAt = convertedUpdatedAt
	return out, nil
}

func paWireConversation(value pa.Conversation) contract.ProjectAssistantConversation {
	var out contract.ProjectAssistantConversation
	out.Key = paWireBotKey(value.Key)
	out.ID = value.ID
	out.Generation = value.Generation
	out.BindingID = value.BindingID
	out.LastMessageSeq = value.LastMessageSeq
	out.MemoryRevision = value.MemoryRevision
	out.ActiveTurnID = value.ActiveTurnID
	out.Version = value.Version
	return out
}

func paWireFence(value pa.Fence) contract.ProjectAssistantFence {
	var out contract.ProjectAssistantFence
	out.Key = paWireBotKey(value.Key)
	out.Project = paWireProjectScope(value.Project)
	out.ConversationID = value.ConversationID
	out.BindingID = value.BindingID
	out.Generation = value.Generation
	return out
}

func paWireTurn(value pa.Turn) contract.ProjectAssistantTurn {
	var out contract.ProjectAssistantTurn
	out.Origin = string(value.Origin)
	out.ExchangeID = value.ExchangeID
	out.Hops = int64(value.Hops)
	for _, f := range value.Attempts {
		out.Attempts = append(out.Attempts, contract.ProjectAssistantAttemptFact{LoginProfile: f.LoginProfile, Ordinal: int64(f.Ordinal), Agent: contract.ProjectAssistantAgent(f.Agent), Fence: paWireFence(f.Fence), Stage: string(f.Stage), SendStarted: f.SendStarted, Effect: f.Effect, CleanupConfirmed: f.CleanupConfirmed, Reason: f.Reason, Opened: f.Opened, SendReturned: f.SendReturned, NativeActivity: f.NativeActivity, ToolActivity: f.ToolActivity, AnswerObserved: f.AnswerObserved, ResumeBindingID: f.ResumeBindingID, CarryKind: f.CarryKind, CarryAfterSeq: f.CarryAfterSeq})
	}
	out.ID = value.ID
	out.Fence = paWireFence(value.Fence)
	out.MessageID = value.MessageID
	out.State = contract.ProjectAssistantTurnState(value.State)
	out.Instructions = paWireInstructionSnapshot(value.Instructions)
	out.MemoryRevision = value.MemoryRevision
	out.IdempotencyKey = value.IdempotencyKey
	if value.StartedAt != nil {
		out.StartedAt = value.StartedAt.UTC().Format(time.RFC3339)
	}
	out.JoinedTurnID = value.JoinedTurnID
	out.QueueEditID = value.QueueEditID
	out.ReleasedRestart = value.ReleasedRestart
	if value.State == pa.TurnQueued {
		out.SteerFallback = string(value.SteerFallback)
		out.Steering = value.Steering
	}
	if value.Failure != nil {
		converted := paWireFailure(*value.Failure)
		out.Failure = &converted
	}
	return out
}

func paWireExecutionBinding(value pa.ExecutionBinding) contract.ProjectAssistantExecutionBinding {
	var out contract.ProjectAssistantExecutionBinding
	out.PrimarySupersededAt = value.PrimarySupersededAt
	out.LoginProfile = value.LoginProfile
	out.Fence = paWireFence(value.Fence)
	out.Agent = contract.ProjectAssistantAgent(value.Agent)
	out.NativeSessionID = value.NativeSessionID
	out.MemoryRevision = value.MemoryRevision
	out.ForgottenThrough = value.ForgottenThrough
	out.InstructionRevision = value.InstructionRevision
	out.Revoked = value.Revoked
	return out
}

func paWireReactions(reactions []pa.ReactionActor) []contract.ProjectAssistantReactionActor {
	var out []contract.ProjectAssistantReactionActor
	for _, a := range reactions {
		v := contract.ProjectAssistantReactionActor{ID: a.ID, Kind: a.Kind, Name: a.Name, Revision: a.Revision, Emojis: a.Emojis, Own: a.Own}
		if a.Appearance != nil {
			v.Appearance = &contract.ProjectAssistantAppearance{Color: a.Appearance.Color, Shape: contract.ProjectAssistantShape(a.Appearance.Shape)}
		}
		if a.Bot != nil {
			b := paWireBotKey(*a.Bot)
			v.Bot = &b
		}
		out = append(out, v)
	}
	return out
}

func paWireMessage(value pa.Message) (contract.ProjectAssistantMessage, error) {
	out := contract.ProjectAssistantMessage{Reactions: paWireReactions(value.Reactions)}
	if value.Exchange != nil {
		x := paWireExchange(*value.Exchange)
		out.Exchange = &x
	}
	out.ID = value.ID
	out.Fence = paWireFence(value.Fence)
	out.Seq = value.Seq
	out.TurnID = value.TurnID
	out.Kind = contract.ProjectAssistantMessageKind(value.Kind)
	out.Text = value.Text
	out.QuoteMessageID = value.QuoteMessageID
	out.PeerExchangeID = value.PeerExchangeID
	out.Notice = paWireNotice(value.Notice)
	out.Work = paWireWorkEvent(value.Work)
	if d := value.DecisionReply; d != nil {
		out.DecisionReply = &contract.ProjectAssistantDecisionReply{OfferID: d.OfferID, Question: d.Question, Answer: d.Answer, SourceBotID: d.SourceBotID}
	}
	for _, file := range value.Files {
		out.Files = append(out.Files, paWireInput(file))
	}
	if value.Output != nil {
		o := paWireOutput(*value.Output)
		out.Output = &o
	}
	for _, a := range value.Attachments {
		out.Attachments = append(out.Attachments, contract.ProjectAssistantAttachment{ID: a.ID, MediaType: a.MediaType, Bytes: a.Bytes, Deleted: a.Deleted})
	}
	convertedAt, err := paWireTime(value.At)
	if err != nil {
		return out, err
	}
	out.At = convertedAt
	return out, nil
}

func paWirePermissionOption(value pa.PermissionOption) contract.ProjectAssistantPermissionOption {
	var out contract.ProjectAssistantPermissionOption
	out.ID = value.ID
	out.Label = value.Label
	out.ReadOnly = value.ReadOnly
	out.Allow = value.Allow
	out.Kind = contract.ProjectAssistantPermissionOptionKind(value.Kind)
	return out
}

func paWirePermissionOffer(value pa.PermissionOffer) (contract.ProjectAssistantPermissionOffer, error) {
	var out contract.ProjectAssistantPermissionOffer
	out.ID = value.ID
	out.Fence = paWireFence(value.Fence)
	out.TurnID = value.TurnID
	out.NativeRequestID = value.NativeRequestID
	out.Options = make([]contract.ProjectAssistantPermissionOption, len(value.Options))
	for i := range value.Options {
		out.Options[i] = paWirePermissionOption(value.Options[i])
	}
	convertedExpiresAt, err := paWireTime(value.ExpiresAt)
	if err != nil {
		return out, err
	}
	out.ExpiresAt = convertedExpiresAt
	out.State = contract.ProjectAssistantPermissionState(value.State)
	out.SelectedOptionID = value.SelectedOptionID
	out.Kind = value.Kind
	if d := value.Decision; d != nil {
		out.Decision = &contract.ProjectAssistantDecisionRequest{
			Question: d.Question, ExchangeID: d.ExchangeID, SourceBotID: d.SourceBotID,
			Request: d.Request, AnswerText: d.AnswerText, Memory: d.Memory, MemoryExchangeID: d.MemoryExchangeID, WithdrawnReason: d.WithdrawnReason,
		}
	}
	if a := value.Action; a != nil {
		action := contract.ProjectAssistantPermissionAction{Title: a.Title, ToolKind: a.ToolKind, Detail: a.Detail, Shortened: a.Shortened, Diffs: make([]contract.ProjectAssistantPermissionDiff, len(a.Diffs))}
		for i, d := range a.Diffs {
			action.Diffs[i] = contract.ProjectAssistantPermissionDiff{Path: d.Path, OldText: d.OldText, NewText: d.NewText}
		}
		out.Action = &action
	}
	return out, nil
}

func paWireWorkLink(value pa.WorkLink) contract.ProjectAssistantWorkLink {
	var out contract.ProjectAssistantWorkLink
	out.ID = value.ID
	out.Fence = paWireFence(value.Fence)
	out.TurnID = value.TurnID
	out.TaskID = value.TaskID
	out.BoardItemID = value.BoardItemID
	out.State = contract.ProjectAssistantWorkState(value.State)
	out.ResultMessageID = value.ResultMessageID
	out.ContinuationEnabled = value.ContinuationEnabled
	out.AutoClose = value.AutoClose == nil || *value.AutoClose
	if value.Close.Decision != "" {
		out.Close = &value.Close
	}
	out.CloseBlocker = value.CloseBlocker
	out.ReportRound = int64(value.ReportRound)
	out.ReportStatus = value.ReportStatus
	out.DeliveryUnknown = value.DeliveryUnknown
	out.ReviewEndReason = value.ReviewEndReason
	if !value.ReviewDeadline.IsZero() {
		out.ReviewDeadline = value.ReviewDeadline.UTC().Format(time.RFC3339Nano)
	}
	out.LandingCommit = value.LandingCommit
	out.Title = value.Title
	out.DeliveryCommit = value.DeliveryCommit
	out.LandingTarget = value.LandingTarget
	out.WorkerTerminal = value.WorkerTerminal
	out.WorkerSession = value.WorkerSession
	out.Agent = value.Agent
	out.Model = value.Model
	out.Effort = value.Effort
	out.TargetProjectID = value.TargetProjectID
	out.Project = value.Project
	out.Landing = value.Landing
	out.LandingNote = value.LandingNote
	out.FailureReason = contract.BrokerSpawnFailureReason(value.FailureReason)
	if len(value.ReportFiles) > 0 {
		out.ReportFiles = make([]contract.ProjectAssistantWorkReportFile, len(value.ReportFiles))
		for i, rf := range value.ReportFiles {
			out.ReportFiles[i] = contract.ProjectAssistantWorkReportFile{
				Name:   rf.Name,
				Bytes:  int64(rf.Bytes),
				Sha256: rf.SHA256,
			}
		}
	}
	if !value.StartedAt.IsZero() {
		out.StartedAt = value.StartedAt.UTC().Format(time.RFC3339Nano)
	}
	if !value.FinishedAt.IsZero() {
		out.FinishedAt = value.FinishedAt.UTC().Format(time.RFC3339Nano)
	}
	return out
}

func paWireMemorySource(value pa.MemorySource) contract.ProjectAssistantMemorySource {
	var out contract.ProjectAssistantMemorySource
	out.ID = value.ID
	out.Key = paWireBotKey(value.Key)
	out.Project = paWireProjectScope(value.Project)
	out.Kind = value.Kind
	out.Revision = value.Revision
	return out
}

func paWireMemoryRevision(value pa.MemoryRevision) contract.ProjectAssistantMemoryRevision {
	var out contract.ProjectAssistantMemoryRevision
	out.Key = paWireBotKey(value.Key)
	out.Project = paWireProjectScope(value.Project)
	out.Revision = value.Revision
	out.ForgottenThrough = value.ForgottenThrough
	out.ForgottenSourceIds = make([]string, len(value.ForgottenSourceIDs))
	for i := range value.ForgottenSourceIDs {
		out.ForgottenSourceIds[i] = value.ForgottenSourceIDs[i]
	}
	return out
}

func paWireMemoryEntry(value pa.MemoryEntry) contract.ProjectAssistantMemoryEntry {
	var out contract.ProjectAssistantMemoryEntry
	if !value.UpdatedAt.IsZero() {
		out.UpdatedAt = value.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	out.ID = value.ID
	out.Key = paWireBotKey(value.Key)
	out.Project = paWireProjectScope(value.Project)
	out.Kind, out.Title, out.Summary = value.Kind, value.Title, value.Summary
	out.Text = value.Text
	out.Sources = make([]contract.ProjectAssistantMemorySource, len(value.Sources))
	for i := range value.Sources {
		out.Sources[i] = paWireMemorySource(value.Sources[i])
	}
	out.Revision = value.Revision
	out.Forgotten = value.Forgotten
	return out
}

func paWireContextSnapshot(value pa.ContextSnapshot) contract.ProjectAssistantContextSnapshot {
	var out contract.ProjectAssistantContextSnapshot
	out.Memory = paWireMemoryRevision(value.Memory)
	out.Text = value.Text
	out.Sources = make([]contract.ProjectAssistantMemorySource, len(value.Sources))
	for i := range value.Sources {
		out.Sources[i] = paWireMemorySource(value.Sources[i])
	}
	out.ProvenanceComplete = value.ProvenanceComplete
	return out
}

func paWireSourceStatus(value pa.SourceStatus) (contract.ProjectAssistantSourceStatus, error) {
	var out contract.ProjectAssistantSourceStatus
	out.MachineID = value.MachineID
	out.DevServersSupported = value.DevServersSupported
	out.LeadCallSupported = value.LeadCallSupported
	out.State = contract.ProjectAssistantSourceState(value.State)
	out.Readable = value.Readable
	out.Writable = value.Writable
	out.Fresh = value.Fresh
	convertedObservedAt, err := paWireTime(value.ObservedAt)
	if err != nil {
		return out, err
	}
	out.ObservedAt = convertedObservedAt
	out.Access = contract.ProjectAssistantAccess(value.Access)
	out.Capabilities = make([]contract.ProjectAssistantCapabilities, len(value.Capabilities))
	for i := range value.Capabilities {
		out.Capabilities[i] = paWireCapabilities(value.Capabilities[i])
	}
	return out, nil
}

func paWireReadCursor(value pa.ReadCursor) contract.ProjectAssistantReadCursor {
	var out contract.ProjectAssistantReadCursor
	out.Key = paWireBotKey(value.Key)
	out.ConversationID = value.ConversationID
	out.ReaderID = value.ReaderID
	out.MessageSeq = value.MessageSeq
	return out
}

func paWireBotSummary(value pa.BotSummary) (contract.ProjectAssistantBotSummary, error) {
	var out contract.ProjectAssistantBotSummary
	convertedBot, err := paWireBot(value.Bot)
	if err != nil {
		return out, err
	}
	out.Bot = convertedBot
	out.Status = value.Status
	out.CompletedTurnID = value.CompletedTurnID
	if value.Failure != nil {
		converted := paWireFailure(*value.Failure)
		out.Failure = &converted
	}
	out.LatestMessage = value.LatestMessage
	out.LatestMessageKind = string(value.LatestMessageKind)
	out.LatestMessageNotice = paWireNotice(value.LatestMessageNotice)
	out.PendingDecisionKind = value.PendingDecisionKind
	out.Activity = value.Activity
	convertedActivityAt, err := paWireTime(value.ActivityAt)
	if err != nil {
		return out, err
	}
	out.ActivityAt = convertedActivityAt
	out.UnreadCount = value.UnreadCount
	out.HasActivity = value.HasActivity
	// Metadata events have no reader observation. Scope only that exact zero
	// value to its Bot; never repair a nonzero cursor or acknowledge a read.
	cursor := value.ReadCursor
	if cursor == (pa.ReadCursor{}) {
		cursor.Key = value.Bot.Key
		cursor.ConversationID = value.Bot.ConversationID
	}
	out.ReadCursor = paWireReadCursor(cursor)
	out.PendingPermissions = value.PendingPermissions
	out.ActiveWork = value.ActiveWork
	if work := value.BackgroundWork; work != nil {
		out.BackgroundWork = &contract.ProjectAssistantBackgroundWork{
			Working: work.Working, Waiting: work.Waiting, NeedsInput: work.NeedsInput, Commands: work.Commands,
		}
	}
	if work := value.DispatchedWork; work != nil {
		out.DispatchedWork = &contract.ProjectAssistantDispatchedWork{
			Running: work.Running, Executing: work.Executing, NeedsYou: work.NeedsYou, Delivered: work.Delivered,
			AwaitingDispatcher: work.AwaitingDispatcher,
		}
	}
	out.Version = value.Version
	convertedSource, err := paWireSourceStatus(value.Source)
	if err != nil {
		return out, err
	}
	out.Source = convertedSource
	return out, nil
}

func paWireNotice(n *pa.NoticeRef) *contract.ProjectAssistantNoticeRef {
	if n == nil {
		return nil
	}
	out := &contract.ProjectAssistantNoticeRef{
		Key: n.Key, TokensBefore: n.TokensBefore, TokensAfter: n.TokensAfter, Cause: n.Cause,
		Requester: n.Requester, TaskTitle: n.TaskTitle, FailureCode: n.FailureCode, FailureField: n.FailureField,
	}
	if n.RequesterAppearance != nil {
		appearance := paWireAppearance(*n.RequesterAppearance)
		out.RequesterAppearance = &appearance
	}
	return out
}

func paWireTrace(value pa.Trace) contract.ProjectAssistantTrace {
	var out contract.ProjectAssistantTrace
	out.ID = value.ID
	out.TurnID = value.TurnID
	out.Category = value.Category
	out.Text = value.Text
	out.Complete = value.Complete
	return out
}

func paWireEvent(value pa.Event) (contract.ProjectAssistantEvent, error) {
	var out contract.ProjectAssistantEvent
	out.Version = value.Version
	out.ID = value.ID
	out.Seq = value.Seq
	out.Fence = paWireFence(value.Fence)
	out.Kind = contract.ProjectAssistantEventKind(value.Kind)
	convertedAt, err := paWireTime(value.At)
	if err != nil {
		return out, err
	}
	out.At = convertedAt
	if value.Message != nil {
		converted, err := paWireMessage(*value.Message)
		if err != nil {
			return out, err
		}
		out.Message = &converted
	}
	if value.Turn != nil {
		converted := paWireTurn(*value.Turn)
		out.Turn = &converted
	}
	if value.Permission != nil {
		converted, err := paWirePermissionOffer(*value.Permission)
		if err != nil {
			return out, err
		}
		out.Permission = &converted
	}
	if value.Work != nil {
		converted := paWireWorkLink(*value.Work)
		out.Work = &converted
	}
	if value.Memory != nil {
		converted := paWireMemoryRevision(*value.Memory)
		out.Memory = &converted
	}
	if value.Bot != nil {
		converted, err := paWireBotSummary(*value.Bot)
		if err != nil {
			return out, err
		}
		out.Bot = &converted
	}
	if value.Read != nil {
		converted := paWireReadCursor(*value.Read)
		out.Read = &converted
	}
	if value.Trace != nil {
		converted := paWireTrace(*value.Trace)
		out.Trace = &converted
	}
	if value.Source != nil {
		converted, err := paWireSourceStatus(*value.Source)
		if err != nil {
			return out, err
		}
		out.Source = &converted
	}
	return out, nil
}

func paWireCommand(value pa.Command) contract.ProjectAssistantCommand {
	var out contract.ProjectAssistantCommand
	out.Key = paWireBotKey(value.Key)
	out.Operation = contract.ProjectAssistantOperation(value.Operation)
	out.IdempotencyKey = value.IdempotencyKey
	out.ContentHash = value.ContentHash
	out.ClientAttemptID = value.ClientAttemptID
	return out
}

func paWireReceipt(value pa.Receipt) contract.ProjectAssistantReceipt {
	var out contract.ProjectAssistantReceipt
	out.Command = paWireCommand(value.Command)
	out.ID = value.ID
	out.State = contract.ProjectAssistantEffectState(value.State)
	out.ResourceID = value.ResourceID
	out.EventSeq = value.EventSeq
	return out
}

func paWireCapabilities(value pa.Capabilities) contract.ProjectAssistantCapabilities {
	var out contract.ProjectAssistantCapabilities
	out.Key = paWireBotKey(value.Key)
	out.Project = paWireProjectScope(value.Project)
	out.Agent = contract.ProjectAssistantAgent(value.Agent)
	out.CliVersion = value.CLIVersion
	out.AdapterVersion = value.AdapterVersion
	out.Evidence = value.Evidence
	out.ReadOnlyEnforced = value.ReadOnlyEnforced
	out.NativeMemory = contract.ProjectAssistantNativeMemoryMode(value.NativeMemory)
	out.NativeMemoryVerified = value.NativeMemoryVerified
	out.Resume = value.Resume
	out.SendMessage = value.SendMessage
	if value.Unavailable != nil {
		converted := paWireFailure(*value.Unavailable)
		out.Unavailable = &converted
	}
	return out
}

func paWireFailure(value pa.Failure) contract.ProjectAssistantFailure {
	var out contract.ProjectAssistantFailure
	out.Code = contract.ProjectAssistantErrorCode(value.Code)
	out.Field = value.Field
	out.RetryAfterSeconds = value.RetryAfterSeconds
	return out
}

func paDomainBotKey(value contract.ProjectAssistantBotKey) pa.BotKey {
	var out pa.BotKey
	out.MachineID = value.MachineID
	out.BotID = value.BotID
	return out
}

func paDomainProjectScope(value contract.ProjectAssistantProjectScope) pa.ProjectScope {
	var out pa.ProjectScope
	out.MachineID = value.MachineID
	out.ProjectID = value.ProjectID
	out.CanonicalID = value.CanonicalID
	out.Kind = pa.ProjectKind(value.Kind)
	return out
}

func paDomainProjectSelection(value contract.ProjectAssistantProjectSelection) pa.ProjectSelection {
	var out pa.ProjectSelection
	out.MachineID = value.MachineID
	out.ProjectID = value.ProjectID
	return out
}

func paDomainAppearance(value contract.ProjectAssistantAppearance) pa.Appearance {
	var out pa.Appearance
	out.Shape = pa.Shape(value.Shape)
	out.Color = value.Color
	return out
}

func paDomainFence(value contract.ProjectAssistantFence) pa.Fence {
	var out pa.Fence
	out.Key = paDomainBotKey(value.Key)
	out.Project = paDomainProjectScope(value.Project)
	out.ConversationID = value.ConversationID
	out.BindingID = value.BindingID
	out.Generation = value.Generation
	return out
}

func paDomainCommand(value contract.ProjectAssistantCommand) pa.Command {
	var out pa.Command
	out.Key = paDomainBotKey(value.Key)
	out.Operation = pa.Operation(value.Operation)
	out.IdempotencyKey = value.IdempotencyKey
	out.ContentHash = value.ContentHash
	out.ClientAttemptID = value.ClientAttemptID
	return out
}

func paDomainReadCursor(value contract.ProjectAssistantReadCursor) pa.ReadCursor {
	var out pa.ReadCursor
	out.Key = paDomainBotKey(value.Key)
	out.ConversationID = value.ConversationID
	out.ReaderID = value.ReaderID
	out.MessageSeq = value.MessageSeq
	return out
}

func paDomainMemorySource(value contract.ProjectAssistantMemorySource) pa.MemorySource {
	var out pa.MemorySource
	out.ID = value.ID
	out.Key = paDomainBotKey(value.Key)
	out.Project = paDomainProjectScope(value.Project)
	out.Kind = value.Kind
	out.Revision = value.Revision
	return out
}

func paDomainMemoryEntry(value contract.ProjectAssistantMemoryEntry) pa.MemoryEntry {
	var out pa.MemoryEntry
	out.ID = value.ID
	out.Key = paDomainBotKey(value.Key)
	out.Project = paDomainProjectScope(value.Project)
	out.Kind, out.Title, out.Summary = value.Kind, value.Title, value.Summary
	out.Text = value.Text
	out.Sources = make([]pa.MemorySource, len(value.Sources))
	for i := range value.Sources {
		out.Sources[i] = paDomainMemorySource(value.Sources[i])
	}
	out.Revision = value.Revision
	out.Forgotten = value.Forgotten
	return out
}

func paWireExport(value app.Export) (contract.ProjectAssistantExport, error) {
	var out contract.ProjectAssistantExport
	ids := make([]string, 0, len(value.ArtifactTitles))
	for id := range value.ArtifactTitles {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		t := value.ArtifactTitles[id]
		out.ArtifactTitles = append(out.ArtifactTitles, contract.ProjectAssistantArtifactTitle{ArtifactID: t.ArtifactID, OutputID: t.OutputID, Title: t.Title, Version: t.Version})
	}
	out.GroupSchemaVersion = int64(value.GroupSchemaVersion)
	for _, routine := range value.Routines {
		converted, err := paWireExportRoutine(routine)
		if err != nil {
			return out, err
		}
		out.Routines = append(out.Routines, converted)
	}
	for _, run := range value.RoutineRuns {
		converted, err := paWireExportRoutineRun(run)
		if err != nil {
			return out, err
		}
		out.RoutineRuns = append(out.RoutineRuns, converted)
	}
	for _, group := range value.Groups {
		converted, err := paWireExportGroup(group)
		if err != nil {
			return out, err
		}
		out.Groups = append(out.Groups, converted)
	}
	for _, x := range value.Exchanges {
		out.Exchanges = append(out.Exchanges, paWireExchange(x))
	}
	out.ContractVersion = value.ContractVersion
	out.SchemaVersion = int64(value.SchemaVersion)
	convertedBot, err := paWireBot(value.Bot)
	if err != nil {
		return out, err
	}
	out.Bot = convertedBot
	out.Conversation = paWireConversation(value.Conversation)
	out.Context = paWireContextSnapshot(value.Context)
	out.Memory = paWireMemoryRevision(value.Memory)
	out.Bindings = make([]contract.ProjectAssistantExecutionBinding, len(value.Bindings))
	for i := range value.Bindings {
		out.Bindings[i] = paWireExecutionBinding(value.Bindings[i])
	}
	out.Events = make([]contract.ProjectAssistantEvent, len(value.Events))
	for i := range value.Events {
		converted, err := paWireEvent(value.Events[i])
		if err != nil {
			return out, err
		}
		out.Events[i] = converted
	}
	out.MemoryEntries = make([]contract.ProjectAssistantMemoryEntry, len(value.MemoryEntries))
	for i := range value.MemoryEntries {
		out.MemoryEntries[i] = paWireMemoryEntry(value.MemoryEntries[i])
	}
	value.Messages = value.DisplayMessages()
	out.Messages = make([]contract.ProjectAssistantMessage, len(value.Messages))
	for i := range value.Messages {
		converted, err := paWireMessage(value.Messages[i])
		if err != nil {
			return out, err
		}
		out.Messages[i] = converted
	}
	out.Permissions = make([]contract.ProjectAssistantPermissionOffer, len(value.Permissions))
	for i := range value.Permissions {
		converted, err := paWirePermissionOffer(value.Permissions[i])
		if err != nil {
			return out, err
		}
		out.Permissions[i] = converted
	}
	out.ReadCursors = make([]contract.ProjectAssistantReadCursor, len(value.ReadCursors))
	for i := range value.ReadCursors {
		out.ReadCursors[i] = paWireReadCursor(value.ReadCursors[i])
	}
	out.Receipts = make([]contract.ProjectAssistantReceipt, len(value.Receipts))
	for i := range value.Receipts {
		out.Receipts[i] = paWireReceipt(value.Receipts[i])
	}
	out.Turns = make([]contract.ProjectAssistantTurn, len(value.Turns))
	for i := range value.Turns {
		out.Turns[i] = paWireTurn(value.Turns[i])
	}
	out.WorkLinks = make([]contract.ProjectAssistantWorkLink, len(value.WorkLinks))
	for i := range value.WorkLinks {
		out.WorkLinks[i] = paWireWorkLink(value.WorkLinks[i])
	}
	return out, nil
}

// Export retains the stored schedule, unlike the routine list's display
// projection, which normalizes legacy intervals and omits execution provenance.
func paWireExportRoutine(value pa.Routine) (contract.ProjectAssistantExportRoutine, error) {
	out := contract.ProjectAssistantExportRoutine{
		ID: value.ID, Key: paWireBotKey(value.Key), Project: paWireProjectScope(value.Project),
		ConversationID: value.ConversationID, Name: value.Name, Instruction: value.Instruction,
		IntervalSeconds: value.IntervalSeconds, TimeoutSeconds: value.TimeoutSeconds,
		Enabled: value.Enabled, Deleted: value.Deleted, Version: value.Version, DefinitionVersion: value.DefinitionVersion,
		Progress: value.Progress, ProgressRevision: value.ProgressRevision,
		FollowUp: value.FollowUp, FollowUpChain: int64(value.FollowUpChain), Title: value.Title, MemoryRevision: value.MemoryRevision,
	}
	var err error
	if out.NextDue, err = paWireTime(value.NextDue); err != nil {
		return out, err
	}
	for _, trigger := range value.Triggers {
		out.Triggers = append(out.Triggers, contract.ProjectAssistantExportRoutineTrigger{
			Type: trigger.Type, Seconds: trigger.Seconds, At: trigger.At, Expression: trigger.Expression,
			TimeZone: trigger.TimeZone, Source: trigger.Source, Event: trigger.Event, Filters: trigger.Filters,
		})
	}
	for _, next := range value.NextRuns {
		text, err := paWireTime(next)
		if err != nil {
			return out, err
		}
		out.NextRuns = append(out.NextRuns, text)
	}
	return out, nil
}

func paWireExportRoutineRun(value pa.RoutineRun) (contract.ProjectAssistantExportRoutineRun, error) {
	out := contract.ProjectAssistantExportRoutineRun{
		ID: value.ID, RoutineID: value.RoutineID, Source: value.Source,
		Key: paWireBotKey(value.Key), Project: paWireProjectScope(value.Project), ConversationID: value.ConversationID,
		TurnID: value.TurnID, BindingID: value.BindingID, State: contract.ProjectAssistantTurnState(value.State),
		Instruction: value.Instruction, TimeoutSeconds: value.TimeoutSeconds, Published: value.Published,
		MemoryRevision: value.MemoryRevision, RetryCount: int64(value.RetryCount), NotStartedProved: value.NotStartedProved,
		DeliveryID: value.DeliveryID, Event: value.Event,
	}
	var err error
	if out.CreatedAt, err = paWireTime(value.CreatedAt); err != nil {
		return out, err
	}
	if !value.NotBefore.IsZero() {
		if out.NotBefore, err = paWireTime(value.NotBefore); err != nil {
			return out, err
		}
	}
	if value.FinishedAt != nil {
		if out.FinishedAt, err = paWireTime(*value.FinishedAt); err != nil {
			return out, err
		}
	}
	return out, nil
}

func paWireExportGroup(value app.GroupExport) (contract.ProjectAssistantExportGroupState, error) {
	g, room := value.Group, value.Room
	out := contract.ProjectAssistantExportGroupState{
		Group: contract.ProjectAssistantExportGroup{Key: paWireBotKey(g.Key), Project: paWireProjectScope(g.Project),
			ConversationID: g.ConversationID, Name: g.Name, MembershipRevision: g.MembershipRevision,
			Version: g.Version, Deleted: g.Deleted, Members: []contract.ProjectAssistantExportGroupMember{}},
		Room: contract.ProjectAssistantExportRoomState{Group: paWireBotKey(room.Group), Revision: room.Revision,
			Epoch: room.Epoch, Running: room.Running, Pending: room.Pending, LateTurns: int64(room.LateTurns), StoppedAt: room.StoppedAt},
	}
	var err error
	if out.Group.CreatedAt, err = paWireTime(g.CreatedAt); err != nil {
		return out, err
	}
	if out.Group.UpdatedAt, err = paWireTime(g.UpdatedAt); err != nil {
		return out, err
	}
	for _, member := range g.Members {
		out.Group.Members = append(out.Group.Members, contract.ProjectAssistantExportGroupMember{Key: paWireBotKey(member.Key), JoinedRevision: member.JoinedRevision})
	}
	for _, ticket := range room.Overdue {
		out.Room.Overdue = append(out.Room.Overdue, contract.ProjectAssistantExportRoomTicket{Group: paWireBotKey(ticket.Group),
			Member: paWireBotKey(ticket.Member), Epoch: ticket.Epoch, JoinedRevision: ticket.JoinedRevision, Late: ticket.Late})
	}
	return out, nil
}

func paWireExchange(x pa.Exchange) contract.ProjectAssistantExchange {
	out := contract.ProjectAssistantExchange{ID: x.ID, Project: paWireProjectScope(x.Project), Source: contract.ProjectAssistantExchangeEndpoint{Key: paWireBotKey(x.Source.Key), ConversationID: x.Source.ConversationID}, Target: contract.ProjectAssistantExchangeEndpoint{Key: paWireBotKey(x.Target.Key), ConversationID: x.Target.ConversationID}, SourceTurnID: x.SourceTurnID, RequestTurnID: x.RequestTurnID, ReplyTurnID: x.ReplyTurnID, Request: x.Request, Title: pa.BotRequestTitle(x.Title, x.Request), Reply: x.Reply, Detail: x.Detail, Outcome: string(x.Outcome), Revision: x.Revision, Hops: int64(x.Hops), Delivery: x.Delivery}
	if !x.RequestAt.IsZero() {
		out.RequestAt = x.RequestAt.UTC().Format(time.RFC3339Nano)
	}
	if !x.ReplyAt.IsZero() {
		out.ReplyAt = x.ReplyAt.UTC().Format(time.RFC3339Nano)
	}
	for _, n := range x.Notes {
		out.Notes = append(out.Notes, contract.ProjectAssistantExchangeNote{ID: n.ID, Text: n.Text, At: n.At.UTC().Format(time.RFC3339Nano)})
	}
	if x.TargetProject != (pa.ProjectScope{}) {
		project := paWireProjectScope(x.TargetProject)
		out.TargetProject = &project
	}
	return out
}

func paWireOutput(o pa.Output) contract.ProjectAssistantOutput {
	return contract.ProjectAssistantOutput{ID: o.ID, Name: o.Name, Bytes: o.Bytes, Sha256: o.SHA256, ArtifactID: o.ArtifactID, TitleVersion: o.TitleVersion, Quiet: o.Quiet, Deleted: o.Deleted}
}

func paDomainAgents(agents []contract.ProjectAssistantAgent) []pa.Agent {
	if agents == nil {
		return nil
	}
	out := make([]pa.Agent, len(agents))
	for i, a := range agents {
		out[i] = pa.Agent(a)
	}
	return out
}
func paDomainOptionalAgents(agents []contract.ProjectAssistantAgent) *[]pa.Agent {
	if agents == nil {
		return nil
	}
	out := paDomainAgents(agents)
	return &out
}

func paDomainRuntimeSettings(value *contract.ProjectAssistantRuntimeSettings) *pa.RuntimeSettings {
	if value == nil {
		return nil
	}
	return &pa.RuntimeSettings{Model: value.Model, Options: value.Options}
}

func paDomainLoginSelection(v *contract.ProjectAssistantLoginSelection) *string {
	if v == nil {
		return nil
	}
	return &v.ID
}

func paDomainExtensions(v *contract.ProjectAssistantExtensionSelection) *pa.ExtensionSelection {
	if v == nil {
		return nil
	}
	out := pa.ExtensionSelection{Skills: []pa.ExtensionRef{}, Connectors: []pa.ExtensionRef{}}
	for _, r := range v.Skills {
		out.Skills = append(out.Skills, pa.ExtensionRef{ID: r.ID, Fingerprint: r.Fingerprint})
	}
	for _, r := range v.Connectors {
		out.Connectors = append(out.Connectors, pa.ExtensionRef{ID: r.ID, Fingerprint: r.Fingerprint})
	}
	return &out
}
func paWireExtensions(v pa.ExtensionSelection) *contract.ProjectAssistantExtensionSelection {
	out := &contract.ProjectAssistantExtensionSelection{Skills: []contract.ProjectAssistantExtensionRef{}, Connectors: []contract.ProjectAssistantExtensionRef{}}
	for _, r := range v.Skills {
		out.Skills = append(out.Skills, contract.ProjectAssistantExtensionRef{ID: r.ID, Fingerprint: r.Fingerprint})
	}
	for _, r := range v.Connectors {
		out.Connectors = append(out.Connectors, contract.ProjectAssistantExtensionRef{ID: r.ID, Fingerprint: r.Fingerprint})
	}
	return out
}

func paDomainFallbackSteps(steps []contract.ProjectAssistantFallbackStep) []pa.FallbackStep {
	if steps == nil {
		return nil
	}
	out := make([]pa.FallbackStep, len(steps))
	for i, step := range steps {
		out[i] = pa.FallbackStep{Agent: pa.Agent(step.Agent), LoginProfile: step.LoginProfile}
	}
	return out
}
func paDomainOptionalFallbackSteps(steps []contract.ProjectAssistantFallbackStep) *[]pa.FallbackStep {
	if steps == nil {
		return nil
	}
	out := paDomainFallbackSteps(steps)
	return &out
}

func paWireWorkEvent(value *pa.WorkEvent) *contract.ProjectAssistantWorkEvent {
	if value == nil {
		return nil
	}
	out := &contract.ProjectAssistantWorkEvent{TaskID: value.TaskID, Kind: contract.ProjectAssistantWorkEventKind(value.Kind),
		Title: value.Title, Round: int64(value.Round), Status: value.Status, State: contract.ProjectAssistantWorkState(value.State),
		Summary: value.Summary, Commit: value.Commit, CloseBlocker: value.CloseBlocker,
		FailureReason: contract.BrokerSpawnFailureReason(value.FailureReason),
		Reminder:      contract.ProjectAssistantWorkReminder(value.Reminder), SessionState: value.SessionState}
	if value.Close.Decision != "" {
		c := value.Close
		out.Close = &c
	}
	for _, f := range value.ReportFiles {
		out.ReportFiles = append(out.ReportFiles, contract.ProjectAssistantWorkReportFile{Name: f.Name, Bytes: int64(f.Bytes), Sha256: f.SHA256})
	}
	return out
}
