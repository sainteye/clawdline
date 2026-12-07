package projectassistants

import (
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Message search reads what the person and this machine's listed Bots wrote.
// Like the tower floors it stands outside /v1/project-assistants/ so that no
// Bot ID is taken, and it answers only for this machine under the reader's
// machine authority, checked again before the answer is published.
func (s *botHTTP) projectAssistantMessageSearchRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	answer, err := s.projectAssistantMessageSearch(r)
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}
	httptransport.WriteJSON(w, answer)
}

func (s *botHTTP) projectAssistantMessageSearch(r *http.Request) (contract.ProjectAssistantMessageSearchResponse, error) {
	var none contract.ProjectAssistantMessageSearchResponse
	if httptransport.RoutePath(r) != "/v1/project-assistant-message-search" {
		return none, paHTTPFailure(pa.Invalid, "route")
	}
	if r.Method != http.MethodGet {
		return none, paHTTPFailure(pa.Invalid, "method")
	}
	fields := []string{"machine_id", "query"}
	if r.URL.Query().Has("bot_id") {
		fields = append(fields, "bot_id")
	}
	query, err := paHTTPQuery(r, fields...)
	if err != nil {
		return none, err
	}
	bot := query.Get("bot_id")
	if query.Has("bot_id") && !paHTTPSafeBotID(bot) {
		return none, paHTTPFailure(pa.Invalid, "bot_id")
	}
	machine := query.Get("machine_id")
	before, err := s.projectAssistantMachineAuthority(r.Context(), machine, false)
	if err != nil {
		return none, err
	}
	store := projectassistantstore.New(s.store.ProjectAssistantDatabase()).WithReader(s.store.ProjectAssistantReader())
	result, err := store.SearchMessages(r.Context(), pa.MessageSearchQuery{MachineID: machine, BotID: bot, Query: query.Get("query")})
	if err != nil {
		return none, err
	}
	now, err := s.projectAssistantMachineAuthority(r.Context(), machine, false)
	if err == nil {
		err = sameMachineAuthority(before, now)
	}
	if err != nil {
		return none, err
	}
	return paWireMessageSearch(machine, result), nil
}

func paWireMessageSearch(machine string, result pa.MessageSearchResult) contract.ProjectAssistantMessageSearchResponse {
	out := contract.ProjectAssistantMessageSearchResponse{ContractVersion: pa.ContractVersion, MachineID: machine,
		Terms: append([]string{}, result.Terms...), Bots: make([]contract.ProjectAssistantMessageSearchBot, 0, len(result.Bots)), Truncated: result.Truncated}
	for _, b := range result.Bots {
		group := contract.ProjectAssistantMessageSearchBot{Key: contract.ProjectAssistantBotKey{MachineID: b.Key.MachineID, BotID: b.Key.BotID},
			Count: int64(b.Count), Hits: make([]contract.ProjectAssistantMessageSearchHit, 0, len(b.Hits))}
		for _, h := range b.Hits {
			group.Hits = append(group.Hits, contract.ProjectAssistantMessageSearchHit{MessageID: h.MessageID, MessageSeq: h.Seq,
				Kind: contract.ProjectAssistantMessageKind(h.Kind), At: h.At.UTC().Format(time.RFC3339Nano), Snippet: h.Snippet})
		}
		out.Bots = append(out.Bots, group)
	}
	return out
}
