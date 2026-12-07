package sessions

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// sessionKey answers POST /v1/sessions/{id}/key: one key for the menu on a
// session's screen. The caller has already passed the send permission.
//
// **The key is parsed before the session is looked up.** Not for secrecy — a
// well-formed key still tells you whether a session exists — but because the
// allowlist is what this route is for, and a check that runs after two other
// steps is a check somebody will later move.
//
// **`expect` is the question the answer was chosen for** (app.Actions.Key):
// given, the key is typed only at that question, and refused with nothing
// typed at any other.
func (s *Service) Key(ctx context.Context, w http.ResponseWriter, id string, raw []byte) {
	var body contract.KeyRequest
	if err := json.Unmarshal(raw, &body); err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body is not a key")
		return
	}
	// Enter on a send that was typed and never submitted: pressed only at the
	// words it names (app.SubmitTyped), never at a menu.
	if body.Key == app.KeyEnter {
		if body.Expect != "" {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request",
				"enter submits typed words and answers no question; it names no expect.")
			return
		}
		if _, err := s.runtime.SubmitTyped(ctx, id, body.Typed); err != nil {
			daemonports.WriteActionRefusal(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.ActionResult{OK: true, ID: id, Action: "keyed"})
		return
	}
	if _, _, ok := app.KeyName(body.Key); !ok {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request",
			`key must be "1"…"9", "tab", "shift+tab" or "submit".`)
		return
	}
	if body.Expect != "" && !session.ValidFingerprint(body.Expect) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request",
			"expect must be the fingerprint of the question being answered.")
		return
	}
	sent, err := s.runtime.Key(ctx, id, body.Key, body.Expect)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	action := "keyed"
	if sent.Backend == session.BackendClaudeRemote {
		action = "accepted"
	}
	httptransport.WriteJSON(w, contract.ActionResult{OK: true, ID: id, Action: action})
}
