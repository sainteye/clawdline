package sessions

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/openrouter"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
	personas "github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Starting a session in a place, and picking a recorded one back up — the
// Swift app's three routes under /v1/places/, with its rules:
//
//   - The body is never read. The place, the assistant, the model and the
//     conversation are all path segments, each resolved against something this
//     machine built or a closed list, so there is nowhere on these routes a
//     directory or a command could be written.
//   - Reading what has been said in a place is read-level. Starting and
//     resuming need a device that may send, and an Idempotency-Key: a retried
//     POST must not be a second tab.
//   - Opening a terminal is serialised, and the queue in front of it is
//     bounded; a request that finds it full is told so rather than waiting
//     behind an unbounded line of Apple Events.

// pastTitles remembers each transcript's title against its size and time, as
// the session list's own reader does.
var pastTitles = transcript.NewTitles()

// placeRoute answers everything under /v1/places/.
func (s *sessionCore) ServePlace(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/places/")
	var parts []string
	for _, p := range strings.Split(raw, "/") {
		v, err := url.PathUnescape(p)
		if err != nil {
			daemonports.WritePlaceRefusal(w, http.StatusNotFound, "not_found", "No such route", "")
			return
		}
		parts = append(parts, v)
	}
	if len(parts) < 2 || parts[0] == "" {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	// `…/as/<persona>` ends a start or a resume that names its assistant:
	// the persona is a path segment like every other input here, resolved
	// against the closed catalog, and so part of the idempotency digest.
	// `as` is recognised only as the second-to-last segment of a route long
	// enough to name the assistant, so `/start/claude/as` is still a model
	// called "as", and still refused.
	persona := ""
	if n := len(parts); r.Method == http.MethodPost && n >= 5 && parts[n-2] == "as" &&
		(parts[1] == "start" && n <= 6 || parts[1] == "resume" && n == 6) {
		persona, parts = parts[n-1], parts[:n-2]
		_, builtin := personas.Known(persona)
		if !builtin && !squad.ValidCustomID(persona) {
			daemonports.WritePlaceRefusal(w, http.StatusBadRequest, "unknown_persona",
				"No persona named that. GET /v1/personas lists the ones this machine has.", "")
			return
		}
	}
	switch {
	case r.Method == http.MethodPost && parts[1] == "start" && len(parts) <= 4:
		assistant := projects.AssistantClaude
		if len(parts) >= 3 {
			assistant = parts[2]
		}
		if !projects.KnownAssistant(assistant) {
			daemonports.WritePlaceRefusal(w, http.StatusNotFound, "not_found", "No assistant named that", "")
			return
		}
		model := ""
		if len(parts) == 4 {
			model = parts[3]
			// The launch policy's slug, the same gate Settings and the Board's
			// launches use, for every assistant; `as` stays the persona marker.
			_, valid := projects.ModelName(model)
			if !valid || model == "as" {
				daemonports.WritePlaceRefusal(w, http.StatusNotFound, "not_found", "No model named that", "")
				return
			}
		}
		s.writing(w, r, func(w http.ResponseWriter) { s.startPlace(w, r, parts[0], assistant, model, persona) })
	case r.Method == http.MethodPost && parts[1] == "resume" && (len(parts) == 3 || len(parts) == 4):
		assistant, conversation := projects.AssistantClaude, parts[2]
		if len(parts) == 4 {
			assistant, conversation = parts[2], parts[3]
			if !projects.KnownAssistant(assistant) {
				daemonports.WritePlaceRefusal(w, http.StatusNotFound, "not_found", "No such route", "")
				return
			}
		}
		s.writing(w, r, func(w http.ResponseWriter) { s.resumePlace(w, r, parts[0], assistant, conversation, persona) })
	case r.Method == http.MethodGet && parts[1] == "sessions" && (len(parts) == 2 || len(parts) == 3):
		assistant := projects.AssistantClaude
		if len(parts) == 3 {
			assistant = parts[2]
			if !projects.KnownAssistant(assistant) {
				daemonports.WritePlaceRefusal(w, http.StatusNotFound, "not_found", "No such route", "")
				return
			}
		}
		s.pastRoute(w, r, parts[0], assistant)
	default:
		httptransport.WriteNoSuchRoute(w, r)
	}
}

// writing is RemoteServer.writing for these routes: a device that may send, a
// key, and the first answer to that key for the key's window (D03). A second
// request with a key still being answered waits for that answer rather than
// opening its own tab.
func (s *sessionCore) writing(w http.ResponseWriter, r *http.Request, body func(http.ResponseWriter)) {
	if !httptransport.MaySend(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "This device may read, and not send.")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "That needs an Idempotency-Key header.")
		return
	}
	// **The key names one request, and a request is a method and a route.**
	// A key is the caller's word for "this thing I am asking for once"; the
	// same word for `POST /v1/places/A/start` and for
	// `POST /v1/places/B/resume/<id>` is two different askings, and answering
	// the second with the first's body is a session that never opened
	// reported as one that did. So the route is the request's digest, and a
	// key reused for another route is refused rather than answered (D03).
	//
	// The answer is filed in the store's receipts, not in this process: a
	// retry after a restart must not open a second tab (G15).
	k := receipt.Key{Scope: httptransport.ScopePlaces, Actor: httptransport.ActorOf(r), Key: key}
	daemonports.WriteReceipted(s.runtime.Store.Tasks.Receipts, w, r, k, httptransport.RequestDigest([]byte(r.Method), []byte(httptransport.RoutePath(r))),
		// A full queue is a fact about this moment, not about the request,
		// and filing it would refuse the same key's retry.
		func(status int) bool { return status != http.StatusTooManyRequests },
		body)
	log.Printf("remote: %s %s by %s", r.Method, httptransport.RoutePath(r), httptransport.ActorOf(r))
}

