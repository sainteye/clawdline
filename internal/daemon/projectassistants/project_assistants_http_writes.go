package projectassistants

import (
	"net/http"
	"strings"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (h *projectAssistantHTTP) write(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	if strings.HasPrefix(route.action, "server-") {
		return h.devServerHTTP(w, r, route)
	}
	if strings.HasPrefix(route.action, "routine-") {
		return h.writeRoutine(w, r, route)
	}
	switch route.action {
	case "rename-artifact":
		return h.renameArtifact(w, r, route)
	case "create":
		return h.writeCreate(w, r, route)
	case "edit":
		return h.writeEdit(w, r, route)
	case "visibility":
		return h.writeVisibility(w, r, route)
	case "delete":
		return h.writeDelete(w, r, route)
	case "upload":
		return h.uploadInput(w, r, route)
	case "send":
		return h.writeSend(w, r, route)
	case "stop":
		return h.writeStop(w, r, route)
	case "queue-edit":
		return h.writeQueueEdit(w, r, route)
	case "send-now":
		return h.writeSendNow(w, r, route)
	case "answer":
		return h.writeAnswer(w, r, route)
	case "read":
		return h.writeMarkRead(w, r, route)
	case "observed":
		return h.writeObserve(w, r, route)
	case "rule-remove":
		return h.writeRuleRemove(w, r, route)
	case "forget":
		return h.writeForget(w, r, route)
	case "memory":
		return h.writeSaveMemory(w, r, route)
	}
	return nil, paHTTPFailure(pa.Invalid, "route")
}

func (h *projectAssistantHTTP) writeCreate(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantCreateRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.CreateOperation)
	if err != nil {
		return nil, err
	}
	settings := request.Settings
	if settings.Target.MachineID != command.Key.MachineID {
		return nil, paHTTPFailure(pa.ScopeDenied, "target_machine")
	}
	bot, receipt, err := h.options.Service.Create(r.Context(), command, pa.CreateBot{
		Target:           paDomainProjectSelection(settings.Target),
		Name:             settings.Name,
		Model:            settings.Model,
		Appearance:       paDomainAppearance(settings.Appearance),
		Agent:            pa.Agent(settings.Agent),
		FallbackAgents:   paDomainAgents(settings.FallbackAgents),
		FallbackSteps:    paDomainFallbackSteps(settings.FallbackSteps),
		PermissionPolicy: pa.PermissionPolicy(settings.PermissionPolicy),
		Mode:             settings.Mode,
		Instructions:     settings.Instructions,
		RoleSnapshotRef:  settings.RoleSnapshotRef,
	})
	return paHTTPBot(bot, receipt, err)
}

func (h *projectAssistantHTTP) writeEdit(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, computerEdit, err := h.decodeEdit(w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.EditOperation)
	if err != nil {
		return nil, err
	}
	settings := request.Settings
	roster, err := paDomainRosterEdit(settings.Roster)
	if err != nil {
		return nil, err
	}
	bot, receipt, err := h.options.Service.Edit(r.Context(), command, pa.EditBot{
		Roster:             roster,
		BackgroundThreads:  int(settings.BackgroundThreads),
		Agent:              pa.Agent(settings.Agent),
		Extensions:         paDomainExtensions(settings.Extensions),
		LoginProfile:       paDomainLoginSelection(settings.LoginProfile),
		RuntimeSettings:    paDomainRuntimeSettings(settings.RuntimeSettings),
		Notify:             settings.Notify,
		WorkReview:         settings.WorkReview,
		Tools:              paDomainOptionalTools(settings.Tools),
		ReplyInput:         pa.ReplyInput(settings.ReplyInput),
		FallbackAgents:     paDomainOptionalAgents(settings.FallbackAgents),
		FallbackSteps:      paDomainOptionalFallbackSteps(settings.FallbackSteps),
		ExpectedVersion:    settings.ExpectedVersion,
		Name:               settings.Name,
		Appearance:         paDomainAppearance(settings.Appearance),
		Instructions:       settings.Instructions,
		PermissionPolicy:   pa.PermissionPolicy(settings.PermissionPolicy),
		Mode:               settings.Mode,
		Computer:           computerEdit,
		Base:               paDomainEditBase(settings.Base),
		OverwriteConflicts: settings.OverwriteConflicts,
	})
	return h.editedBot(command.Key, computerEdit, bot, receipt, err)
}

