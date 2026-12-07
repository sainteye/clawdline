package workv2

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	boardstore "github.com/sainteye/clawdline/internal/adapters/board"
	"github.com/sainteye/clawdline/internal/domain/auth"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The retired board's compatibility resource: `GET /v1/board` in the Swift
// app's envelope, and `POST /v1/board` for the two board-level commands the
// settings page still sends. The React board page is gone, but this route is
// not page-private: Cloud carry, the board settings block, `/v1/board/tracks`
// and `clawdline board tracks` still consume this adapter's wire or source.
//
// What is and is not here follows docs/board-design.md: the wire, the card
// allow-list and the progress rules are carried over; item writes are refused
// by name, because where an item is stored is a decision the design document
// leaves open. The cards were the retired Swift app's, and its board is no
// longer read (docs/cutover.md §7): every catalog this route answers is empty.

// boardViewer is `ProjectBoardHTTP.viewer`: the machine may do everything; a
// device may write when it may send, and manage when it may also administer.
//
// **A Cloud viewer manages the board, on purpose.** `board-command` crosses
// with `X-Clawdline-Actor: device`, which takes away `Local` and the machine
// door and nothing else (notThisMachine), so the in-process request keeps
// this machine's own Admin and may turn the board on and off and give or
// withdraw AI reading consent. A device paired on this machine's own network
// holds read and send and never Admin, so it may not. The person chose this on
// 2026-10-19; TestACloudViewerManagesTheBoardOnPurpose holds it.
func boardViewer(r *http.Request) boardstore.Viewer {
	a := httptransport.AccessOf(r)
	verdict := a.Verdict()
	v := boardstore.Viewer{ID: "machine", CanWrite: a.IsMachine(), CanManage: a.IsMachine(), NarrativeProvider: "codex"}
	if verdict.Allowed {
		if !a.IsMachine() {
			v.ID = verdict.Device
		}
		v.CanWrite = v.CanWrite || verdict.Caps.Has(auth.Send)
		v.CanManage = (v.CanManage || verdict.Caps.Has(auth.Admin)) && v.CanWrite
	}
	return v
}

var boardQueryKeys = map[string]bool{"project": true, "item": true, "report": true,
	"audience": true, "cursor": true, "limit": true}

// boardRead answers the single route. The selector grammar is the Swift app's,
// including its refusals, because the console sends exactly that grammar.
func (s *Service) boardRead(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	for key, v := range values {
		if !boardQueryKeys[key] || len(v) != 1 || v[0] == "" || len(v[0]) > 200 {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Unknown board query field.")
			return
		}
	}
	q := boardstore.Query{Project: values.Get("project"), Item: values.Get("item")}
	if values.Get("report") != "" || strings.HasPrefix(q.Item, "collection:") ||
		strings.HasPrefix(q.Item, "catalog:") || strings.HasPrefix(q.Item, "session:") ||
		strings.HasPrefix(q.Item, "report:") {
		// The continuation selectors read an item's detail collections, which
		// this daemon does not project yet. Refused by name, not answered empty.
		httptransport.WriteRefusal(w, http.StatusNotImplemented, "board_selector_not_implemented",
			"This daemon answers the catalog, a project and an item; report, collection, catalog-search and session selectors are not implemented yet.")
		return
	}
	if audience := values.Get("audience"); audience != "" {
		switch audience {
		case "human", "agent", "archive", "all":
		default:
			httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_audience_selector",
				"An audience selection needs one Project, a known audience, and no item or report.")
			return
		}
		if q.Project == "" || q.Item != "" {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_audience_selector",
				"An audience selection needs one Project, a known audience, and no item or report.")
			return
		}
		q.Audience = audience
		q.Cursor = clampInt(values.Get("cursor"), 0, 0, 100_000)
		q.Limit = clampInt(values.Get("limit"), boardstore.DefaultPageLimit, 1, boardstore.MaximumPageLimit)
	}

	settings, err := s.boardSettings(r.Context())
	if err != nil {
		writeBoardRefusal(w, err, false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	presence := s.boardPresence(ctx)

	env, status := boardstore.Build(boardstore.Inputs{
		Settings: settings, Viewer: boardViewer(r), Presence: presence,
	}, q)
	writeBoardEnvelope(w, env, status, false)
}

// boardPresence is the live inventory the envelope's responsibilitySource
// describes.
func (s *Service) boardPresence(ctx context.Context) boardstore.Presence {
	inv := s.runtime.Reading(ctx)
	return boardstore.Presence{Complete: inv.Complete, Fresh: true, ObservedAt: inv.ObservedAt}
}

// boardWrite applies one command.
func (s *Service) boardWrite(w http.ResponseWriter, r *http.Request) {
	viewer := boardViewer(r)
	raw, err := io.ReadAll(io.LimitReader(r.Body, boardstore.MaximumCommandBytes+1))
	if err != nil || len(raw) > boardstore.MaximumCommandBytes {
		httptransport.WriteRefusal(w, http.StatusRequestEntityTooLarge, "board_command_too_large",
			"A board command is at most 64 KiB.")
		return
	}
	var c boardstore.Command
	if err := json.Unmarshal(raw, &c); err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_command", "That body is not a board command.")
		return
	}
	if !viewer.CanWrite {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This device may only read the board.")
		return
	}
	if boardstore.ManageOperations[c.Operation] && !viewer.CanManage {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden",
			"Changing board mode requires an administrative device.")
		return
	}

	outcome, answered := s.boardApply(w, r, viewer.ID, c, raw)
	if answered {
		return
	}

	// The answer is the board as it now stands, plus a small receipt that
	// cannot be mistaken for a stale read.
	settings, err := s.boardSettings(r.Context())
	if err != nil {
		writeBoardRefusal(w, err, true)
		return
	}
	env, _ := boardstore.Build(boardstore.Inputs{Settings: settings, Viewer: viewer}, boardstore.Query{})
	env.Projects = []boardstore.ProjectRow{}
	body := map[string]any{
		"board": env, "ok": true,
		"result": map[string]any{"operation": c.Operation, "requestId": c.RequestID,
			"itemId": nil, "revision": outcome.Revision, "replayed": outcome.Replayed},
	}
	httptransport.WriteJSON(w, body)
}

func writeBoardEnvelope(w http.ResponseWriter, env boardstore.Envelope, status int, applied bool) {
	body, err := json.Marshal(map[string]any{"board": env})
	if err != nil {
		httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if len(body) > boardstore.MaximumResponseBytes {
		message := "Select a narrower board item; the response exceeds its byte budget."
		if applied {
			message = "The command was saved. " + message
		}
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "board_response_too_large", message)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// writeBoardRefusal answers a typed board refusal with its own status. When a
// command was already saved, the refusal says so: a projection failure must not
// masquerade as a command that did not happen.
func writeBoardRefusal(w http.ResponseWriter, err error, applied bool) {
	var refusal boardstore.Refusal
	if errors.As(err, &refusal) {
		message := refusal.Message
		if applied {
			message = "The command was saved, but its view is unavailable: " + message
		}
		httptransport.WriteRawRefusal(w, refusal.Status, refusal.Code, message)
		return
	}
	httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "board_unavailable", err.Error())
}

func clampInt(raw string, fallback, low, high int) int {
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if n < low {
		return low
	}
	if n > high {
		return high
	}
	return n
}
