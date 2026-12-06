package http

import (
	"encoding/json"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"net/http"
	"sort"
	"strings"
	"time"
)

func paRoutineRoute(r *http.Request) (paHTTPRoute, bool) {
	rest, ok := strings.CutPrefix(routePath(r), "/v1/project-assistants/")
	if !ok {
		return paHTTPRoute{}, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[1] != "routines" {
		return paHTTPRoute{}, false
	}
	bot := decodeSegment(parts[0])
	if !paHTTPSafeBotID(bot) {
		return paHTTPRoute{}, false
	}
	out := paHTTPRoute{bot: bot}
	if len(parts) == 2 {
		if r.Method == "GET" {
			out.action = "routines"
		}
		if r.Method == "POST" {
			out.action = "routine-save"
		}
	}
	if len(parts) >= 3 {
		offer := decodeSegment(parts[2])
		if paHTTPSafeBotID(offer) {
			out.offer = offer
			if len(parts) == 3 && parts[2] == "preview" && r.Method == "GET" {
				out.action = "routine-preview"
			}
			if len(parts) == 4 && parts[3] == "hook" && r.Method == "POST" {
				out.action = "routine-hook"
			}
			if len(parts) == 3 && r.Method == "DELETE" {
				out.action = "routine-delete"
			}
			if len(parts) == 4 && parts[3] == "enabled" && r.Method == "POST" {
				out.action = "routine-enabled"
			}
			if len(parts) == 4 && parts[3] == "runs" {
				if r.Method == "GET" {
					out.action = "routine-runs"
				}
				if r.Method == "POST" {
					out.action = "routine-test"
				}
			}
		}
	}
	return out, out.action != ""
}

func paRoutineTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
func paRoutineTrigger(t pa.RoutineTrigger) contract.ProjectAssistantRoutineTrigger {
	out := contract.ProjectAssistantRoutineTrigger{Type: t.Type, Seconds: t.Seconds, At: t.At, Expression: t.Expression, TimeZone: t.TimeZone}
	if t.Type == "event" {
		out.Source, out.Event = t.Source, t.Event
	}
	keys := make([]string, 0, len(t.Filters))
	for key := range t.Filters {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		out.Filters = append(out.Filters, contract.ProjectAssistantRoutineEventFilter{Key: key, Value: t.Filters[key]})
	}
	return out
}

func (h *projectAssistantHTTP) previewRoutine(r *http.Request, route paHTTPRoute) (any, error) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, paHTTPFailure(pa.Invalid, "body")
	}
	q, err := paHTTPQuery(r, "machine_id", "project_id", "canonical_id", "kind", "conversation_id", "expression", "time_zone")
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	project := pa.ProjectScope{MachineID: key.MachineID, ProjectID: q.Get("project_id"), CanonicalID: q.Get("canonical_id"), Kind: pa.ProjectKind(q.Get("kind"))}
	if err = pa.ValidateScope(project); err != nil {
		return nil, err
	}
	trigger := pa.RoutineTrigger{Type: "cron", Expression: q.Get("expression"), TimeZone: q.Get("time_zone")}
	if len(trigger.Expression) > pa.MaxRoutinePreviewFieldBytes || len(trigger.TimeZone) > pa.MaxRoutinePreviewFieldBytes {
		return nil, paHTTPFailure(pa.Invalid, "routine_preview_input")
	}
	next, check, err := h.options.Service.PreviewRoutineSchedule(r.Context(), app.RoutineQuery{
		Key: key, Project: project, ConversationID: q.Get("conversation_id"), PageSize: 1,
	}, trigger)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(contract.ProjectAssistantRoutinePreviewResponse{ContractVersion: pa.ContractVersion, NextDue: paRoutineTime(next)})
	if err != nil {
		return nil, err
	}
	return paEncodedOutput{body: body, check: check}, nil
}

