package orchestratorhttp

import (
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Runs: the proof that a person said something to a session (design-decisions
// U4; internal/app/runs.go, internal/domain/work/runs.go).
//
//	POST /v1/sessions/{id}/send                      a person's message; issues its run
//	GET  /v1/orchestrator/sessions/{session}/run     the run of the newest message a person sent that session
//
// A run is issued by the send route alone — the one route a person's device,
// and never the orchestrator credential, may type into a session with
// (maySend) — once the bytes are typed. A session relays the person's words
// to the board, a proposal or a decision by naming it: {"via":{"run":"…"}}.
// The relay is refused, by name, when the run was never issued
// (run_unknown), is more than a day old (run_expired), was a message to a
// different session than the proposal or decision it answers
// (run_other_session), or was sent before that question was put
// (run_before_question). It is checked inside the write, after the request's
// receipt is claimed, so a retry of an answered relay is its stored answer.
// Before runs had an issuer a relay named any string of the right letters;
// such a relay is now refused as run_unknown, and the moves it wrote before
// stay as they were written.
//
// What a run does not prove is which session relays it: the orchestrator
// credential is the whole machine's, and the session route below answers
// whoever holds it (internal/domain/work/runs.go).

type runWire struct {
	ID         string `json:"id"`
	SessionID  string `json:"session_id"`
	TerminalID string `json:"terminal_id"`
	Assistant  string `json:"assistant,omitempty"`
	Principal  string `json:"principal"`
	At         int64  `json:"at"`
	// RelayUntil is when this run stops carrying a relay (work.RelayWindow).
	RelayUntil int64 `json:"relay_until"`
	// Excerpt is the start of what the person said; absent on older runs.
	Excerpt string `json:"excerpt,omitempty"`
}

type runOneWire struct {
	OK  bool    `json:"ok"`
	Run runWire `json:"run"`
}

func runOf(r work.Run) runWire {
	return runWire{ID: r.ID, SessionID: r.Session, TerminalID: r.Terminal, Assistant: r.Assistant,
		Principal: r.Principal, At: r.At.Unix(), RelayUntil: r.At.Add(work.RelayWindow).Unix(), Excerpt: r.Excerpt}
}

// sessionRun is GET /v1/orchestrator/sessions/{session}/run: the run a
// session relays its person's newest message under. The session is named by
// its conversation id — the root.session_id a dispatch sends — or its
// terminal id.
func (s *Service) sessionRun(w http.ResponseWriter, r *http.Request, id string) {
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "A session reads its run with the orchestrator token.")
		return
	}
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "A run is read with GET.")
		return
	}
	id = strings.TrimSpace(id)
	runs := s.snapshot().Runs
	if id == "" || runs == nil {
		httptransport.WriteRefusal(w, http.StatusNotFound, "not_found", "No such session.")
		return
	}
	run, ok, err := runs.Latest(r.Context(), id)
	switch {
	case err != nil:
		w.Header().Set("Retry-After", "1")
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The runs could not be read.")
	case !ok:
		httptransport.WriteRefusal(w, http.StatusNotFound, "no_run",
			"Nobody has sent this session a message through Clawdline, so it has no run to relay a person's words under. "+
				"A person typing straight into the terminal is not a run; ask them to answer in Clawdline.")
	default:
		httptransport.WriteJSON(w, runOneWire{OK: true, Run: runOf(run)})
	}
}