func (s *sessionCore) startPlace(w http.ResponseWriter, r *http.Request, id, assistant, model, persona string) {
	if projects.OwnedAssistant(assistant) && s.ownedHost(session.Assistant(assistant)) == nil {
		daemonports.RefuseOwnedFoundation(w, assistant)
		return
	}
	if id == projects.MachinePlaceID {
		if model != "" || persona != "" {
			daemonports.WritePlaceRefusal(w, http.StatusBadRequest, "machine_start_options_unsupported",
				"A machine Session uses the configured default model and no Project persona.", "")
			return
		}
		s.runtime.Core.StartCoordinator(w, r, assistant)
		return
	}
	release, ok := daemonports.AdmitOpening(w, r)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	place, ok := s.runtime.Core.RegisteredPlaceForStart(id)
	var reading startReading
	if !ok {
		reading = s.readForStart(ctx)
	}
	starter := s.starter(reading)
	if !ok {
		place, ok = starter.Place(ctx, id)
	}
	if !ok {
		log.Printf("audit place.start place=%.64s ok=0 why=not_found", id)
		daemonports.WritePlaceRefusal(w, http.StatusNotFound, "not_found", "No place named that", "")
		return
	}
	if projects.OwnedAssistant(assistant) {
		ag := s.runtime.Core.OwnedStart
		model = ag.OwnedModel(starter, model, assistant)
		made, err := ag.OpenOwnedAssistant(ctx, starter, place, persona, model, nil, assistant)
		if err != nil {
			refusal := ag.OwnedStartRefusal(assistant, err)
			daemonports.WritePlaceRefusal(w, refusal.Status, refusal.Code, refusal.Message, refusal.App)
			return
		}
		httptransport.WriteJSON(w, contract.PlaceStarted{OK: true, ID: made.ID, Backend: contract.BackendOwned, Assistant: assistant, Model: model, Persona: made.Persona, Place: place.ID, CWD: place.Path, At: time.Now().Unix()})
		if ready := s.lists().startConfirmed(made.ID); ready != nil {
			go ready()
		}
		return
	}
	selection := model
	if selection == "" && starter.DefaultModel != nil {
		selection = starter.DefaultModel(assistant)
	}
	_, viaRouter := modelcatalog.RouterChoice(selection)
	viaRouter = viaRouter && assistant == projects.AssistantCodex
	if viaRouter && !openrouter.Ready(config.Dir()) {
		daemonports.WritePlaceRefusal(w, http.StatusConflict, "openrouter_key_missing", "Set the OpenRouter API key in Settings before starting this model.", "")
		return
	}
	if !viaRouter && s.assistantNeedsSignIn(ctx, assistant) {
		name := "Claude Code"
		if assistant == projects.AssistantCodex {
			name = "Codex"
		}
		daemonports.WritePlaceRefusal(w, http.StatusConflict, "assistant_sign_in_required",
			name+" is installed but not signed in. Sign in on this machine, then retry this Session.", name)
		return
	}
	made, err := starter.Start(ctx, place, assistant, model, "", persona)
	if err != nil {
		code := daemonports.WriteSessionStartRefusal(w, err)
		log.Printf("audit place.start place=%s cwd=%q assistant=%s persona=%s ok=0 why=%s",
			place.ID, place.Path, assistant, persona, code)
		return
	}
	log.Printf("audit place.start place=%s cwd=%q assistant=%s persona=%s ok=1 id=%s",
		place.ID, place.Path, assistant, persona, made.ID)
	isTmux := made.Backend == string(session.BackendTmux)
	if isTmux {
		s.onTmuxOpened(made.ID)
	}
	httptransport.WriteJSON(w, contract.PlaceStarted{OK: true, ID: made.ID, Backend: contract.Backend(made.Backend),
		Assistant: assistant, Model: made.Model, Persona: persona, Place: place.ID, CWD: place.Path, Attach: made.Attach,
		At: time.Now().Unix()})
	ready := s.lists().startConfirmed(made.ID)
	if isTmux {
		s.screens.ObserveTmuxLaunch(made.ID, session.Assistant(assistant), ready)
	}
}

