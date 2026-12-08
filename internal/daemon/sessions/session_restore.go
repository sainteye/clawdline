package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	personas "github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The sessions a reboot took away (docs/session-restore.md): the record kept
// on every complete reading, and the three routes the console offers them
// back through.
//
//	GET  /v1/sessions/restorable
//	POST /v1/sessions/restorable/restore   {conversations: [id…]}
//	POST /v1/sessions/restorable/dismiss   {conversations?: [id…]}
//
// The read is read-level, like GET /v1/sessions. The two writes need a device
// that may send and an Idempotency-Key, as a resume does, because a restore is
// one resume per row and a retried POST must not open a second tab.

const (
	restorablePath = "/v1/sessions/restorable"
	restorePath    = restorablePath + "/restore"
	dismissPath    = restorablePath + "/dismiss"
)

// newSessionRestore is the recorder, with the register's limits and this
// server's own answers to "is this a broker child" and "what is it called".
func (s *Service) newSessionRestore() *app.SessionRestore {
	var repo app.RestoreStore
	if st := s.runtime.Store; st != nil {
		repo = sessionstore.New(st.DB())
	}
	return &app.SessionRestore{
		Store:      repo,
		Boot:       s.runtime.Boot,
		Children:   s.runtime.RestoreChildren,
		Title:      s.runtime.RestoreTitle,
		RowsLimit:  int(httptransport.CapacityLimit(capacity.SessionsRestoreRows)),
		BootsLimit: int(httptransport.CapacityLimit(capacity.SessionsRestoreBoots)),
		BatchLimit: int(httptransport.CapacityLimit(capacity.SessionsRestoreBatch)),
		SeenEvery:  time.Duration(httptransport.CapacityLimit(capacity.SessionsRestoreSeenAge)) * time.Second,
		BeatEvery:  time.Duration(httptransport.CapacityLimit(capacity.SessionsRestoreBeat)) * time.Second,
		Grace:      time.Duration(httptransport.CapacityLimit(capacity.SessionsRestoreGrace)) * time.Second,
	}
}

// restorableRoute answers the three routes, and false for any other path.
func (s *Service) restorableRoute(w http.ResponseWriter, r *http.Request) bool {
	switch httptransport.RoutePath(r) {
	case restorablePath:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "the restorable sessions are read with GET")
			return true
		}
		s.restorableList(w, r)
	case restorePath:
		if r.Method != http.MethodPost {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "a restore is a POST")
			return true
		}
		s.restoreWriting(w, r, s.restoreSessions)
	case dismissPath:
		if r.Method != http.MethodPost {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "a dismissal is a POST")
			return true
		}
		s.restoreWriting(w, r, s.dismissRestorable)
	default:
		return false
	}
	return true
}

func (s *Service) restorableList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	offer, err := s.restore.Restorable(ctx, s.reading(ctx))
	if err != nil {
		log.Printf("restore: the restorable sessions could not be read: %v", err)
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable",
			"This machine could not read its record of the sessions that were open.")
		return
	}
	out := contract.RestorableSessions{Available: offer.Available, Sessions: []contract.RestorableSession{},
		At: time.Now().Unix()}
	if offer.Reason != "" {
		out.Reason = contract.RestorableReason(offer.Reason)
	}
	if offer.Previous.ID != "" {
		out.PreviousBootLastSeen = offer.Previous.LastSeen.Unix()
	}
	installed := s.installedRoles(r.Context())
	for _, row := range offer.Rows {
		out.Sessions = append(out.Sessions, contract.RestorableSession{
			ConversationID: row.ConversationID, Assistant: row.Assistant, Place: row.Place,
			PlaceLabel: s.placeLabel(row.CWD), CWD: row.CWD, Title: row.Title, LastSeen: row.LastSeen.Unix(),
			Persona: restorablePersona(row.Persona, installed),
		})
	}
	httptransport.WriteJSON(w, out)
}

func (s *Service) placeLabel(cwd string) string {
	if s.runtime.PlaceLabel != nil {
		if label := s.runtime.PlaceLabel(cwd); label != "" {
			return label
		}
	}
	return filepath.Base(cwd)
}

