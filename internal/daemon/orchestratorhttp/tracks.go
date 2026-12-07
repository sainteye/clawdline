package orchestratorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// `GET /v1/board/tracks?project=&track=&cursor=`: the old app's cards placed
// on the three tracks of docs/board-redesign.md (board / session to-do / backlog),
// read-only (§9 step 1, design-decisions T1).
//
// The cards and their logs were the retired Swift app's, and neither is read
// any more (docs/cutover.md §7): both sources answer `disabled`, the word the
// contract has for "not read, and known to hold nothing", and the projection
// is over no cards. It writes nothing and has no command.

// TracksPageSize is the fixed page: no byte budget and no size parameter
// (design-decisions D34).
const TracksPageSize = 200

// tracksPresence is this daemon's reading of the running assistants.
//
// A card's spans name a session by its terminal id or by its conversation id,
// so both are collected. The reading counts as complete only when every source
// answered and every assistant in it has a conversation id: an assistant whose
// conversation could not be identified may be the very session a span names,
// and it must not be read as gone.
func (s *Service) tracksPresence(ctx context.Context) (work.Presence, work.PresenceSource) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	inv := s.reading(ctx)
	p := work.Presence{Complete: inv.Complete, Sessions: map[string]bool{}}
	count := 0
	for _, item := range inv.Sessions {
		if !item.IsAssistant() {
			continue
		}
		count++
		p.Sessions[strings.ToLower(item.ID)] = true
		if item.ConversationID == "" {
			p.Complete = false
			continue
		}
		p.Sessions[strings.ToLower(item.ConversationID)] = true
	}
	return p, work.PresenceSource{From: "inventory", Complete: p.Complete, Sessions: count}
}

var tracksQueryKeys = map[string]bool{"project": true, "track": true, "cursor": true}

func (s *Service) boardTracks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "The tracks are read with GET.")
		return
	}
	values := r.URL.Query()
	for key, v := range values {
		if !tracksQueryKeys[key] || len(v) != 1 || v[0] == "" || len(v[0]) > 200 {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Unknown board tracks query field.")
			return
		}
	}
	track := work.Track(values.Get("track"))
	if track != "" && track != work.TrackTodo && track != work.TrackBoard && track != work.TrackBacklog {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_track", "A track is todo, board or backlog.")
		return
	}

	project := values.Get("project")
	if project != "" {
		httptransport.WriteRefusal(w, http.StatusNotFound, "project_not_found", "This board has no such project.")
		return
	}
	board := work.BoardSource{Status: "disabled"}
	history := work.HistorySource{Status: "disabled"}
	presence, presenceSource := s.tracksPresence(r.Context())

	projection := work.Project(nil, presence, s.now(), work.DefaultStall)
	rows, next, err := projection.Page(track, values.Get("cursor"), TracksPageSize)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_cursor", "That cursor was not written by this route.")
		return
	}
	projection.Rows = rows
	body := work.Tracks{Projection: projection, PageSize: TracksPageSize,
		Sources: work.Sources{Board: board, History: history, Presence: presenceSource}}
	if next != "" {
		body.NextCursor = &next
	}
	out, err := json.Marshal(map[string]any{"tracks": body})
	if err != nil {
		httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(out)
}
