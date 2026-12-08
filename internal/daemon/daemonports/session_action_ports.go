package daemonports

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// sessionVerb reads `/v1/sessions/{id}/{verb}` off the string the mux
// dispatched by (routePath, gate.go), and gives the id back as a name: one
// segment, split first and decoded once.
//
// The id is taken off the path rather than out of a body because it identifies
// the thing being acted on, and a terminal id can contain a percent sign — tmux
// panes are `%19` — so it arrives percent-encoded and is decoded here. Reading
// it raw turned `%19` into a control character and answered `not_found`, which
// is the wrong answer to the wrong question.
//
// **Split, then decode — never the other way round.** Decoding the whole path
// first is how `..%2F..%2Fv1%2Fauth%2Fx` became four segments to one reader and
// one id to another; here it is one segment holding a separator, which the gate
// has already refused and which would not parse as a route in any case.
func sessionVerb(r *http.Request) (id, verb string, ok bool) {
	rest, cut := strings.CutPrefix(httptransport.RoutePath(r), "/v1/sessions/")
	if !cut {
		return "", "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return httptransport.DecodeSegment(parts[0]), parts[1], true
}

// sessionVerbIs is sessionVerb for one named verb, asked for by the methods
// that route answers. Each caller names its own: a route that says GET and not
// HEAD keeps saying that.
func sessionVerbIs(r *http.Request, verb string, methods ...string) (string, bool) {
	asked := false
	for _, method := range methods {
		if r.Method == method {
			asked = true
			break
		}
	}
	if !asked {
		return "", false
	}
	id, got, ok := sessionVerb(r)
	return id, ok && got == verb
}

const rootCloseReceiptDetail = "The Session closed, but its Root Assignment close receipt could not be recorded."

const rootCloseReceiptDetailKey = "http.7e63fd158afd2797"

func writeRootCloseReceiptRefusal(w http.ResponseWriter) {
	httptransport.MarkFixedRefusalKey(w, rootCloseReceiptDetailKey)
	httptransport.MarkRefusalCode(w, "root_close_receipt_not_recorded")
	httptransport.MarkRefusalRule(w, rootCloseReceiptDetailKey)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(w).Encode(contract.Refusal{Error: "root_close_receipt_not_recorded",
		Detail: rootCloseReceiptDetail, DetailKey: rootCloseReceiptDetailKey})
}

// closeBodyLimit is what a close's options weigh: `{"force":true}` and the
// closeability version a Cloud viewer carries, with room to spare.
const closeBodyLimit = 16 << 10

// closeBudget is the whole of a close: looking for the session, typing the
// assistant's quit word and watching for it to be read, the polite wait and
// the two signal rungs after it, one last look, and the terminal's own close
// (terminal.farewell). Every one of those is separately bounded; this is the
// ceiling over all of them, and a close that reaches it has taken nothing away.
const closeBudget = 45 * time.Second

// scopeSessions is the receipt scope of a session's writes, and how long one
// of them answers a retry.
//
// **Shorter than the default day** (`store.ReceiptWindow`). The store holds
// `store.ReceiptLimit` receipts per scope inside its window and refuses a new
// request past that, and these are the most frequent writes this daemon has:
// every message and every menu answer files one. Two hours is far longer than
// any retry of a card somebody is looking at, and short enough that a busy day
// cannot fill the scope and start refusing new messages. A retry past it is
// told `receipt_expired`, which the page reads as "not known" and offers a
// look at (`session/outcome.ts`) — never a silent second send.
const scopeSessions = "sessions"

const sessionReceiptWindow = 2 * time.Hour

// sessionWrite answers one write to a session — a message, a menu answer, a
// close — once per Idempotency-Key, when the caller names one (D03, F2).
//
// These are the writes a caller is least sure of. Across Clawdline Cloud the
// answer can be lost after the Mac acted, and "try again" was then the same
// words typed a second time. So a key names one request — the route and the
// exact body — and a retry under it is answered with the first answer instead
// of being carried out again; the same key with another body is refused.
// Without a key a write is carried out each time it is asked, as an older page
// expects.
//
// The body is read here, once, because it is part of what the key names.
// SessionActionWrite shares the Session action's body bound and receipt policy.
func SessionActionWrite(st *store.Store, w http.ResponseWriter, r *http.Request, limit int64, tooLargeWords func(string, int64) string, act func(http.ResponseWriter, []byte)) {
	SessionActionWriteTimed(st, w, r, limit, tooLargeWords, nil, act)
}

// SessionActionWriteTimed records the time spent reading the body and checking its receipt.
func SessionActionWriteTimed(st *store.Store, w http.ResponseWriter, r *http.Request, limit int64, tooLargeWords func(string, int64) string, wt *httptransport.SessionWriteTiming, act func(http.ResponseWriter, []byte)) {
	bodyStart := time.Now()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if wt != nil {
		wt.AddBody(time.Since(bodyStart))
	}
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			size := fmt.Sprintf("more than %d", tooLarge.Limit)
			if r.ContentLength > 0 {
				size = fmt.Sprint(r.ContentLength)
			}
			httptransport.WriteRawRefusal(w, http.StatusRequestEntityTooLarge, "too_large", tooLargeWords(size, tooLarge.Limit))
			return
		}
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body could not be read")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || st == nil {
		act(w, raw)
		return
	}
	k := receipt.Key{Scope: scopeSessions, Actor: httptransport.ActorOf(r), Key: key}
	WriteReceiptWithPolicy(st.Tasks.Receipts, w, r, k, httptransport.RequestDigest([]byte(r.Method), []byte(httptransport.RoutePath(r)), raw),
		receipt.Policy{Window: sessionReceiptWindow}, sessionWriteFiled, wt,
		func(w http.ResponseWriter) { act(w, raw) })
}

