package squadhttp

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/squadstore"

	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const maxSquadEventBodyBytes = 4 << 10

type squadSessionBindingWire struct {
	SessionID      string `json:"session_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	State          string `json:"state"`
	SnapshotID     string `json:"snapshot_id,omitempty"`
	DefinitionID   string `json:"definition_id,omitempty"`
	ScopeID        string `json:"scope_id,omitempty"`
}

// squadSessionBindings joins current terminal and provider identities with
// the persisted launch binding. An unsnapshotted legacy session is explicit;
// the caller never has to guess a Project from cwd or a persona from argv.
func (s *Service) squadSessionBindings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Session bindings are read with GET.")
		return
	}
	reading := s.reading(r.Context())
	bindings := make([]squadSessionBindingWire, 0, len(reading.Sessions))
	for _, item := range reading.Sessions {
		if !item.IsAssistant() {
			continue
		}
		row := squadSessionBindingWire{SessionID: item.ID, ConversationID: item.ConversationID}
		if item.ConversationID == "" {
			row.State = "identity_unavailable"
		} else {
			binding, found, err := squadstore.NewLaunch(s.core().Store.DB()).SquadBindingForSession(r.Context(), item.ID, item.ConversationID)
			if err != nil {
				httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "Session bindings could not be read.")
				return
			}
			if !found {
				row.State = "legacy_unsnapshotted"
			} else {
				row.State = "bound"
				row.SnapshotID, row.DefinitionID, row.ScopeID = binding.SnapshotID, binding.DefinitionID, binding.ScopeID
			}
		}
		bindings = append(bindings, row)
	}
	httptransport.WriteJSON(w, struct {
		Bindings []squadSessionBindingWire `json:"bindings"`
	}{Bindings: bindings})
}

func (s *Service) squadEventHead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "The event head is read with GET.")
		return
	}
	head, err := squadstore.New(s.core().Store.DB()).SquadEventHead(r.Context())
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The event head could not be read.")
		return
	}
	httptransport.WriteJSON(w, map[string]int64{"seq": head})
}

func (s *Service) squadEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Skill events are read with GET.")
		return
	}
	after := int64(0)
	if raw := r.URL.Query().Get("after"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_cursor", "The event cursor must be a nonnegative sequence.")
			return
		}
		after = parsed
	}
	pageRows := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > squadstore.MaxSquadEventPageRows {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_page_size", "The event page size is outside the supported range.")
			return
		}
		pageRows = parsed
	}
	conversations, ok := squadEventConversations(r.URL.Query()["conversation"])
	if !ok {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Name at most "+strconv.Itoa(squadstore.MaxSquadEventConversations)+" conversations, each non-empty and printable.")
		return
	}
	events, more, err := squadstore.New(s.core().Store.DB()).SquadEventsAfterFor(r.Context(), conversations, after, pageRows)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "Skill events could not be read.")
		return
	}
	if events == nil {
		events = []squadstore.SquadSkillReceipt{}
	}
	next := after
	if len(events) > 0 {
		next = events[len(events)-1].Seq
	}
	httptransport.WriteJSON(w, struct {
		Events    []squadstore.SquadSkillReceipt `json:"events"`
		NextAfter int64                          `json:"next_after"`
		HasMore   bool                           `json:"has_more"`
	}{Events: events, NextAfter: next, HasMore: more})
}

// squadEventConversations is the `conversation` filter: the parameter may
// repeat and each value may be a comma-separated list. No value is no filter.
// Duplicates count once; more than the bound, an empty entry between commas,
// or an over-long or unprintable ID refuses the whole read.
func squadEventConversations(values []string) ([]string, bool) {
	return squadConversationList(values, squadstore.MaxSquadEventConversations)
}

// squadConversationList reads a repeatable, comma-separated list of
// conversation IDs under the event filter's rules, at most limit of them.
func squadConversationList(values []string, limit int) ([]string, bool) {
	var out []string
	seen := map[string]bool{}
	for _, value := range values {
		for _, id := range strings.Split(value, ",") {
			if id == "" || len(id) > squadstore.MaxSquadEventIDBytes || !printableID(id) {
				return nil, false
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
			if len(out) > limit {
				return nil, false
			}
		}
	}
	return out, true
}

func printableID(id string) bool {
	if !utf8.ValidString(id) {
		return false
	}
	for _, c := range id {
		if !unicode.IsPrint(c) || unicode.IsSpace(c) {
			return false
		}
	}
	return true
}

func (s *Service) squadSessionEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "A session reports skill use with POST.")
		return
	}
	// A paired Cloud device has a machine-wide read scope, but it is never an
	// agent process. The local token alone also cannot select a session: the
	// bound capability is required and verified by the store below.
	if !httptransport.AccessOf(r).Verdict().Local || httptransport.JudgedAsDevice(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "session_actor_required", "A local bound session must report this event.")
		return
	}
	capability := r.Header.Get(httptransport.SquadSessionCapabilityHeader)
	var event squadstore.SquadSkillEvent
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSquadEventBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&event); err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_event", "The skill event body is invalid.")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_event", "The skill event body has trailing content.")
		return
	}
	receipt, err := squadstore.New(s.core().Store.DB()).RecordSquadSkillEvent(r.Context(), capability, event)
	switch {
	case errors.Is(err, squadstore.ErrSquadActorUnauthorized):
		httptransport.WriteRefusal(w, http.StatusForbidden, "session_actor_required", "The session capability is missing or not bound.")
	case errors.Is(err, squadstore.ErrSquadEventInvalid):
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_event", "The event does not match an enabled skill in this session's snapshot.")
	case errors.Is(err, squadstore.ErrSquadEventConflict):
		httptransport.WriteRefusal(w, http.StatusConflict, "event_conflict", "This event ID was already used with different content.")
	case err != nil:
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The skill event could not be recorded.")
	default:
		httptransport.WriteJSON(w, receipt)
	}
}
