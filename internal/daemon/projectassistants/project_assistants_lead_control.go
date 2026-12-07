package projectassistants

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

// The Lead uses the console's Bot operations through an in-process handler.
// Only these operations are exposed, even if other daemon routes are added.
var leadBotWrites = map[string]pa.Operation{
	"create": pa.CreateOperation, "edit": pa.EditOperation, "team-settings": pa.EditOperation,
	"visibility": pa.VisibilityOperation, "delete": pa.DeleteOperation, "stop": pa.StopOperation,
	"send": pa.SendOperation, "queue-edit": pa.QueueEditOperation, "send-now": pa.SendNowOperation, "react": pa.ReactOperation,
	"memory": pa.MemorySaveOperation, "forget": pa.ForgetOperation, "rule-remove": pa.RuleRemoveOperation,
	"handoff-card": pa.EditOperation, "rename-artifact": pa.RenameArtifactOperation, "network-settings": pa.NetworkSettingsOperation,
	"routine-save": pa.EditOperation, "routine-delete": pa.EditOperation, "routine-enabled": pa.EditOperation, "routine-test": pa.EditOperation,
	"group-create": pa.CreateOperation, "group-edit": pa.EditOperation, "group-delete": pa.DeleteOperation, "group-stop": pa.StopOperation, "group-react": pa.ReactOperation,
	"server-start": "", "server-restart": "", "server-stop": "", "server-remove": "",
}

func leadBotReadable(action string) bool {
	switch action {
	case "list", "get", "view", "view-follow", "history", "events", "send-receipt", "rules", "memory-view", "configuration", "extensions", "login-profiles", "network-settings", "handoff-card",
		"routines", "routine-runs", "routine-preview", "server-list", "server-logs", "command-list", "command-output", "groups", "group-history", "team-plans":
		return true
	default:
		return false
	}
}

func (s *hostRuntime) manageBots(ctx context.Context, service *app.Service, lead pa.BotKey, q app.LeadBotRequest) (json.RawMessage, error) {
	const base = "/v1/project-assistants"
	if (q.Path != "" && !strings.HasPrefix(q.Path, "/")) || strings.ContainsAny(q.Path, "%?#\\") {
		return nil, paHTTPFailure(pa.Invalid, "bot_control_path")
	}
	for _, segment := range strings.Split(strings.TrimPrefix(q.Path, "/"), "/") {
		if q.Path != "" && !paHTTPSafeBotID(segment) {
			return nil, paHTTPFailure(pa.Invalid, "bot_control_path")
		}
	}
	query := url.Values{}
	for k, v := range q.Query {
		query.Set(k, v)
	}
	u := &url.URL{Path: base + q.Path, RawQuery: query.Encode()}
	r := &http.Request{Method: q.Method, URL: u, Header: make(http.Header), Body: http.NoBody}
	r = r.WithContext(ctx)
	route, ok := paGroupRoute(r)
	if !ok {
		var err error
		route, err = paRoute(r)
		if err != nil {
			return nil, err
		}
	}
	if q.Method == http.MethodGet {
		if !leadBotReadable(route.action) || len(q.Body) != 0 || q.IdempotencyKey != "" {
			return nil, paHTTPFailure(pa.ScopeDenied, "bot_control_read")
		}
		if query.Has("machine_id") && query.Get("machine_id") != lead.MachineID {
			return nil, paHTTPFailure(pa.ScopeDenied, "machine_id")
		}
		query.Set("machine_id", lead.MachineID)
		if err := leadBotReadDefaults(ctx, service, pa.BotKey{MachineID: lead.MachineID, BotID: route.bot}, route.action, query); err != nil {
			return nil, err
		}
		u.RawQuery = query.Encode()
		if route.action == "list" {
			return s.leadRoster(ctx, service, lead, r)
		}
	} else {
		op, ok := leadBotWrites[route.action]
		if !ok {
			return nil, paHTTPFailure(pa.ScopeDenied, "bot_control_write")
		}
		if route.bot == lead.BotID && (route.action == "stop" || route.action == "delete" || route.action == "send-now" || route.action == "send") {
			return nil, paHTTPFailure(pa.ScopeDenied, "active_lead_turn")
		}
		if len(q.Query) != 0 || strings.TrimSpace(q.IdempotencyKey) == "" {
			return nil, paHTTPFailure(pa.Invalid, "idempotency_key")
		}
		body, key, err := s.leadBotWriteBody(ctx, service, lead, route, op, q)
		if err != nil {
			return nil, err
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", key)
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
	}
	attachments := s.projectAssistantAttachments()
	handler := newProjectAssistantGroupsHTTP(projectAssistantHTTPOptions{
		Service: service, MachineID: lead.MachineID, Attachments: attachments, ProjectLabels: s.botHTTP().registeredProjectLabels,
		Status: func(ctx context.Context) (pa.SourceStatus, error) {
			// Reads recheck the live role before publishing data. A write can
			// itself transfer the role, so its receipt uses the source check.
			if q.Method == http.MethodGet {
				if err := service.AuthorizeRead(ctx, lead); err != nil {
					return pa.SourceStatus{}, err
				}
			}
			return s.projectAssistantSource(ctx, lead, false)
		},
	})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, r)
	if response.Code >= http.StatusBadRequest {
		var result contract.ProjectAssistantErrorResponse
		if json.Unmarshal(response.Body.Bytes(), &result) == nil && result.Error.Code != "" {
			return nil, &pa.Failure{Code: pa.ErrorCode(result.Error.Code), Field: result.Error.Field, RetryAfterSeconds: result.Error.RetryAfterSeconds}
		}
		return nil, paHTTPFailure(pa.OutcomeUnknown, "bot_control_response")
	}
	return json.RawMessage(response.Body.Bytes()), nil
}

