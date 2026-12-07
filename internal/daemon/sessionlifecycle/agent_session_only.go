package sessionlifecycle

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// RefuseOrdinaryShell answers 409 not_an_agent_session, and true, when the
// session named by `/v1/sessions/{id}/…` is a terminal running an ordinary
// shell rather than Claude or Codex.
//
// The list has only ever shown assistants (sessions.go), but every route below
// an id resolved it against the whole inventory, which holds every tmux pane
// and iTerm2 session: a device that may send could type a command into a
// person's bash, and a read-only one could read the Git diff of the directory
// that bash sat in. So the rule is asked where the routes are dispatched —
// the `/v1/sessions/` handler and the raw document route, which answers in front of
// the mux — rather than route by route, where the next route would be the one
// that forgot.
//
// Only a row that is there and is not an assistant is refused. A reading that
// cannot say (`session_unknown`), or that proves the id absent, is left to the
// route, which answers it as it did before this existed: unseen is never
// called a shell.
//
// The broker's own typing (orchestrator_wiring.go) goes through app.Actions and
// never through here: a child's pane runs its shell for the first seconds
// before claude replaces it, and the briefing has to reach it.
func (s *Service) RefuseOrdinaryShell(w http.ResponseWriter, r *http.Request) bool {
	rest, _ := strings.CutPrefix(httptransport.RoutePath(r), "/v1/sessions/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" {
		return false
	}
	id := httptransport.DecodeSegment(parts[0])
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	// A read may use the row the list already showed, as the reads themselves
	// do (Actions.FindForRead); anything else is about to act on the terminal
	// and asks a reading taken now, as the action will.
	actions := s.runtime.Actions()
	var err error
	var assistant bool
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		item, readErr := actions.FindForRead(ctx, id)
		if ref, ok := readErr.(app.Refusal); ok && ref.Code == "session_unknown" {
			item, readErr = actions.Find(ctx, id)
		}
		assistant, err = item.IsAssistant(), readErr
	} else {
		inv := actions.FreshReading(ctx)
		*r = *r.WithContext(app.WithRequestReading(r.Context(), inv))
		item, findErr := actions.Find(r.Context(), id)
		// A pane this daemon launched moments ago is still its login shell;
		// the write waits for the assistant instead (launch_hold.go).
		wasAssistant := findErr == nil && item.IsAssistant()
		item, findErr = s.awaitLaunchedAssistant(ctx, actions, id, item, findErr)
		if !wasAssistant && findErr == nil && item.IsAssistant() {
			*r = *r.WithContext(app.WithoutRequestReading(r.Context()))
		}
		assistant, err = item.IsAssistant(), findErr
	}
	if err != nil || assistant {
		return false
	}
	httptransport.WriteRefusal(w, http.StatusConflict, "not_an_agent_session",
		"That terminal is running an ordinary shell, not Claude or Codex, so it is not a Session here.")
	return true
}