// restoreWriting is `writing` with the body in the request's digest: the same
// key for a different list of conversations is a different request, and it is
// refused rather than answered with the first list's results (D03).
func (s *Service) restoreWriting(w http.ResponseWriter, r *http.Request, body func(http.ResponseWriter, []byte)) {
	if !httptransport.MaySend(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "This device may read, and not send.")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "That needs an Idempotency-Key header.")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusRequestEntityTooLarge, "body_too_large", "That request is larger than this route reads.")
		return
	}
	k := receipt.Key{Scope: httptransport.ScopePlaces, Actor: httptransport.ActorOf(r), Key: key}
	daemonports.WriteReceipted(s.runtime.Store.Tasks.Receipts, w, r, k, httptransport.RequestDigest([]byte(r.Method), []byte(httptransport.RoutePath(r)), raw),
		// A full store is a fact about this moment, not about the request.
		func(status int) bool { return status != http.StatusServiceUnavailable },
		func(w http.ResponseWriter) { body(w, raw) })
	log.Printf("remote: %s %s by %s", r.Method, httptransport.RoutePath(r), httptransport.ActorOf(r))
}

// conversationsOf reads `{conversations: [...]}`. present is false when the
// key is absent, which dismiss reads as "all"; an unknown key is refused.
type unknownConversationField string

func (e unknownConversationField) Error() string { return "unknown field " + string(e) }