func (h *projectAssistantHTTP) readRoutines(r *http.Request, route paHTTPRoute) (any, error) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, paHTTPFailure(pa.Invalid, "body")
	}
	q, err := paHTTPQuery(r, "machine_id", "project_id", "canonical_id", "kind", "conversation_id", "cursor", "page_size")
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	size, err := paHTTPNumber(q, "page_size")
	if err != nil || size < 1 || size > pa.MaxPageRows {
		return nil, paHTTPFailure(pa.Invalid, "page_size")
	}
	project := pa.ProjectScope{MachineID: key.MachineID, ProjectID: q.Get("project_id"), CanonicalID: q.Get("canonical_id"), Kind: pa.ProjectKind(q.Get("kind"))}
	if err = pa.ValidateScope(project); err != nil {
		return nil, err
	}
	result, err := h.options.Service.RoutinePage(r.Context(), app.RoutineQuery{Key: key, Project: project, ConversationID: q.Get("conversation_id"), RoutineID: route.offer, Cursor: q.Get("cursor"), PageSize: int(size)})
	if err != nil {
		return nil, err
	}
	source, err := paWireSourceStatus(result.Source)
	if err != nil {
		return nil, err
	}
	out := contract.ProjectAssistantRoutineListResponse{ContractVersion: pa.ContractVersion, Source: source, Fence: paWireFence(result.Page.Fence), Definitions: []contract.ProjectAssistantRoutineDefinition{}, Runs: []contract.ProjectAssistantRoutineRun{}, NextCursor: result.Page.NextCursor}
	for _, d := range result.Page.Definitions {
		v := contract.ProjectAssistantRoutineDefinition{ID: d.ID, Key: paWireBotKey(d.Key), Project: paWireProjectScope(d.Project), ConversationID: d.ConversationID, Progress: d.Progress, Name: d.Name, Instruction: d.Instruction, TimeoutSeconds: d.TimeoutSeconds, Enabled: d.Enabled, Deleted: d.Deleted, FollowUp: d.FollowUp, FollowUpChain: int64(d.FollowUpChain), Title: d.Title, NextDue: paRoutineTime(d.NextDue), Version: d.Version, Triggers: []contract.ProjectAssistantRoutineTrigger{}, NextRuns: []string{}}
		for _, t := range d.ScheduleTriggers() {
			v.Triggers = append(v.Triggers, paRoutineTrigger(t))
		}
		for _, at := range d.NextRuns {
			v.NextRuns = append(v.NextRuns, paRoutineTime(at))
		}
		if len(d.Triggers) == 0 {
			v.NextRuns = append(v.NextRuns, paRoutineTime(d.NextDue))
		}
		out.Definitions = append(out.Definitions, v)
	}
	for _, item := range result.Page.Runs {
		run := item.Run
		v := contract.ProjectAssistantRoutineRun{ID: run.ID, RoutineID: run.RoutineID, Source: run.Source, State: contract.ProjectAssistantTurnState(run.State), TurnID: run.TurnID, CreatedAt: paRoutineTime(run.CreatedAt), Result: item.Result, DeliveryID: run.DeliveryID, RetryCount: int64(run.RetryCount), NotBefore: paRoutineTime(run.NotBefore)}
		if run.Coalesced != nil {
			v.CoalescedEvents = int64(run.Coalesced.Count)
		}
		if run.FinishedAt != nil {
			v.FinishedAt = paRoutineTime(*run.FinishedAt)
		}
		if item.Failure != nil {
			f := paWireFailure(*item.Failure)
			v.Failure = &f
		}
		out.Runs = append(out.Runs, v)
	}
	body, err := paPackRoutinePage(out, result.Page.Cursors)
	if err != nil {
		return nil, err
	}
	return paEncodedOutput{body: body, check: result.Revalidate}, nil
}

// Find the largest whole prefix that fits the actual encrypted-reply envelope.
// Every row carries its source-signed continuation; no cursor is synthesized.
func paPackRoutinePage(out contract.ProjectAssistantRoutineListResponse, cursors []string) ([]byte, error) {
	n := len(out.Definitions) + len(out.Runs)
	if n != len(cursors) {
		return nil, paHTTPFailure(pa.Invalid, "routine_cursors")
	}
	encode := func(count int) ([]byte, bool, error) {
		candidate := out
		if len(out.Definitions) > 0 {
			candidate.Definitions = out.Definitions[:count]
		} else {
			candidate.Runs = out.Runs[:count]
		}
		if count < n && count > 0 {
			candidate.NextCursor = cursors[count-1]
		}
		body, err := json.Marshal(candidate)
		if err != nil {
			return nil, false, err
		}
		size, err := cloudops.ProjectAssistantReadReplySize("read:"+strings.Repeat("<", 128), http.StatusOK, body)
		return body, len(body) <= cloudops.ReadPlaintextBytesLimit && size <= cloudops.ReadPlaintextBytesLimit, err
	}
	if body, fits, err := encode(n); err != nil {
		return nil, err
	} else if fits {
		return body, nil
	}
	low, high := 1, n-1
	var best []byte
	for low <= high {
		mid := low + (high-low)/2
		body, fits, err := encode(mid)
		if err != nil {
			return nil, err
		}
		if fits {
			best = body
			low = mid + 1
		} else {
			high = mid - 1
		}
	}
	if best == nil {
		return nil, paHTTPFailure(pa.CapacityFull, "routine_page_bytes")
	}
	return best, nil
}

