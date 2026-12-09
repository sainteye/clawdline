package orchestratorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *Service) brokerLanding(w http.ResponseWriter, r *http.Request, id string) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request",
			"state must be pending, landed, incorporated, abandoned, or nothing_to_land.")
		return
	}
	unknown := []string{}
	for key := range body {
		switch key {
		case "state", "target", "delivery", "commit", "carrier_task", "note":
		default:
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		httptransport.WriteRawAuthRefusal(w, http.StatusBadRequest, "bad_request",
			"Unknown landing field(s): "+strings.Join(unknown, ", ")+".")
		return
	}
	str := func(key string) string {
		v, _ := body[key].(string)
		return strings.TrimSpace(v)
	}
	record, err := s.broker().Land(r.Context(), id, brokerstate.LandingRequest{
		State:       str("state"),
		Target:      str("target"),
		Delivery:    str("delivery"),
		Commit:      str("commit"),
		CarrierTask: str("carrier_task"),
		Note:        str("note"),
		Machine:     httptransport.MachineAuthed(r),
		Secret:      daemonports.TaskSecret(r),
	})
	if err != nil {
		daemonports.WriteBrokerError(w, err)
		return
	}
	httptransport.WriteJSON(w, contract.BrokerProgressResult{OK: true, Task: s.TaskRow(r.Context(), record)})
}

func (s *Service) brokerAssistants(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "the assistants are read with GET")
		return
	}
	now := time.Now()
	out := contract.AssistantList{At: now.Unix(), Assistants: []contract.AssistantQuota{}}
	for _, a := range limits.Assistants {
		q := s.quota(a, now)
		row := contract.AssistantQuota{
			ID:           contract.Assistant(a),
			Label:        assistantLabel(a),
			Installed:    q.Installed,
			Availability: contract.AssistantAvailability(q.Availability),
			// Every reading here is a file the provider wrote.
			Source:        contract.AssistantQuotaSourceObserved,
			ObservedAt:    q.ObservedAt,
			ResetsAt:      q.ResetsAt,
			Stale:         q.Stale,
			Detail:        q.Detail,
			Windows:       daemonports.WireWindows(q.Windows),
			LastKnown:     contract.AssistantAvailability(q.LastKnown),
			UnknownReason: contract.AssistantUnknownReason(q.Reason),
		}
		if q.ObservedAt != nil {
			row.AgeSeconds = daemonports.AgeSeconds(*q.ObservedAt, now)
		}
		if q.FreshFor > 0 {
			fresh := q.FreshFor
			row.FreshForSeconds = &fresh
		}
		out.Assistants = append(out.Assistants, row)
	}
	httptransport.WriteJSON(w, out)
}

func assistantLabel(id string) string {
	if id == "claude" {
		return "Claude Code"
	}
	return "Codex"
}

// brokerLandings is GET /v1/orchestrator/landings: every pending landing, and
// who has to move each one. Read-level, as in the Swift app.
//
// The sessions are read once and projected once — the same rows /v1/sessions
// publishes — so a landing's owner is placed with the work state the session
// list shows for it, from the same moment.
func (s *Service) brokerLandings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "the landings are read with GET")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if r.URL.Query().Has("work_id") {
		if landings := s.snapshot().ItemLandings; landings != nil {
			landings(w, r.WithContext(ctx), r.URL.Query().Get("work_id"))
		} else {
			httptransport.WriteNoSuchRoute(w, r)
		}
		return
	}
	inv := s.reading(ctx)
	snap := s.publishedSessions(ctx, inv)
	rd := beatsvc.LandingReading{Processes: inv.Sources["ps"]}
	for _, row := range snap.Rows {
		rd.Sessions = append(rd.Sessions, beatsvc.LandingSession{
			TerminalID:     row.ID,
			Assistant:      string(row.Assistant),
			ConversationID: row.SessionID,
			WorkState:      string(row.WorkState),
		})
		if row.SessionID == "" {
			rd.Anonymous = true
		}
	}
	rows, err := s.broker().Maintenance.PendingLandings(ctx, rd)
	if err != nil {
		daemonports.WriteBrokerError(w, err)
		return
	}
	now := time.Now()
	sessionsFresh := contract.SourceFreshnessCurrent
	// A label on the list, not a conclusion that any session is gone: a
	// source the person turned off does not make it stale (D71).
	if !inv.CompleteApartFromDisabled() {
		sessionsFresh = contract.SourceFreshnessStale
	}
	landingsFresh := landingsFreshness(rows)
	sources := contract.BrokerLandingSources{
		Sessions: contract.BearingsSource{ObservedAt: inv.ObservedAt.Unix(), Provenance: inv.Provenance, Freshness: sessionsFresh},
		Tasks:    contract.BearingsSource{ObservedAt: now.Unix(), Provenance: "broker", Freshness: contract.SourceFreshnessCurrent},
		Landings: contract.BearingsSource{ObservedAt: now.Unix(), Provenance: "broker", Freshness: landingsFresh},
	}
	out := contract.BrokerLandingList{Landings: []contract.BrokerPendingLanding{}, Sources: sources, At: now.Unix()}
	for _, p := range rows {
		rec := p.Record
		var rootAssistant *string
		var rootLabel *string
		if rec.Root != nil {
			rootAssistant = daemonports.OptionalString(rec.Root.Assistant)
			rootLabel = daemonports.OptionalString(rec.Root.Label)
		}
		age := int64(now.Sub(p.Since) / time.Second)
		if age < 0 {
			age = 0
		}
		out.Landings = append(out.Landings, contract.BrokerPendingLanding{
			ID:         rec.ID,
			Title:      rec.Title,
			RootKey:    daemonports.OptionalString(p.RootKey),
			RootLabel:  rootLabel,
			Paths:      p.Paths,
			Since:      p.Since.Unix(),
			AgeSeconds: age,
			Target:     daemonports.OptionalString(rec.Landing.Target),
			Settlement: contract.BrokerLandingSettlement(rec.Landing.Settlement),
			Note:       daemonports.OptionalString(rec.Landing.Note),
			Obligation: contract.BrokerLandingObligation(p.Obligation),
			Ownership: contract.BrokerLandingOwnership{
				Version:           1,
				Status:            contract.BrokerLandingOwnershipStatus(p.Ownership.Status),
				Subject:           p.Ownership.Subject,
				Reason:            p.Ownership.Reason,
				TaskID:            rec.ID,
				TaskState:         contract.TaskState(rec.State),
				RootKey:           daemonports.OptionalString(p.RootKey),
				RootAssistant:     rootAssistant,
				ObservedWorkState: daemonports.OptionalString(p.Ownership.WorkState),
				Evidence:          sources,
			},
		})
	}
	httptransport.WriteJSON(w, out)
}

