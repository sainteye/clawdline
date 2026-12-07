package projectassistants

import (
	"net/http"
	"net/url"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (h *projectAssistantHTTP) read(r *http.Request, route paHTTPRoute) (any, error) {
	if strings.HasPrefix(route.action, "server-") || strings.HasPrefix(route.action, "command-") {
		return h.serverOrCommandRead(r, route)
	}
	switch route.action {
	case "memory-view", "configuration":
		return h.readMemorySettings(r, route)
	case "routine-preview":
		return h.previewRoutine(r, route)
	case "routines", "routine-runs":
		return h.readRoutines(r, route)
	case "input":
		return h.readInput(r, route)
	case "output":
		return h.readOutput(r, route)
	case "output-raw":
		return h.readOutputRaw(r, route)
	case "output-thumb":
		return h.readOutputThumb(r, route)
	case "artifact-view":
		return h.readArtifactView(r, route)
	case "artifact-asset":
		return h.readArtifactAsset(r, route)
	case "view", "view-follow":
		return h.readView(r, route)
	case "attachment":
		return h.readAttachment(r, route)
	}
	return h.readStandard(r, route)
}

func (h *projectAssistantHTTP) readAttachment(r *http.Request, route paHTTPRoute) (any, error) {
	q, err := paHTTPQuery(r, "machine_id")
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	if err = h.options.Service.AuthorizeAttachmentRead(r.Context(), key, route.offer); err != nil {
		return nil, err
	}
	data, mediaType, err := h.options.Attachments.ReadByID(key, route.offer)
	if err != nil {
		return nil, err
	}
	return paAttachmentBytes{mediaType: mediaType, data: data}, nil
}

func paReadQueryFields(action string) []string {
	fields := []string{"machine_id"}
	switch action {
	case "list":
		return append(fields, "query", "cursor", "page_size")
	case "history":
		return append(fields, "conversation_id", "before_seq", "page_size")
	case "events":
		return append(fields, "after_seq", "page_size")
	case "send-receipt":
		return append(fields, "conversation_id", "idempotency_key")
	default:
		return fields
	}
}

func paReadPageSize(q url.Values, action string) (int64, error) {
	if !q.Has("page_size") {
		return 0, nil
	}
	size, err := paHTTPNumber(q, "page_size")
	if err != nil {
		return 0, err
	}
	bound := int64(pa.MaxPageRows)
	if action == "events" {
		bound = pa.MaxEventPageRows
	}
	if size < 1 || size > bound {
		return 0, paHTTPFailure(pa.Invalid, "page_size")
	}
	return size, nil
}

func (h *projectAssistantHTTP) readStandard(r *http.Request, route paHTTPRoute) (any, error) {
	q, err := paHTTPQuery(r, paReadQueryFields(route.action)...)
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	size, err := paReadPageSize(q, route.action)
	if err != nil {
		return nil, err
	}
	switch route.action {
	case "list":
		page, err := h.options.Service.List(r.Context(), pa.ListBots{MachineID: key.MachineID, Query: q.Get("query"), Cursor: q.Get("cursor"), PageSize: int(size)})
		if err != nil {
			return nil, err
		}
		return h.wireListResponse(page)
	case "get":
		return h.readGet(r, key)
	case "history":
		return h.readHistory(r, key, q, size)
	case "events":
		return h.readEvents(r, key, q, size)
	case "rules":
		return h.readRules(r, key)
	case "send-receipt":
		return paHTTPReceipt(h.options.Service.SendReceipt(r.Context(), key, q.Get("conversation_id"), q.Get("idempotency_key")))
	case "export":
		snapshot, err := h.options.Service.Export(r.Context(), key)
		if err != nil {
			return nil, err
		}
		return paWireExport(snapshot)
	}
	return nil, paHTTPFailure(pa.Invalid, "route")
}

func (h *projectAssistantHTTP) readGet(r *http.Request, key pa.BotKey) (any, error) {
	bot, conversation, source, err := h.options.Service.Get(r.Context(), key)
	if err != nil {
		return nil, err
	}
	wireBot, err := paWireBot(bot)
	if err != nil {
		return nil, err
	}
	wireSource, err := paWireSourceStatus(source)
	return contract.ProjectAssistantGetResponse{
		ContractVersion: pa.ContractVersion,
		Bot:             wireBot,
		Conversation:    paWireConversation(conversation),
		Source:          wireSource,
	}, err
}

func (h *projectAssistantHTTP) readHistory(r *http.Request, key pa.BotKey, q url.Values, size int64) (any, error) {
	before, err := paHTTPNumber(q, "before_seq")
	if err != nil {
		return nil, err
	}
	_, conversation, _, err := h.options.Service.Get(r.Context(), key)
	if err != nil {
		return nil, err
	}
	if q.Get("conversation_id") == "" || q.Get("conversation_id") != conversation.ID {
		return nil, paHTTPFailure(pa.ScopeDenied, "conversation_id")
	}
	page, err := h.options.Service.History(r.Context(), app.HistoryQuery{Key: key, ConversationID: conversation.ID, BeforeSeq: before, PageSize: int(size)})
	if err != nil {
		return nil, err
	}
	response := contract.ProjectAssistantHistoryResponse{
		ContractVersion: pa.ContractVersion,
		Conversation:    paWireConversation(conversation),
		Items:           make([]contract.ProjectAssistantMessage, len(page.Items)),
		NextBeforeSeq:   page.NextBeforeSeq,
		HasMore:         page.HasMore,
	}
	for i, item := range page.Items {
		response.Items[i], err = paWireMessage(item)
		if err != nil {
			return nil, err
		}
	}
	return response, nil
}

func (h *projectAssistantHTTP) readEvents(r *http.Request, key pa.BotKey, q url.Values, size int64) (any, error) {
	after, err := paHTTPNumber(q, "after_seq")
	if err != nil {
		return nil, err
	}
	page, err := h.options.Service.Events(r.Context(), pa.EventQuery{Key: key, AfterSeq: after, PageSize: int(size)})
	if err != nil {
		return nil, err
	}
	response := contract.ProjectAssistantEventsResponse{
		ContractVersion: pa.ContractVersion,
		Items:           make([]contract.ProjectAssistantEvent, len(page.Items)),
		NextSeq:         page.NextSeq,
		HasMore:         page.HasMore,
	}
	for i, item := range page.Items {
		response.Items[i], err = paWireEvent(item)
		if err != nil {
			return nil, err
		}
	}
	return response, nil
}

func (h *projectAssistantHTTP) readRules(r *http.Request, key pa.BotKey) (any, error) {
	rules, err := h.options.Service.Rules(r.Context(), key)
	if err != nil {
		return nil, err
	}
	response := contract.ProjectAssistantRulesResponse{
		ContractVersion: pa.ContractVersion,
		Rules:           make([]contract.ProjectAssistantPermissionRule, len(rules)),
	}
	for i, rule := range rules {
		response.Rules[i] = contract.ProjectAssistantPermissionRule{Behavior: rule.Behavior, Rule: rule.Rule}
	}
	return response, nil
}