func writeConversationsRefusal(w http.ResponseWriter, err error) {
	var unknown unknownConversationField
	if errors.As(err, &unknown) {
		httptransport.WriteRawRefusal(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", err.Error())
}

func conversationsOf(raw []byte) (ids []string, present bool, err error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, false, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, false, errors.New("the body is not a JSON object")
	}
	for name := range fields {
		if name != "conversations" {
			return nil, false, unknownConversationField(name)
		}
	}
	list, ok := fields["conversations"]
	if !ok {
		return nil, false, nil
	}
	if err := json.Unmarshal(list, &ids); err != nil || ids == nil {
		return nil, false, errors.New("conversations must be a list of ids")
	}
	return ids, true, nil
}

func (s *Service) restoreSessions(w http.ResponseWriter, raw []byte) {
	ids, present, err := conversationsOf(raw)
	if err != nil || !present {
		if err == nil {
			err = errors.New("conversations is required")
		}
		writeConversationsRefusal(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	inv := s.runtime.FreshReading(ctx)
	starterFor := s.runtime.PrepareStarter(inv)
	results, err := s.restore.Restore(ctx, ids, inv, func(ctx context.Context, row ledger.RestoreRow) (app.Started, error) {
		return s.resumeRestorable(ctx, starterFor, row)
	})
	if errors.Is(err, app.ErrRestoreBatch) {
		httptransport.WriteRawRefusal(w, http.StatusBadRequest, "restore_batch_too_large",
			"One restore may name at most "+strconv.FormatInt(httptransport.CapacityLimit(capacity.SessionsRestoreBatch), 10)+" conversations.")
		return
	}
	if err != nil {
		log.Printf("restore: %v", err)
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable",
			"This machine could not read its record of the sessions that were open; nothing was opened.")
		return
	}
	out := contract.RestoreSessionsAnswer{Results: []contract.RestoreResult{}, At: time.Now().Unix()}
	for _, res := range results {
		row := contract.RestoreResult{ConversationID: res.ConversationID, OK: res.OK,
			Code: contract.RestoreCode(res.Code), Message: res.Message}
		if res.OK {
			row.ID, row.Backend, row.Attach = res.Started.ID, contract.Backend(res.Started.Backend), res.Started.Attach
		}
		out.Results = append(out.Results, row)
	}
	httptransport.WriteJSON(w, out)
}

// resumeRestorable is one row through the shared resume path.
func (s *Service) resumeRestorable(ctx context.Context, starterFor func(string) app.Starter, row ledger.RestoreRow) (app.Started, error) {
	return s.resumeConversation(ctx, starterFor, resumeTarget{verb: "restore", cwd: row.CWD, place: row.Place,
		conversation: row.ConversationID, assistant: row.Assistant, persona: row.Persona})
}

// resumeTarget is one conversation a record of this daemon's names, to be
// opened again: a reboot restore's row or an archived one.
type resumeTarget struct {
	// verb names the audit line: place.restore or place.unarchive.
	verb                                         string
	cwd, place, conversation, assistant, persona string
	// recorded admits a conversation whose transcript is on disk though it
	// has fallen off the past list (Starter.ResumeRecorded).
	recorded bool
}

// resumeConversation is one conversation through the same opening queue and
// the same Starter a person's resume goes through. The directory is added to
// the places the starter may resolve, as a live one is: after a reboot, or
// once its Session was archived, it is not live, and it was a place this
// machine had a session in.
func (s *Service) resumeConversation(ctx context.Context, starterFor func(string) app.Starter, t resumeTarget) (app.Started, error) {
	release, ok := s.runtime.TryOpening(ctx)
	if !ok {
		return app.Started{}, app.ErrRestoreOverCapacity
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	starter := starterFor(t.cwd)
	place, ok := starter.Place(ctx, t.place)
	if !ok {
		log.Printf("audit place.%s place=%.64s ok=0 why=place_unavailable", t.verb, t.place)
		return app.Started{}, app.ErrRestorePlaceUnavailable
	}
	if projects.OwnedAssistant(t.assistant) {
		row, err := s.runtime.Import(ctx, t.assistant, place.Path, t.conversation)
		if err != nil {
			log.Printf("audit place.%s place=%s cwd=%q assistant=%s session=%.64s ok=0 why=%v",
				t.verb, place.ID, place.Path, t.assistant, t.conversation, err)
			return app.Started{}, err
		}
		log.Printf("audit place.%s place=%s cwd=%q assistant=%s session=%s ok=1 id=%s",
			t.verb, place.ID, place.Path, t.assistant, t.conversation, row.ID)
		return app.Started{ID: row.ID, Backend: string(row.Backend)}, nil
	}
	resume := starter.Resume
	if t.recorded {
		resume = starter.ResumeRecorded
	}
	// With the persona it was launched with, as its command line said.
	made, err := resume(ctx, place, t.conversation, t.assistant, restorablePersona(t.persona, s.installedRoles(ctx)))
	if err != nil {
		log.Printf("audit place.%s place=%s cwd=%q assistant=%s session=%.64s ok=0 why=%v",
			t.verb, place.ID, place.Path, t.assistant, t.conversation, err)
		return app.Started{}, err
	}
	log.Printf("audit place.%s place=%s cwd=%q assistant=%s session=%s ok=1 id=%s",
		t.verb, place.ID, place.Path, t.assistant, t.conversation, made.ID)
	return made, nil
}

func (s *Service) dismissRestorable(w http.ResponseWriter, raw []byte) {
	ids, present, err := conversationsOf(raw)
	if err != nil {
		writeConversationsRefusal(w, err)
		return
	}
	if !present {
		ids = nil
	} else if ids == nil {
		ids = []string{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	n, available, err := s.restore.Dismiss(ctx, ids)
	if err != nil {
		log.Printf("restore: dismiss: %v", err)
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable",
			"This machine could not write its record of the sessions that were open.")
		return
	}
	if !available {
		httptransport.WriteRefusal(w, http.StatusConflict, app.RestoreBootUnknown,
			"This machine cannot read its boot id, so it keeps no record of sessions to dismiss.")
		return
	}
	httptransport.WriteJSON(w, contract.DismissRestorableAnswer{OK: true, Dismissed: n, At: time.Now().Unix()})
}

// restoreRowsReading is the register's reading of the recorder.
func (s *Service) RestoreRowsReading() capacity.Reading {
	if s.restore == nil {
		// Nothing records, so nothing has been left unrecorded.
		return capacity.Reading{Known: true, Note: "no recorder on this server; nothing is recorded"}
	}
	return capacity.Reading{Known: true, Counters: capacity.Counters{Evicted: s.restore.Dropped()},
		Note: "conversations recorded per boot; evicted counts the ones left unrecorded past the limit"}
}

// restorablePersona is the persona a restored session comes back as: a
// built-in this build has, or a custom Squad role still installed on this
// machine. A role that is gone restores the conversation as nobody rather
// than not at all.
func restorablePersona(id string, installed func(string) bool) string {
	if _, ok := personas.Known(id); ok {
		return id
	}
	if squad.ValidCustomID(id) && installed != nil && installed(id) {
		return id
	}
	return ""
}