// landingsFreshness is the ledger's own word, decided from the rows it is
// about to send.
//
// Reading every record and finding nothing wrong with the reading is what this
// route used to call `current` — while the rows themselves said that the one
// question a landing ledger exists to answer, *is this work on its target*,
// could not be put at all, because nothing on the record says what the target
// was. That is `unverified`: an answer, and one that may already be wrong.
//
// One such row is enough to qualify the whole block. A count where most of the
// rows can be checked and some cannot is still a count nobody should act on as
// arithmetic, and the alternative — a per-row word the reader has to add up
// themselves — is the shape that made this ledger unreadable in the first
// place.
func landingsFreshness(rows []beatsvc.PendingLanding) contract.SourceFreshness {
	for _, row := range rows {
		if beatsvc.Unverifiable(row.Record.Landing) {
			return contract.SourceFreshnessUnverified
		}
	}
	return contract.SourceFreshnessCurrent
}

// addressRowWire is a row of the address book as it is sent. It exists for
// the key the generator cannot express, as sessionRowWire does: a declared
// `work_person_needed: false` is an answer, and the generated bool would drop
// it.
type addressRowWire struct {
	contract.BrokerAddressRow
	WorkPersonNeeded *bool `json:"work_person_needed,omitempty"`
}

type addressBookWire struct {
	Sessions []addressRowWire `json:"sessions"`
	At       int64            `json:"at"`
}

// brokerAddressBook is GET /v1/orchestrator/sessions: which sessions a wait, a
// relay or a handoff can name, for the caller holding the orchestrator token.
// `GET /v1/sessions` is the paired device's, and this is its row with the
// screen taken out — the same projection, so the two lists cannot disagree
// about a session's state, only about how much of it they show.
func (s *Service) brokerAddressBook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "the sessions are read with GET")
		return
	}
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden",
			"Reading the sessions a wait can name needs the orchestrator token.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	snap := s.publishedSessions(ctx, s.reading(ctx))
	// The task each tab was opened for: a live task of this broker's naming
	// that terminal as its child's. Only a live one — a finished task's
	// terminal id can have been reused by a later, unrelated pane (tmux
	// numbers panes again after its server restarts), and a stale match would
	// name the wrong task rather than none. Records come newest first.
	opened := map[string]string{}
	if records, _, err := s.broker().Ledger.Records(ctx); err == nil {
		for _, rec := range records {
			if rec.ChildTerminalID == "" || rec.State.Terminal() {
				continue
			}
			if _, seen := opened[rec.ChildTerminalID]; !seen {
				opened[rec.ChildTerminalID] = rec.ID
			}
		}
	}
	out := addressBookWire{Sessions: []addressRowWire{}, At: snap.At}
	for _, row := range snap.Rows {
		book := contract.BrokerAddressRow{
			ID:             row.ID,
			Label:          row.Label,
			State:          row.State,
			WorkState:      row.WorkState,
			WorkProvenance: row.WorkProvenance,
			WorkNote:       row.WorkNote,
			WorkSince:      row.WorkSince,
			WorkMovedBy:    row.WorkMovedBy,
			Owed:           row.Owed,
			Closeability:   row.Closeability,
			Assistant:      row.Assistant,
			CWD:            row.CWD,
			TaskID:         opened[row.ID],
			RootAssignment: row.RootAssignment,
			Coordinator:    row.Coordinator,
		}
		if row.Disposition != nil {
			// A completion summary is prose; it stays on the paired-device row.
			d := *row.Disposition
			d.Title = ""
			book.Disposition = &d
		}
		out.Sessions = append(out.Sessions, addressRowWire{BrokerAddressRow: book, WorkPersonNeeded: row.PersonNeeded})
	}
	httptransport.WriteJSON(w, out)
}

func brokerLanding(l *brokerstate.Landing, obligation model.Obligation) *contract.BrokerLanding {
	out := &contract.BrokerLanding{
		State:        contract.BrokerLandingState(l.State),
		Target:       l.Target,
		Commit:       l.Commit,
		Repo:         l.Repo,
		CarrierTask:  l.CarrierTask,
		Note:         l.Note,
		TargetCommit: l.TargetCommit,
		DeliveryHead: l.DeliveryHead,
		Base:         l.Base,
		Settlement:   contract.BrokerLandingSettlement(l.Settlement),
		Obligation:   contract.BrokerLandingObligation(obligation),
	}
	if !l.At.IsZero() {
		out.At = l.At.Unix()
	}
	if l.CorrectedFrom != nil {
		out.CorrectedFrom = brokerLanding(l.CorrectedFrom, "")
	}
	return out
}