func (h *projectAssistantHTTP) writeVisibility(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantVisibilityRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.VisibilityOperation)
	if err != nil {
		return nil, err
	}
	bot, receipt, err := h.options.Service.SetHidden(r.Context(), command, request.Hidden)
	return paHTTPBot(bot, receipt, err)
}

func (h *projectAssistantHTTP) writeDelete(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantDeleteRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.DeleteOperation)
	if err != nil {
		return nil, err
	}
	if err = h.options.Service.Delete(r.Context(), command); err != nil {
		return nil, err
	}
	// The Bot's pictures go with it; files it changed in the Project stay.
	if h.options.Attachments.Dir != "" {
		_ = h.options.Attachments.RemoveBot(command.Key)
	}
	return contract.ProjectAssistantRulesResponse{
		ContractVersion: pa.ContractVersion,
		Rules:           []contract.ProjectAssistantPermissionRule{},
	}, nil
}

func (h *projectAssistantHTTP) writeSend(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTPLimit[contract.ProjectAssistantSendRequest](w, r, capacity.MaximumBotSendBodyBytes)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.SendOperation)
	if err != nil {
		return nil, err
	}
	fence, err := paHTTPFence(command, request.Fence)
	if err != nil {
		return nil, err
	}
	ctx, s := r.Context(), h.options.Service
	if request.ResumeTurnID != "" {
		if request.Compact || request.CallStarted || command.ClientAttemptID != "" || request.Text != "" || request.QuoteMessageID != "" || len(request.Images) > 0 || len(request.UploadIds) > 0 || request.Handoff != nil {
			return nil, paHTTPFailure(pa.Invalid, "resume_turn_id")
		}
		return paHTTPReceipt(s.Send(ctx, command, pa.SendMessage{Fence: fence, ResumeTurnID: request.ResumeTurnID}))
	}
	if request.Compact {
		if request.CallStarted || command.ClientAttemptID != "" || request.Text != "" || request.QuoteMessageID != "" || len(request.Images) > 0 || len(request.UploadIds) > 0 || request.Handoff != nil {
			return nil, paHTTPFailure(pa.Invalid, "compact")
		}
		return paHTTPReceipt(s.CompactNow(ctx, command, fence))
	}
	if request.CallStarted {
		if command.ClientAttemptID != "" || request.Text != "" || request.QuoteMessageID != "" || len(request.Images) > 0 || len(request.UploadIds) > 0 || request.Handoff != nil {
			return nil, paHTTPFailure(pa.Invalid, "call_started")
		}
		return paHTTPReceipt(s.LeadCallStarted(ctx, command, fence))
	}
	attachments, err := h.storePictures(ctx, command.Key, request.Images)
	if err != nil {
		return nil, err
	}
	return paHTTPReceipt(s.Send(ctx, command, pa.SendMessage{
		Fence:          fence,
		Text:           request.Text,
		QuoteMessageID: request.QuoteMessageID,
		Attachments:    attachments,
		UploadIDs:      request.UploadIds,
		Handoff:        paDomainHandoffRef(request.Handoff),
	}))
}

func (h *projectAssistantHTTP) writeStop(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantStopRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.StopOperation)
	if err != nil {
		return nil, err
	}
	fence, err := paHTTPFence(command, request.Fence)
	if err != nil {
		return nil, err
	}
	return paHTTPReceipt(h.options.Service.Stop(r.Context(), app.StopRequest{
		Command:            command,
		Fence:              fence,
		TurnID:             request.TurnID,
		ReleaseUnconfirmed: request.ReleaseUnconfirmed,
	}))
}

func (h *projectAssistantHTTP) writeQueueEdit(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTPLimit[contract.ProjectAssistantQueueEditRequest](w, r, capacity.MaximumBotSendBodyBytes)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.QueueEditOperation)
	if err != nil {
		return nil, err
	}
	fence, err := paHTTPFence(command, request.Fence)
	if err != nil {
		return nil, err
	}
	return paHTTPReceipt(h.options.Service.EditQueue(r.Context(), app.QueueEditRequest{
		Command: command,
		Fence:   fence,
		TurnID:  request.TurnID,
		EditID:  request.EditID,
		Action:  request.Action,
		Text:    request.Text,
	}))
}

