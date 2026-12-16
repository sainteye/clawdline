package projectassistants

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *botHTTP) sessionBotSender(ctx context.Context, id string) (session.Session, projects.Scope, bool) {
	var sender session.Session
	if id == "" || s.FreshReading == nil {
		return sender, projects.Scope{}, false
	}
	inv := s.FreshReading(ctx)
	for _, row := range inv.Sessions {
		if !row.IsAssistant() || row.ConversationID == "" || row.ConversationID != id && row.ID != id {
			continue
		}
		if sender.ID != "" || !daemonports.CurrentExecution(row, inv) || daemonports.ExecutionFingerprint(row) == "" {
			return session.Session{}, projects.Scope{}, false
		}
		sender = row
	}
	if sender.ID == "" || projects.IsMachineWorkspace(s.cfg.Dir, sender.CWD) {
		return session.Session{}, projects.Scope{}, false
	}
	scope, ok := projects.ResolveScope(sender.CWD)
	return sender, scope, ok
}

func (s *botHTTP) sessionBotMessages(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "Session-to-Bot messages need the orchestrator token.")
		return
	}
	var from, key string
	var body struct {
		From string `json:"from_session"`
		Bot  string `json:"to_bot"`
		Text string `json:"text"`
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		paWriteHTTPFailure(w, paHTTPFailure(pa.Invalid, "bot_message_query"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		for field, values := range query {
			if len(values) != 1 || field != "from_session" && field != "cursor" && field != "query" {
				paWriteHTTPFailure(w, paHTTPFailure(pa.Invalid, "bot_directory_query"))
				return
			}
		}
		from = query.Get("from_session")
	case http.MethodPost:
		key = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var extra any
		if len(query) != 0 || key == "" || decoder.Decode(&body) != nil || decoder.Decode(&extra) != io.EOF || strings.TrimSpace(body.Bot) == "" {
			paWriteHTTPFailure(w, paHTTPFailure(pa.Invalid, "bot_message"))
			return
		}
		from = body.From
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET to list Bots and POST to send a message.")
		return
	}
	sender, scope, ok := s.sessionBotSender(r.Context(), from)
	if !ok {
		httptransport.WriteAuthRefusal(w, http.StatusNotFound, "source_not_found", "No unique live assistant Session with a Project matches from_session.")
		return
	}
	// The machine token authorized this operation above. The Bots host uses
	// its background authority and never treats that token as a human grant.
	ctx := httptransport.WithoutRequestAccess(r.Context())
	host, err := s.charterHTTP().projectAssistantStartedHost(ctx)
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}
	identity, err := s.hostRuntime().Identity()
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}
	project := pa.ProjectScope{MachineID: identity.MachineID, Kind: pa.PlaceProject, CanonicalID: scope.Key}
	if scope.Kind == projects.ScopeRepository {
		project.Kind = pa.RepositoryProject
	}
	if r.Method == http.MethodGet {
		directory, err := host.SessionMessageDirectory(ctx, project, pa.BotDirectoryQuery{Cursor: query.Get("cursor"), Query: query.Get("query")})
		if err != nil {
			paWriteHTTPFailure(w, err)
			return
		}
		httptransport.WriteJSON(w, directory)
		return
	}
	label := sender.Label
	if s.Broker != nil && s.Broker.MessageSourceLabel != nil {
		if title := s.Broker.MessageSourceLabel(sender); title != "" {
			label = title
		}
	}
	if label == "" {
		label = sender.ID
	}
	receipt, err := host.SendSessionMessage(ctx, project, body.Bot, key, app.SessionMessage{
		ConversationID: sender.ConversationID, TerminalID: sender.ID, Assistant: string(sender.Assistant), Label: label, Text: body.Text,
	})
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}
	httptransport.WriteJSON(w, struct {
		BotID  string `json:"bot_id"`
		TurnID string `json:"turn_id"`
		Stage  string `json:"stage"`
	}{body.Bot, receipt.ResourceID, "accepted"})
}