func (h *projectAssistantHTTP) writeRoutine(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	if route.action == "routine-hook" {
		return h.routineHook(w, r, route)
	}
	var cmd contract.ProjectAssistantCommand
	var fence contract.ProjectAssistantFence
	var revision int64
	var id string
	q := app.RoutineRequest{}
	switch route.action {
	case "routine-save":
		v, err := paDecodeHTTP[contract.ProjectAssistantRoutineSaveRequest](w, r)
		if err != nil {
			return nil, err
		}
		cmd, fence, revision, id = v.Command, v.Fence, v.ExpectedRevision, v.ID
		q.Action = "save"
		q.Name = v.Name
		q.Instruction = v.Instruction
		q.TimeoutSeconds = v.TimeoutSeconds
		q.Enabled = &v.Enabled
		q.Triggers = []pa.RoutineTrigger{}
		if len(v.Triggers) < 1 || len(v.Triggers) > pa.MaxRoutineTriggers {
			return nil, paHTTPFailure(pa.Invalid, "routine_triggers")
		}
		for _, t := range v.Triggers {
			trigger := pa.RoutineTrigger{Type: t.Type, Seconds: t.Seconds, At: t.At, Expression: t.Expression, TimeZone: t.TimeZone}
			trigger.Source = t.Source
			trigger.Event = t.Event
			if t.Filters != nil {
				if len(t.Filters) > pa.MaxRoutineEventFilters {
					return nil, paHTTPFailure(pa.Invalid, "routine_event_filters")
				}
				trigger.Filters = map[string]string{}
				for _, filter := range t.Filters {
					if _, exists := trigger.Filters[filter.Key]; exists {
						return nil, paHTTPFailure(pa.Invalid, "routine_event_filter_key")
					}
					trigger.Filters[filter.Key] = filter.Value
				}
			}
			q.Triggers = append(q.Triggers, trigger)
		}
	case "routine-enabled":
		v, err := paDecodeHTTP[contract.ProjectAssistantRoutineEnabledRequest](w, r)
		if err != nil {
			return nil, err
		}
		cmd, fence, revision, id = v.Command, v.Fence, v.ExpectedRevision, v.ID
		q.Action = "enable"
		q.Enabled = &v.Enabled
	case "routine-delete", "routine-test":
		v, err := paDecodeHTTP[contract.ProjectAssistantRoutineActionRequest](w, r)
		if err != nil {
			return nil, err
		}
		cmd, fence, revision, id = v.Command, v.Fence, v.ExpectedRevision, v.ID
		if route.action == "routine-delete" {
			q.Action = "delete"
		} else {
			q.Action = "test"
		}
	default:
		return nil, paHTTPFailure(pa.Invalid, "routine_action")
	}
	if route.offer != "" && id != route.offer {
		return nil, paHTTPFailure(pa.ScopeDenied, "routine_id")
	}
	c, err := h.command(r, route, cmd, pa.EditOperation)
	if err != nil {
		return nil, err
	}
	f, err := paHTTPFence(c, fence)
	if err != nil {
		return nil, err
	}
	q.ID = id
	check, err := h.options.Service.HumanRoutinePublication(r.Context(), c.Key)
	if err != nil {
		return nil, err
	}
	receipt, err := h.options.Service.HumanRoutine(r.Context(), app.HumanRoutineCommand{Command: c, Fence: f, ExpectedRevision: revision, Request: q})
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(contract.ProjectAssistantReceiptResponse{ContractVersion: pa.ContractVersion, Receipt: paWireReceipt(receipt)})
	if err != nil {
		return nil, err
	}
	return paEncodedOutput{body: body, check: check}, nil
}
