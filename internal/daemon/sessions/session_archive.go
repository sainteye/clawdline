package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sessionstore"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The Sessions a person archived (docs/session-archive.md): closed through
// the close path to give their memory back, recorded, and resumable again.
//
//	POST /v1/sessions/{id}/archive          {force?}         (actions.go)
//	GET  /v1/sessions/archived
//	POST /v1/sessions/archived/restore      {conversations: [id…]}
//
// The read is read-level, like GET /v1/sessions. The writes need a device
// that may send and an Idempotency-Key: an archive is a close, and a restore
// is one resume per row, and a retried POST must do neither twice.

const (
	archivedPath        = "/v1/sessions/archived"
	archivedRestorePath = archivedPath + "/restore"
	archivedForgetPath  = archivedPath + "/forget"
)

// newSessionArchive is the record, with the register's limits and the label
// the Session row shows.
func (s *Service) newSessionArchive() *app.SessionArchive {
	if s.runtime.Store == nil {
		return nil
	}
	return &app.SessionArchive{
		Store:      sessionstore.New(s.runtime.Store.DB()),
		Title:      s.runtime.ArchiveTitle,
		RowsLimit:  int(httptransport.CapacityLimit(capacity.SessionsArchiveRows)),
		BatchLimit: int(httptransport.CapacityLimit(capacity.SessionsArchiveBatch)),
	}
}

// archivedRoute answers the two fixed paths, and false for any other.
func (s *Service) archivedRoute(w http.ResponseWriter, r *http.Request) bool {
	switch httptransport.RoutePath(r) {
	case archivedPath:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "the archived sessions are read with GET")
			return true
		}
		s.archivedList(w, r)
	case archivedRestorePath:
		if r.Method != http.MethodPost {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "a restore is a POST")
			return true
		}
		s.restoreWriting(w, r, s.restoreArchived)
	case archivedForgetPath:
		if r.Method != http.MethodPost {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "forgetting an archived session is a POST")
			return true
		}
		s.restoreWriting(w, r, s.forgetArchived)
	default:
		return false
	}
	return true
}

// forgetArchived removes only Clawdline's archive row. The assistant's own
// transcript remains on disk and may still appear in its history.
func (s *Service) forgetArchived(w http.ResponseWriter, raw []byte) {
	if s.archive == nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, app.ArchiveUnavailable, "This machine keeps no archive record.")
		return
	}
	var body struct {
		Conversation string `json:"conversation"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Conversation == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A conversation is required.")
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 1 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Only conversation is accepted.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.archive.Store.RemoveArchived(ctx, body.Conversation); err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "This machine could not remove the archive record.")
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "conversation_id": body.Conversation})
}

// archivedWire is one row as the console reads it, the project's mark
// computed now from its directory.
func (s *Service) archivedWire(row ledger.ArchiveRow, installed func(string) bool) contract.ArchivedSession {
	out := contract.ArchivedSession{ConversationID: row.ConversationID, Assistant: row.Assistant,
		Place: row.Place, PlaceLabel: s.placeLabel(row.CWD), CWD: row.CWD, Title: row.Title,
		Persona: restorablePersona(row.Persona, installed), ArchivedAt: row.ArchivedAt.Unix()}
	if s.runtime.PlaceIcon != nil {
		out.Icon = s.runtime.PlaceIcon(row.CWD)
	}
	return out
}

func (s *Service) archivedList(w http.ResponseWriter, r *http.Request) {
	if s.archive == nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, app.ArchiveUnavailable, "This machine keeps no archive record.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	rows, err := s.archive.Archived(ctx)
	if err != nil {
		log.Printf("archive: the archived sessions could not be read: %v", err)
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable",
			"This machine could not read its record of archived sessions.")
		return
	}
	out := contract.ArchivedSessions{Sessions: make([]contract.ArchivedSession, 0, len(rows)), At: time.Now().Unix()}
	installed := s.installedRoles(ctx)
	for _, row := range rows {
		out.Sessions = append(out.Sessions, s.archivedWire(row, installed))
	}
	httptransport.WriteJSON(w, out)
}

// archiveSession is POST /v1/sessions/{id}/archive, inside sessionWrite: the
// close's own refusals come back through writeActionRefusal unchanged.
func (s *Service) Archive(w http.ResponseWriter, r *http.Request, id string, raw []byte) {
	var body contract.ArchiveRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body is not an archive")
			return
		}
	}
	row, ok := s.runtime.CloseAndArchive(w, r, id, body)
	if !ok {
		return
	}
	httptransport.WriteJSON(w, contract.ArchiveAnswer{OK: true, ID: id, Action: "archived", Forced: body.Force,
		Archived: s.archivedWire(row, s.installedRoles(r.Context()))})
}

func (s *Service) restoreArchived(w http.ResponseWriter, raw []byte) {
	if s.archive == nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, app.ArchiveUnavailable, "This machine keeps no archive record.")
		return
	}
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
	results, err := s.archive.RestoreArchived(ctx, ids, inv, func(ctx context.Context, row ledger.ArchiveRow) (app.Started, error) {
		return s.resumeConversation(ctx, starterFor, resumeTarget{verb: "unarchive", cwd: row.CWD, place: row.Place,
			conversation: row.ConversationID, assistant: row.Assistant, persona: row.Persona, recorded: true})
	})
	if errors.Is(err, app.ErrArchiveBatch) {
		httptransport.WriteRawRefusal(w, http.StatusBadRequest, "archive_batch_too_large",
			"One restore may name at most "+strconv.FormatInt(httptransport.CapacityLimit(capacity.SessionsArchiveBatch), 10)+" conversations.")
		return
	}
	if err != nil {
		log.Printf("archive: restore: %v", err)
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable",
			"This machine could not read its record of archived sessions; nothing was opened.")
		return
	}
	out := contract.RestoreArchivedAnswer{Results: []contract.RestoreArchivedResult{}, At: time.Now().Unix()}
	for _, res := range results {
		row := contract.RestoreArchivedResult{ConversationID: res.ConversationID, OK: res.OK,
			Code: contract.RestoreArchivedCode(res.Code), Message: res.Message}
		if res.OK {
			row.ID, row.Backend, row.Attach = res.Started.ID, contract.Backend(res.Started.Backend), res.Started.Attach
		}
		out.Results = append(out.Results, row)
	}
	httptransport.WriteJSON(w, out)
}

// archiveRowsReading is the register's reading of the record.
func (s *Service) ArchiveRowsReading() capacity.Reading {
	if s.archive == nil {
		return capacity.Reading{Known: true, Note: "no archive record on this server"}
	}
	return capacity.Reading{Known: true, Counters: capacity.Counters{Evicted: s.archive.Dropped()},
		Note: "archived conversations kept; evicted counts the oldest rows dropped past the limit"}
}