// A known signed-out CLI needs a guided retry before opening its tmux pane.
// Unknown answers from older CLIs are left to the regular start path.
func assistantNeedsSignIn(parent context.Context, assistant string) bool {
	if projects.OwnedAssistant(assistant) || assistantHasDirectCredentials(assistant) {
		return false // Auth remains unknown; never probe Claude instead.
	}
	path, _ := resolveAssistantBinary(assistant)
	if path == "" {
		return false
	}
	needs, _ := probeAssistantSignIn(parent, assistant, path)
	return needs
}

func (s *sessionCore) resumePlace(w http.ResponseWriter, r *http.Request, id, assistant, conversation, persona string) {
	if projects.OwnedAssistant(assistant) {
		s.runtime.Core.ResumeOwnedAssistant(w, r, id, conversation, persona, assistant)
		return
	}
	release, ok := daemonports.AdmitOpening(w, r)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	place, ok := s.runtime.Core.RegisteredPlaceForStart(id)
	var reading startReading
	if !ok {
		reading = s.readForStart(ctx)
	}
	starter := s.starter(reading)
	if !ok {
		place, ok = starter.Place(ctx, id)
	}
	if !ok {
		log.Printf("audit place.resume place=%.64s ok=0 why=not_found", id)
		daemonports.WritePlaceRefusal(w, http.StatusNotFound, "not_found", "No place named that", "")
		return
	}
	made, err := starter.Resume(ctx, place, conversation, assistant, persona)
	var refusal app.StartRefusal
	if errors.As(err, &refusal) && refusal.Code == "not_found" &&
		s.runtime.Core.ScheduledConversation(ctx, place.Path, assistant, conversation) {
		// Not on the project's own history, which leaves scheduled children
		// out: a finished scheduled run's conversation, proved by its run
		// (app/schedules/schedule_resume.go), resumes as an ordinary Session. One its
		// schedule archived in Codex is unarchived first: Codex refuses to
		// resume an archived conversation.
		if assistant == projects.AssistantCodex && projects.CodexArchived(conversation) {
			if uerr := projects.CodexUnarchive(ctx, conversation); uerr != nil {
				log.Printf("audit place.resume place=%s assistant=%s session=%.64s ok=0 why=unarchive_failed err=%v",
					place.ID, assistant, conversation, uerr)
				daemonports.WritePlaceRefusal(w, http.StatusServiceUnavailable, "codex_unavailable",
					"Codex could not bring this archived conversation back. Retry the request.", "")
				return
			}
			log.Printf("audit place.resume place=%s assistant=%s session=%.64s unarchived=1", place.ID, assistant, conversation)
		}
		made, err = starter.Start(ctx, place, assistant, "", conversation, persona)
	}
	if err != nil {
		code := daemonports.WriteSessionStartRefusal(w, err)
		log.Printf("audit place.resume place=%s cwd=%q assistant=%s session=%.64s persona=%s ok=0 why=%s",
			place.ID, place.Path, assistant, conversation, persona, code)
		return
	}
	log.Printf("audit place.resume place=%s cwd=%q assistant=%s session=%s persona=%s ok=1 id=%s",
		place.ID, place.Path, assistant, conversation, persona, made.ID)
	isTmux := made.Backend == string(session.BackendTmux)
	if isTmux {
		s.onTmuxOpened(made.ID)
	}
	httptransport.WriteJSON(w, contract.PlaceResumed{OK: true, ID: made.ID, Backend: contract.Backend(made.Backend),
		Assistant: assistant, Persona: persona, Place: place.ID, CWD: place.Path, Session: conversation,
		Attach: made.Attach, At: time.Now().Unix()})
	ready := s.lists().startConfirmed(made.ID)
	if isTmux {
		s.screens.ObserveTmuxLaunch(made.ID, session.Assistant(assistant), ready)
	}
}