const leadRosterPerspective = "lead_bot"

type leadRosterItem struct {
	contract.ProjectAssistantBotSummary
	UnreadPerspective string                               `json:"unread_perspective"`
	UserUnreadCount   *int64                               `json:"user_unread_count,omitempty"`
	UserHasActivity   *bool                                `json:"user_has_activity,omitempty"`
	UserReadCursor    *contract.ProjectAssistantReadCursor `json:"user_read_cursor,omitempty"`
}

type leadRosterResponse struct {
	ContractVersion   string                                  `json:"contract_version"`
	UnreadPerspective string                                  `json:"unread_perspective"`
	CallerReaderID    string                                  `json:"caller_reader_id"`
	UserReaderID      string                                  `json:"user_reader_id,omitempty"`
	Items             []leadRosterItem                        `json:"items"`
	NextCursor        string                                  `json:"next_cursor"`
	Sources           []contract.ProjectAssistantSourceStatus `json:"sources"`
}

func (s *hostRuntime) leadRoster(ctx context.Context, service *app.Service, lead pa.BotKey, r *http.Request) (json.RawMessage, error) {
	q, err := paHTTPQuery(r, paReadQueryFields("list")...)
	if err != nil {
		return nil, err
	}
	size, err := paReadPageSize(q, "list")
	if err != nil {
		return nil, err
	}
	page, userSummaries, userReaderID, err := service.ListWithCallerPerspective(ctx, pa.ListBots{
		MachineID: lead.MachineID,
		Query:     q.Get("query"),
		Cursor:    q.Get("cursor"),
		PageSize:  int(size),
	})
	if err != nil {
		return nil, err
	}
	helper := &projectAssistantHTTP{options: projectAssistantHTTPOptions{ProjectLabels: s.botHTTP().registeredProjectLabels}}
	base, err := helper.wireListResponse(page)
	if err != nil {
		return nil, err
	}
	// Recheck the live Lead role and source status after assembling the page,
	// matching the publication gate used by other manage_bots reads.
	if err := service.AuthorizeRead(ctx, lead); err != nil {
		return nil, err
	}
	if _, err := s.projectAssistantSource(ctx, lead, false); err != nil {
		return nil, err
	}
	out := leadRosterResponse{
		ContractVersion:   base.ContractVersion,
		UnreadPerspective: leadRosterPerspective,
		CallerReaderID:    "lead-bot:" + lead.BotID,
		UserReaderID:      userReaderID,
		Items:             make([]leadRosterItem, len(base.Items)),
		NextCursor:        base.NextCursor,
		Sources:           base.Sources,
	}
	for i, item := range base.Items {
		row := leadRosterItem{
			ProjectAssistantBotSummary: item,
			UnreadPerspective:          leadRosterPerspective,
		}
		if userReaderID != "" && i < len(userSummaries) {
			unread := userSummaries[i].UnreadCount
			hasActivity := userSummaries[i].HasActivity
			cursor := paWireReadCursor(userSummaries[i].ReadCursor)
			row.UserUnreadCount = &unread
			row.UserHasActivity = &hasActivity
			row.UserReadCursor = &cursor
		}
		out.Items[i] = row
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(encoded), nil
}

func leadBotReadDefaults(ctx context.Context, service *app.Service, target pa.BotKey, action string, query url.Values) error {
	var defaults map[string]string
	switch action {
	case "list":
		defaults = map[string]string{"query": "", "cursor": "", "page_size": strconv.Itoa(pa.MaxPageRows)}
	case "memory-view":
		defaults = map[string]string{"source_epoch": "", "layer": "", "entry_id": "", "revision": ""}
		if !query.Has("conversation_id") {
			_, conversation, _, err := service.Get(ctx, target)
			if err != nil {
				return err
			}
			defaults["conversation_id"] = conversation.ID
		}
	case "routines", "routine-runs", "routine-preview":
		defaults = map[string]string{}
		if action != "routine-preview" {
			defaults["cursor"], defaults["page_size"] = "", strconv.Itoa(pa.MaxPageRows)
		}
		if !query.Has("project_id") || !query.Has("canonical_id") || !query.Has("kind") || !query.Has("conversation_id") {
			bot, conversation, _, err := service.Get(ctx, target)
			if err != nil {
				return err
			}
			defaults["project_id"], defaults["canonical_id"] = bot.Project.ProjectID, bot.Project.CanonicalID
			defaults["kind"], defaults["conversation_id"] = string(bot.Project.Kind), conversation.ID
		}
	}
	for key, value := range defaults {
		if !query.Has(key) {
			query.Set(key, value)
		}
	}
	return nil
}

func leadBotMemoryTarget(ctx context.Context, service *app.Service, target pa.BotKey, action string, body map[string]json.RawMessage) error {
	bot, _, _, err := service.Get(ctx, target)
	if err != nil {
		return err
	}
	project, _ := json.Marshal(paWireProjectScope(bot.Project))
	if action == "forget" {
		if _, exists := body["project"]; !exists {
			body["project"] = project
		}
		return nil
	}
	var entry map[string]json.RawMessage
	if json.Unmarshal(body["entry"], &entry) != nil || entry == nil {
		return paHTTPFailure(pa.Invalid, "memory_entry")
	}
	leadBotBodyDefaults(entry, map[string]any{"key": pahttp.WireBotKey(target), "project": paWireProjectScope(bot.Project),
		"forgotten": false, "revision": 0, "sources": []contract.ProjectAssistantMemorySource{}})
	body["entry"], err = json.Marshal(entry)
	return err
}

func leadBotBodyDefaults(body map[string]json.RawMessage, defaults map[string]any) {
	for field, value := range defaults {
		if _, exists := body[field]; !exists {
			body[field], _ = json.Marshal(value)
		}
	}
}

func leadBotWriteDefaults(body map[string]json.RawMessage, action string) error {
	switch action {
	case "send":
		var compact bool
		if json.Unmarshal(body["compact"], &compact) != nil || !compact {
			return paHTTPFailure(pa.ScopeDenied, "bot_control_write")
		}
		leadBotBodyDefaults(body, map[string]any{"text": "", "quote_message_id": ""})
	case "routine-save":
		var triggers []map[string]json.RawMessage
		if err := json.Unmarshal(body["triggers"], &triggers); err != nil {
			return paHTTPFailure(pa.Invalid, "routine_triggers")
		}
		for _, trigger := range triggers {
			if trigger == nil {
				return paHTTPFailure(pa.Invalid, "routine_triggers")
			}
			leadBotBodyDefaults(trigger, map[string]any{"at": 0, "seconds": 0, "expression": "", "timeZone": ""})
		}
		encoded, err := json.Marshal(triggers)
		if err != nil {
			return err
		}
		body["triggers"] = encoded
	}
	return nil
}

func (s *hostRuntime) leadBotWriteBody(ctx context.Context, service *app.Service, lead pa.BotKey, route paHTTPRoute, op pa.Operation, q app.LeadBotRequest) ([]byte, string, error) {
	body := map[string]json.RawMessage{}
	if len(q.Body) != 0 && (json.Unmarshal(q.Body, &body) != nil || body == nil) {
		return nil, "", paHTTPFailure(pa.Invalid, "body")
	}
	if _, exists := body["command"]; exists {
		return nil, "", paHTTPFailure(pa.Invalid, "command")
	}
	if err := leadBotWriteDefaults(body, route.action); err != nil {
		return nil, "", err
	}
	digest := sha256.Sum256([]byte(lead.BotID + "\x00" + q.IdempotencyKey))
	key := "lead-" + hex.EncodeToString(digest[:])
	bot := route.bot
	if bot == "" {
		bot = key
	}
	target := pa.BotKey{MachineID: lead.MachineID, BotID: bot}
	if route.action == "memory" || route.action == "forget" {
		if err := leadBotMemoryTarget(ctx, service, target, route.action, body); err != nil {
			return nil, "", err
		}
	}
	if op == "" {
		// Named dev-server actions have a dedicated control request.
		body["key"], _ = json.Marshal(pahttp.WireBotKey(target))
		body["id"], _ = json.Marshal(route.offer)
		body["idempotency_key"], _ = json.Marshal(key)
	} else {
		body["command"], _ = json.Marshal(paWireCommand(pa.Command{Key: target, Operation: op, IdempotencyKey: key}))
	}
	if route.action == "create" || route.action == "group-create" {
		var settings map[string]json.RawMessage
		if json.Unmarshal(body["settings"], &settings) != nil || settings == nil {
			return nil, "", paHTTPFailure(pa.Invalid, "settings")
		}
		selection := map[string]json.RawMessage{}
		if raw := body["folder"]; raw != nil {
			var folder string
			if settings["target"] != nil || json.Unmarshal(raw, &folder) != nil || strings.TrimSpace(folder) == "" {
				return nil, "", paHTTPFailure(pa.Invalid, "folder")
			}
			resolved, err := (projectAssistantProjects{s.runtimeState}).ResolveTeamFolder(ctx, lead.MachineID, folder)
			if err != nil {
				return nil, "", err
			}
			selection["project_id"], _ = json.Marshal(resolved.Scope.ProjectID)
			delete(body, "folder")
		} else if raw := settings["target"]; raw != nil && (json.Unmarshal(raw, &selection) != nil || selection == nil) {
			return nil, "", paHTTPFailure(pa.Invalid, "settings_target")
		}
		if selection["project_id"] == nil {
			selection["project_id"] = json.RawMessage(`""`)
		}
		if selection["machine_id"] == nil {
			selection["machine_id"], _ = json.Marshal(lead.MachineID)
		}
		settings["target"], _ = json.Marshal(selection)
		body["settings"], _ = json.Marshal(settings)
	}
	if route.action == "edit" || route.action == "team-settings" {
		settings := map[string]json.RawMessage{}
		if json.Unmarshal(body["settings"], &settings) != nil || settings == nil || settings["expected_version"] == nil {
			return nil, "", paHTTPFailure(pa.Invalid, "settings_expected_version")
		}
		if bot == lead.BotID && settings["roster"] != nil {
			var roster contract.ProjectAssistantRosterEdit
			if json.Unmarshal(settings["roster"], &roster) == nil && roster.FreshContext {
				return nil, "", paHTTPFailure(pa.ScopeDenied, "active_lead_turn")
			}
		}
		current, _, _, err := service.Get(ctx, target)
		if err != nil {
			return nil, "", err
		}
		for field, value := range map[string]any{"name": current.Name, "instructions": current.Instructions.Text, "appearance": pahttp.WireAppearance(current.Appearance)} {
			if _, exists := settings[field]; !exists {
				settings[field], _ = json.Marshal(value)
			}
		}
		if settings["mode"] != nil && settings["permission_policy"] == nil {
			settings["permission_policy"], _ = json.Marshal(current.PermissionPolicy)
		}
		if settings["permission_policy"] != nil && settings["mode"] == nil && settings["agent"] == nil && current.Mode != "" {
			settings["mode"], _ = json.Marshal(current.Mode)
		}
		body["settings"], _ = json.Marshal(settings)
	}
	encoded, err := json.Marshal(body)
	return encoded, key, err
}