// sessionWriteFiled is which answers a key keeps.
//
// An answer given before the terminal was touched — a refusal, a full lane, a
// question that moved — is about that moment, and the key is given back so the
// retry is carried out. An answer after the terminal was touched is kept: the
// words were typed, or the terminal failed part-way (`terminal_io_failed`, a
// `send_failed` or `close_failed` behind a 500) and some of them may have been.
// A retry of either is told what happened, never handed a second go.
func sessionWriteFiled(status int) bool {
	return status >= 200 && status < 300 ||
		status == http.StatusBadGateway || status == http.StatusInternalServerError
}

// writeActionRefusal gives each typed refusal the status that describes it, and
// carries a blocked close's reasons out to the caller.
//
// The reasons matter: a screen that can only say "refused" sends a person to
// the terminal to find out why, which is the round trip this whole daemon
// exists to remove.
func writeActionRefusal(w http.ResponseWriter, err error) {
	ref, ok := err.(app.Refusal)
	if !ok {
		httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	status := actionStatus(ref.Code)
	if ref.Code == "close_blocked" {
		reasons := make([]contract.CloseReason, 0, len(ref.Reasons))
		for _, r := range ref.Reasons {
			reasons = append(reasons, contract.CloseReason{
				Kind:        "obligation",
				Code:        string(r.Kind),
				SubjectID:   r.Mover.ID,
				SubjectKind: string(r.Mover.Kind),
				Mover:       wireCloseMover(r.Mover, ""),
			})
		}
		wire := httptransport.CloseRefusalWire(ref.Code, ref.Detail, reasons)
		if ref.RawDetail || ref.Cause != nil {
			wire = httptransport.CloseRefusalWireRaw(ref.Code, ref.Detail, reasons)
		}
		httptransport.MarkFixedRefusalKey(w, wire.DetailKey)
		httptransport.MarkRefusalCode(w, ref.Code)
		httptransport.MarkRefusalRule(w, wire.DetailKey)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(wire)
		return
	}
	if !refusalDetailFixed(ref) {
		httptransport.WriteRawRefusal(w, status, ref.Code, ref.Detail)
		return
	}
	httptransport.WriteRefusal(w, status, ref.Code, ref.Detail)
}

const keyBodyLimit = 4 << 10

const SessionKeyBodyBytes = keyBodyLimit

const SessionCloseBodyBytes = closeBodyLimit

type SessionClosePin struct {
	PID            int
	Started        time.Time
	RootAssignment string
}

func SessionVerb(r *http.Request) (string, string, bool) { return sessionVerb(r) }

func SessionCloseRefusalWire(code, detail string, reasons []contract.CloseReason) contract.CloseRefusal {
	return httptransport.CloseRefusalWire(code, detail, reasons)
}

func WriteRootCloseReceiptRefusal(w http.ResponseWriter) { writeRootCloseReceiptRefusal(w) }

func WriteGuidanceSendRefusal(w http.ResponseWriter, err error, suffix string) {
	if suffix == "" {
		writeActionRefusal(w, err)
		return
	}
	ref, ok := err.(app.Refusal)
	if !ok {
		httptransport.WriteRefusalAboutWithSource(w, 500, "internal", err.Error(), contract.Refusal{CodegraphSuffix: suffix}, false)
		return
	}
	httptransport.WriteRefusalAboutWithSource(w, actionStatus(ref.Code), ref.Code, ref.Detail, contract.Refusal{CodegraphSuffix: suffix}, refusalDetailFixed(ref))
}

func refusalDetailFixed(ref app.Refusal) bool {
	if ref.RawDetail {
		return false
	}
	if ref.Cause == nil {
		return true
	}
	unsent, ok := ref.Cause.(terminal.Unsent)
	return ok && unsent.Why == ref.Detail
}

func actionStatus(code string) int {
	switch code {
	case "forbidden", "viewer_read_only", "cloud_commands_disabled", "unknown_sender":
		return http.StatusForbidden
	case "command_roster_unreadable", "command_clock_uncertain":
		return http.StatusServiceUnavailable
	case "session_not_found":
		return http.StatusNotFound
	case "session_unknown", "closeability_unknown", "close_inventory_unavailable":
		// Not 404. The machine did not say this is absent; it said it could not
		// see. 409 is the honest shape: try again when the reading is whole.
		return http.StatusConflict
	case "close_blocked", "close_not_proven":
		return http.StatusConflict
	case app.CloseReleaseFailed:
		// Nothing was closed, and the same decision may be pressed again:
		// 409 files no receipt, so a retry under its key runs the release anew.
		return http.StatusConflict
	case "close_nothing_there":
		// The session was gone before the close reached it. The caller's
		// reading was one moment behind the machine, and asking again against
		// a fresh one is the whole remedy.
		return http.StatusNotFound
	case "close_occupied", "close_unreadable":
		// Nothing was typed, nothing was signalled and nothing was closed:
		// what holds that terminal is not this close's to end, or could not be
		// read at all. 409, because a fresh reading is what changes the answer.
		return http.StatusConflict
	case "close_assistant_running":
		// The assistant was asked to leave, by its own word and then by a
		// signal, and did not. The terminal was left open on purpose and a
		// fresh attempt is a reasonable thing for a person to make, so this
		// is the one rung of the close whose idempotency key is handed back.
		return http.StatusConflict
	case "close_needs_a_person", "close_unconfirmed", "close_quit_refused":
		// The terminal was touched and did not finish: a question is on the
		// Mac's screen, or the close went unanswered and could still land, or
		// the quit word may have reached the composer. The Swift server's
		// status for a terminal command that did not complete, and the one
		// that keeps a retry under the same key from asking a second question
		// on the same screen.
		return http.StatusBadGateway
	case "empty_text", "bad_request":
		return http.StatusBadRequest
	case "busy":
		// The Swift app's answer when its terminal queue is full.
		return http.StatusTooManyRequests
	case "conversation_moved", "menu_moved", "menu_unreadable":
		// The question answered is not the one on the screen, or the screen
		// could not be read to say: nothing was typed, and asking again
		// against a fresh reading is the remedy.
		return http.StatusConflict
	case "session_asking":
		// A question is on the session's screen and nothing was typed: the
		// person answers it from the row's buttons, and the same send then
		// goes. 409, and not kept under the key, because a fresh reading is
		// what changes the answer.
		return http.StatusConflict
	case "input_moved", "input_behind_question", "input_unreadable":
		// An Enter for words typed and never submitted, refused before it was
		// pressed: they are not in the input line now, a question is up, or
		// the screen could not be read. Nothing was pressed.
		return http.StatusConflict
	case "pictures_unavailable":
		return http.StatusServiceUnavailable
	case app.ArchiveNoConversation:
		// Nothing was closed: the session has no conversation to resume, and
		// archiving it would be a close that says it is something else.
		return http.StatusConflict
	case app.ArchiveUnavailable:
		return http.StatusServiceUnavailable
	case app.ArchiveNotRecorded:
		// The session was closed and the row was not written. 500, which
		// sessionWriteFiled keeps, so a retry is told this rather than closing
		// a second time.
		return http.StatusInternalServerError
	case "nobody_attached":
		// The selection landed and no screen is showing it: a tmux session with
		// no client attached. 409 for the same reason the two readings above
		// are — the state, not the request, is what refused, and attaching a
		// terminal and asking again is the remedy.
		return http.StatusConflict
	case "backend_unsupported", "provider_images_unsupported":
		return http.StatusNotImplemented
	case "pictures_too_large":
		return http.StatusRequestEntityTooLarge
	case "send_unsubmitted":
		// The line was typed and Enter was held back: it is in the session's
		// input line. 502, like every write the terminal did not finish, so
		// the answer is kept and a retry under the same key is told this
		// rather than typing the line a second time.
		return http.StatusBadGateway
	case "terminal_io_failed":
		// The Swift app's status for a terminal command that did not complete.
		return http.StatusBadGateway
	}
	return http.StatusInternalServerError
}