func (s *sessionCore) pastRoute(w http.ResponseWriter, r *http.Request, id, assistant string) {
	if projects.OwnedAssistant(assistant) && s.ownedHost(session.Assistant(assistant)) == nil {
		daemonports.RefuseOwnedFoundation(w, assistant)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	reading := s.readForStart(ctx)
	starter := s.starter(reading)
	place, ok := starter.Place(ctx, id)
	if !ok {
		daemonports.WritePlaceRefusal(w, http.StatusNotFound, "not_found", "No place named that", "")
		return
	}
	// One more than is sent, so the answer can say whether there were more.
	const limit = 200
	if projects.OwnedAssistant(assistant) {
		s.runtime.Core.PastOwnedAssistant(w, r, ctx, place, limit, assistant)
		return
	}
	var found []projects.Past
	next := ""
	if assistant == projects.AssistantCodex {
		var err error
		snapshot := s.withOwnSessionTitles(ownrecords.Snapshot{}, time.Now())
		found, next, err = projects.CodexPastPage(ctx, place, reading.openCodex, projects.PastTitles{
			Manual: func(id, custom string) string {
				return manualConversationTitle(snapshot.Titles, id, custom)
			},
			Orchestrator: func(id string) string {
				titles, _ := s.runtime.Core.BoardTitles(ctx, place.Path, assistant, []string{id}, nil)
				return titles[id].Label
			},
		}, r.URL.Query().Get("cursor"))
		if err != nil {
			log.Printf("places: codex history page for %s: %v", place.ID, err)
			daemonports.WritePlaceRefusal(w, http.StatusServiceUnavailable, "codex_unavailable", "Codex history could not be read. Retry the request.", "")
			return
		}
	} else {
		found = s.past(ctx, place, assistant, reading, limit+1)
	}
	out := contract.PastSessionList{At: time.Now().Unix(), Place: place.ID, Assistant: assistant,
		More: len(found) > limit || next != "", NextCursor: next, Sessions: []contract.PastSession{}}
	if len(found) > limit {
		found = found[:limit]
	}
	for _, p := range found {
		out.Sessions = append(out.Sessions, contract.PastSession{ID: p.ID, Title: p.Title,
			At: p.At.Unix(), Live: p.Live})
	}
	httptransport.WriteJSON(w, out)
}