func (h *projectAssistantHTTP) writeSendNow(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantSendNowRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.SendNowOperation)
	if err != nil {
		return nil, err
	}
	fence, err := paHTTPFence(command, request.Fence)
	if err != nil {
		return nil, err
	}
	logSendNow("arrived", command.Key.BotID, request.TurnID, command.IdempotencyKey, 0, "", nil)
	started := time.Now()
	receipt, err := h.options.Service.SendNow(r.Context(), app.SendNowRequest{
		Command: command,
		Fence:   fence,
		TurnID:  request.TurnID,
	})
	logSendNow("returned", command.Key.BotID, request.TurnID, command.IdempotencyKey, time.Since(started).Milliseconds(), string(receipt.State), err)
	return paHTTPReceipt(receipt, err)
}

func (h *projectAssistantHTTP) writeAnswer(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantPermissionAnswerRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.AnswerOperation)
	if err != nil {
		return nil, err
	}
	fence, err := paHTTPFence(command, request.Fence)
	if err != nil {
		return nil, err
	}
	if request.OfferID != route.offer {
		return nil, paHTTPFailure(pa.ScopeDenied, "offer_id")
	}
	answer := pa.PermissionAnswer{Fence: fence, OfferID: request.OfferID, OptionID: request.OptionID, TurnID: request.TurnID, Text: request.Text}
	logDecisionAnswer("arrived", command.Key.BotID, request.OfferID, request.OptionID, command.IdempotencyKey, request.Text != "", 0, "", nil)
	started := time.Now()
	receipt, err := h.options.Service.Answer(r.Context(), command, answer)
	logDecisionAnswer("returned", command.Key.BotID, request.OfferID, request.OptionID, command.IdempotencyKey, request.Text != "", time.Since(started).Milliseconds(), string(receipt.State), err)
	return paHTTPReceipt(receipt, err)
}

func (h *projectAssistantHTTP) writeMarkRead(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantReadRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.ReadOperation)
	if err != nil {
		return nil, err
	}
	cursor := paDomainReadCursor(request.Cursor)
	if cursor.Key != command.Key {
		return nil, paHTTPFailure(pa.ScopeDenied, "read_key")
	}
	cursor, err = h.options.Service.MarkRead(r.Context(), command, cursor)
	return contract.ProjectAssistantReadResponse{ContractVersion: pa.ContractVersion, Cursor: paWireReadCursor(cursor)}, err
}

func (h *projectAssistantHTTP) writeObserve(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantObserveRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.ObserveOperation)
	if err != nil {
		return nil, err
	}
	if request.ReceiptID == "" || request.EventSeq < 0 {
		return nil, paHTTPFailure(pa.Invalid, "observation")
	}
	return paHTTPReceipt(h.options.Service.Observe(r.Context(), command, request.ReceiptID, request.EventSeq))
}

func (h *projectAssistantHTTP) writeRuleRemove(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantRuleRemoveRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.RuleRemoveOperation)
	if err != nil {
		return nil, err
	}
	if err = h.options.Service.RemoveRule(r.Context(), command, pa.PermissionRule{Behavior: request.Rule.Behavior, Rule: request.Rule.Rule}); err != nil {
		return nil, err
	}
	return contract.ProjectAssistantRulesResponse{
		ContractVersion: pa.ContractVersion,
		Rules:           []contract.ProjectAssistantPermissionRule{},
	}, nil
}

func (h *projectAssistantHTTP) writeForget(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantForgetRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.ForgetOperation)
	if err != nil {
		return nil, err
	}
	if request.Project.MachineID != command.Key.MachineID {
		return nil, paHTTPFailure(pa.ScopeDenied, "memory_project")
	}
	return paHTTPMemory(h.options.Service.Forget(r.Context(), app.ForgetRequest{
		Command:          command,
		Project:          paDomainProjectScope(request.Project),
		ExpectedRevision: request.ExpectedRevision,
		SourceIDs:        request.SourceIds,
	}))
}

func (h *projectAssistantHTTP) writeSaveMemory(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantMemoryWriteRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.MemorySaveOperation)
	if err != nil {
		return nil, err
	}
	if request.Entry.Key != request.Command.Key || request.Entry.Project.MachineID != command.Key.MachineID {
		return nil, paHTTPFailure(pa.ScopeDenied, "memory_entry")
	}
	return paHTTPMemory(h.options.Service.SaveMemory(r.Context(), app.MemoryWrite{
		Command:          command,
		ExpectedRevision: request.ExpectedRevision,
		Entry:            paDomainMemoryEntry(request.Entry),
	}))
}
