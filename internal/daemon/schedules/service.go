// Package schedules is the daemon's schedule feature module: the
// /v1/orchestrator/schedules routes, the Cloud webhook bind/create/export
// routes, the scheduler clock and its diagnostics pulse. It depends on the
// HTTP transport only through its exported helpers, never on *Server.
package schedules

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/schedulestore"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/schedules"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The schedule routes, as the Swift app serves them (`RemoteServer.swift`, the
// `/v1/orchestrator/schedules` cases), over this daemon's own store:
//
//	GET    /v1/orchestrator/schedules            the list
//	POST   /v1/orchestrator/schedules            make one
//	GET    /v1/orchestrator/schedules/:id        one, in full
//	PATCH  /v1/orchestrator/schedules/:id        save one (the whole file)
//	DELETE /v1/orchestrator/schedules/:id        take one away
//	POST   /v1/orchestrator/schedules/:id/run    run one now
//
// and two this daemon adds, both behind this machine's orchestrator token:
//
//	POST   /v1/orchestrator/schedule-webhooks/bind   the Cloud bind command's local half
//	GET    /v1/orchestrator/schedule-exports         every stored file, byte for byte
//
// Writes have two doors, as there: a device that may send, with an
// Idempotency-Key, or this machine's orchestrator token — which makes, changes
// and removes only a schedule that runs once (`MachineRefusal`). A session may
// carry a person's recent instruction through the second door with the run
// issued for that message; that verified run is treated as the person's act,
// and is retained as audit evidence rather than schedule-file content.

// Options configure a Service at composition time.
type Options struct {
	StateDir string
}

// Service owns one state directory's schedule book, shared by the routes and
// the clock, so the lane a manual run takes is the lane the timer takes.
type Service struct {
	dir string

	mu      sync.Mutex
	runtime daemonports.ScheduleRuntime
	book    *schedules.ScheduleBook

	pulse atomic.Pointer[schedules.Pulse]
	tick  atomic.Int64
}

// New constructs an unbound schedule Service; BindRuntime supplies the store,
// broker and person-facing callbacks once the transport Server exists.
func New(opts Options) *Service {
	return &Service{dir: opts.StateDir}
}

// BindRuntime attaches the daemon's store, broker, places, audit and
// notification callbacks. It is called once, before any request is served.
func (s *Service) BindRuntime(rt daemonports.ScheduleRuntime) {
	s.mu.Lock()
	s.runtime = rt
	s.book = nil
	s.mu.Unlock()
}

func (s *Service) rt() daemonports.ScheduleRuntime {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runtime
}

// Book returns the Service's schedule book, building it on first use.
func (s *Service) Book() *schedules.ScheduleBook {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.book != nil {
		return s.book
	}
	rt := s.runtime
	dir := s.dir
	var scheduleStore schedules.Store
	if rt.Store != nil {
		scheduleStore = schedulestore.New(rt.Store.DB())
	}
	var scheduleBroker schedules.ScheduleBroker
	var productLanguage func() string
	if rt.Broker != nil {
		if rt.Broker.Dispatch != nil {
			scheduleBroker = rt.Broker.Dispatch
		}
		if rt.Broker.Host != nil {
			productLanguage = rt.Broker.Host.ProductLanguage
		}
	}
	book := &schedules.ScheduleBook{
		Store:           scheduleStore,
		Broker:          scheduleBroker,
		ProductLanguage: productLanguage,
		Places: func(ctx context.Context) []schedules.SchedulePlace {
			if rt.Places == nil {
				return nil
			}
			return rt.Places(ctx)
		},
		IsDirectory: func(p string) bool {
			info, err := os.Stat(p)
			return err == nil && info.IsDir()
		},
		Conversations: schedules.RunConversations{
			Find:   projects.ClaudeChildConversations,
			TaskOf: projects.ClaudeChildTask,
			Recorded: func(dir, assistant, id string) bool {
				return projects.Recorded(projects.Place{Path: dir}, assistant, id)
			},
			Archived: func(assistant, id string) bool {
				return assistant == projects.AssistantCodex && projects.CodexArchived(id)
			},
		},
		DispatchEnabled: func() bool {
			v, err := nextconfig.Open(dir).Read()
			if err != nil {
				return true
			}
			if on, ok := v.Bool("orchestrator_enabled"); ok {
				return on
			}
			return true
		},
		Audit: rt.Audit,
		Notify: func(ctx context.Context, title, body, tag string) {
			// A push that could not be sent is logged by the sender; the run
			// it is about has already been decided and recorded.
			if rt.Notify != nil {
				rt.Notify(ctx, title, body, tag)
			}
		},
	}
	if rt.Store != nil {
		// Rows the interval model left behind cannot be read as schedule files.
		// Said once, so a machine that had some learns why they are gone from
		// the list rather than finding out on the morning one does not run.
		if n, err := schedulestore.New(rt.Store.DB()).LegacyScheduleRows(context.Background()); err == nil && n > 0 {
			log.Printf("schedules: %d row(s) in the retired interval-model table are not read; "+
				"remake them as schedules (docs/schedules.md)", n)
		}
	}
	s.book = book
	return book
}

// ScheduledConversation reports whether a finished scheduled run's
// conversation may resume as an ordinary Session.
func (s *Service) ScheduledConversation(ctx context.Context, dir, assistant, conversation string) bool {
	return s.Book().ScheduledConversation(ctx, dir, assistant, conversation)
}

// StaticRoutes returns the schedule route table without a bound Service.
func StaticRoutes() []httptransport.Route {
	var nilSvc *Service
	specs := nilSvc.Routes()
	out := make([]httptransport.Route, 0, len(specs))
	for _, sp := range specs {
		out = append(out, sp.Route)
	}
	return out
}

// Routes returns the schedule route specifications.
func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/schedules"}, Handle: s.schedules},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/schedules/"}, Handle: s.scheduleRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/schedule-webhooks/bind"}, Handle: s.scheduleWebhookBindRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/schedule-webhooks/create"}, Handle: s.scheduleWebhookCreateRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/schedule-exports"}, Handle: s.scheduleExportRoute},
	}
}

// RunScheduler runs the clock that fires stored templates until ctx ends. It
// is started by the daemon rather than by the first request, because a
// schedule nobody happens to visit is still due.
func (s *Service) RunScheduler(ctx context.Context) {
	tick := httptransport.SchedulerTick()
	s.tick.Store(int64(tick))
	log.Printf("scheduler ticking every %s", tick)
	schedules.Scheduler{
		Book:   s.Book(),
		Tick:   tick,
		Report: func(p schedules.Pulse) { s.pulse.Store(&p) },
	}.Run(ctx)
}

// PopulateDiagnostics is what /v1/diagnostics says about the clock.
//
// Before the first pass there is no `at`, and that absence is the honest
// answer: a daemon thirty seconds old has not had a pass yet, and reporting a
// zero timestamp would read as a pass in 1970.
func (s *Service) PopulateDiagnostics(_ context.Context, d *contract.Diagnostics) {
	out := contract.SchedulerPulse{TickSeconds: s.tick.Load() / int64(time.Second)}
	if p := s.pulse.Load(); p != nil {
		out.At = p.At.Unix()
		out.Considered = int64(p.Considered)
		out.Due = int64(p.Due)
		out.Fired = int64(p.Fired)
		out.Note = p.Note
	}
	d.Scheduler = out
}

// investigationActivator is a Cloud client that can declare a hook's
// investigation binding purpose when it activates it (cloud.ScheduleWebhookClient).
type investigationActivator interface {
	ActivateInvestigation(ctx context.Context, hookID, requestID string, expectedRevision int64) (int64, error)
}

// StartWebhooks attaches the Cloud activation method to the same book used
// by HTTP and the clock, then starts the durable claim/receipt loop.
func (s *Service) StartWebhooks(ctx context.Context, identity schedulewebhook.Identity, cloud schedulewebhook.Cloud, build string) <-chan struct{} {
	book := s.Book()
	book.Activate = cloud.Activate
	var clockLookup func(context.Context, string) (bool, error)
	if reader, ok := cloud.(interface {
		ScheduleClockManaged(context.Context, string, string) (bool, error)
	}); ok {
		clockLookup = func(ctx context.Context, hook string) (bool, error) {
			return reader.ScheduleClockManaged(ctx, identity.MachineID, hook)
		}
	}
	book.SetScheduleClockLookup(clockLookup)
	book.CreateWebhook = nil
	if creator, ok := cloud.(interface {
		Create(context.Context, string, string) (schedulewebhook.Created, error)
	}); ok {
		book.CreateWebhook = func(ctx context.Context, key string) (schedulewebhook.Created, error) {
			return creator.Create(ctx, identity.MachineID, key)
		}
	}
	book.ActivateInvestigation = nil
	if investigation, ok := cloud.(investigationActivator); ok {
		book.ActivateInvestigation = investigation.ActivateInvestigation
	}
	var deliveryStore schedules.WebhookDeliveryStore
	if st := s.rt().Store; st != nil {
		deliveryStore = schedulestore.New(st.DB())
	}
	runtime := &schedules.ScheduleWebhookRuntime{
		Cloud: cloud, Identity: identity, Store: deliveryStore, Book: book, Build: build,
		Log: func(format string, args ...any) { log.Printf(format, args...) },
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.Run(ctx)
	}()
	log.Printf("schedule webhooks: delivery poller started")
	return done
}

func writeScheduleReply(w http.ResponseWriter, reply schedules.ScheduleReply) {
	if reply.OK() {
		httptransport.WriteJSON(w, reply.Body)
		return
	}
	if reply.Extra != nil {
		// A broker refusal, carried whole: the same envelope, with what it
		// says about the blocking task or the retry inside `error`.
		httptransport.WriteBrokerRefusal(w, model.Refusal{
			Status: reply.Status, Code: reply.Code, Message: reply.Message, RawMessage: reply.RawMessage, Extra: reply.Extra})
		return
	}
	if reply.RawMessage {
		httptransport.WriteRawAuthRefusal(w, reply.Status, reply.Code, reply.Message)
	} else {
		httptransport.WriteAuthRefusal(w, reply.Status, reply.Code, reply.Message)
	}
}

// scheduleRaw is the bytes a schedule write sent, read once: they are part of
// what its Idempotency-Key names, so the receipt and the parser must see the
// same request rather than two reads of one body.
func scheduleRaw(r *http.Request) []byte {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, capacity.ScheduleBodyBytes))
	if err != nil {
		return nil
	}
	return raw
}

// scheduleBody is those bytes as a JSON object with exact numbers. Bytes that
// are not one are an empty object, as the Swift route reads them: the parser
// then says which field is missing, in its own sentence.
func scheduleBody(raw []byte) map[string]any {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var body map[string]any
	if dec.Decode(&body) != nil || body == nil {
		return map[string]any{}
	}
	return body
}

// schedules is the list and the create.
func (s *Service) schedules(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		rows, err := s.Book().List(r.Context())
		if err != nil {
			httptransport.WriteAuthRefusal(w, http.StatusInternalServerError, "store_unreadable", "The schedules could not be read.")
			return
		}
		httptransport.WriteJSON(w, map[string]any{"schedules": rows, "at": time.Now().Unix()})
	case http.MethodPost:
		// Not cancelled with the request: a phone that drops between the write
		// and its read-back must not leave a schedule the answer says was removed.
		ctx := context.WithoutCancel(r.Context())
		s.scheduleWriting(w, r, true, func(authority schedules.ScheduleAuthority, body map[string]any) schedules.ScheduleReply {
			return s.Book().Create(ctx, body, authority)
		})
	default:
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "No such route")
	}
}

// scheduleRoute is everything under one schedule id.
func (s *Service) scheduleRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/orchestrator/schedules/")
	run := strings.HasSuffix(rest, "/run")
	id := httptransport.DecodeSegment(strings.TrimSuffix(rest, "/run"))
	book := s.Book()
	ctx := context.WithoutCancel(r.Context())
	switch {
	case run && r.Method == http.MethodPost:
		// A manual run through this machine's token needs no key, as there;
		// a device's does.
		s.scheduleWriting(w, r, !httptransport.MachineAuthed(r),
			func(_ schedules.ScheduleAuthority, body map[string]any) schedules.ScheduleReply {
				if len(body) == 0 {
					return book.Run(ctx, id)
				}
				force, ok := body["force"].(bool)
				if len(body) != 1 || !ok || !force {
					return schedules.ScheduleReply{Status: http.StatusBadRequest, Code: "bad_request",
						Message: "A manual run reads only force: true."}
				}
				return book.RunForced(ctx, id)
			})
	case run:
		httptransport.WriteAuthRefusal(w, http.StatusNotFound, "not_found", "No such route")
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		record, ok, err := book.Detail(r.Context(), id)
		if err != nil {
			httptransport.WriteAuthRefusal(w, http.StatusInternalServerError, "store_unreadable", "The schedule could not be read.")
			return
		}
		if !ok {
			httptransport.WriteAuthRefusal(w, http.StatusNotFound, "not_found", "No schedule named that")
			return
		}
		httptransport.WriteJSON(w, map[string]any{"schedule": record})
	case r.Method == http.MethodPatch:
		s.scheduleWriting(w, r, true, func(authority schedules.ScheduleAuthority, body map[string]any) schedules.ScheduleReply {
			return book.Update(ctx, id, body, authority)
		})
	case r.Method == http.MethodDelete:
		s.scheduleWriting(w, r, true, func(authority schedules.ScheduleAuthority, _ map[string]any) schedules.ScheduleReply {
			return book.Delete(ctx, id, authority)
		})
	default:
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "No such route")
	}
}

// scopeSchedules is the receipt scope of a schedule write.
const scopeSchedules = "schedules"

// scheduleWriteFiled is which answers a key keeps. `429` and anything from
// five hundred up are not filed — they are facts about this moment, not about
// the request, and filing them would refuse the retry they ask for.
func scheduleWriteFiled(status int) bool {
	return status != http.StatusTooManyRequests && status < 500
}

// scheduleWriting is `schedulingWrite`: this machine's token, or a device that
// may send; the key; and the first answer to that key, for the whole of the
// key's window.
//
// **The answer is filed in the store's receipts, not in this process** (D03,
// G15). It used to be a map here for ten minutes, which is the wrong half of
// the problem: the moment a caller is least sure a schedule was made is after
// the daemon restarted under it, and that map was gone. Across Clawdline Cloud
// it is worse again — the answer can be lost after this Mac wrote the file,
// and "try again" was then a second schedule with a second id. So a key names
// one request, and a request is a method, a route and the exact body; a retry
// under it is answered with the first answer, and the same key with another
// body is refused. It is the spelling a session's writes already have
// (actions.go), which is the point: one idempotency, not three.
func (s *Service) scheduleWriting(w http.ResponseWriter, r *http.Request, needKey bool,
	answer func(authority schedules.ScheduleAuthority, body map[string]any) schedules.ScheduleReply) {
	machine := httptransport.MachineAuthed(r)
	if !machine && !httptransport.MaySend(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "This device may read, and not send.")
		return
	}
	raw := scheduleRaw(r)
	run := func(w http.ResponseWriter) {
		body := scheduleBody(raw)
		authority, refusal := s.scheduleAuthority(r.Context(), machine, body)
		if refusal != nil {
			writeScheduleReply(w, *refusal)
			return
		}
		writeScheduleReply(w, answer(authority, body))
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || s.rt().Store == nil {
		if needKey {
			httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "That needs an Idempotency-Key header.")
			return
		}
		run(w)
		return
	}
	who := httptransport.ActorOf(r)
	if machine {
		who = "orchestrator"
	}
	k := receipt.Key{Scope: scopeSchedules, Actor: who, Key: key}
	daemonports.WriteReceipted(s.rt().Store.Tasks.Receipts, w, r, k, httptransport.RequestDigest([]byte(r.Method), []byte(httptransport.RoutePath(r)), raw),
		scheduleWriteFiled, run)
}

// scheduleAuthority turns a person's recent message into the same authority
// their paired device has for this one schedule write. The run is issued only
// after Clawdline typed that person's message into the named conversation;
// checking both ids binds the write to the conversation that received it.
// This is an auditable relay, not caller authentication: the orchestrator
// credential remains machine-wide. Without these two fields the existing
// machine-only rule is unchanged, including its once-only allowance.
func (s *Service) scheduleAuthority(ctx context.Context, machine bool, body map[string]any) (schedules.ScheduleAuthority, *schedules.ScheduleReply) {
	authority := schedules.ScheduleAuthority{Machine: machine}
	if !machine {
		return authority, nil
	}
	viaRaw, hasVia := body["via"]
	sessionRaw, hasSession := body["session_id"]
	if !hasVia && !hasSession {
		return authority, nil
	}
	via, viaOK := viaRaw.(map[string]any)
	runID, runOK := via["run"].(string)
	sessionID, sessionOK := sessionRaw.(string)
	if !hasVia || !hasSession || !viaOK || len(via) != 1 || !runOK || strings.TrimSpace(runID) == "" ||
		!sessionOK || strings.TrimSpace(sessionID) == "" {
		r := schedules.ScheduleReply{Status: http.StatusBadRequest, Code: "invalid_user_authorization",
			Message: `A session carries the person's instruction as {"session_id":"<conversation>","via":{"run":"<run>"}}.`}
		return authority, &r
	}
	run, err := s.relayRun(ctx, runID)
	if err != nil {
		if refusal, ok := err.(*app.WorkError); ok {
			r := schedules.ScheduleReply{Status: refusal.Status, Code: refusal.Code, Message: refusal.Message}
			return authority, &r
		}
		r := schedules.ScheduleReply{Status: http.StatusServiceUnavailable, Code: "store_unavailable",
			Message: "The run could not be read; nothing was done. Retry."}
		return authority, &r
	}
	if run == nil || run.Session != sessionID {
		r := schedules.ScheduleReply{Status: http.StatusForbidden, Code: "run_other_session",
			Message: "That run and session_id do not name the same conversation; the schedule write was not authorized."}
		return authority, &r
	}
	delete(body, "via")
	delete(body, "session_id")
	return schedules.ScheduleAuthority{Run: run.ID, Session: sessionID}, nil
}

// scheduleWebhookBindRoute is the local half of the Cloud's
// `schedule-webhook-bind-v1` command. The Swift app answers that command in
// process; this daemon's Cloud line reaches local capabilities through routes,
// so the command's own route name (`CloudLocalRoute`) is served here. The
// command arrives the way every Cloud write does, as a paired device that may
// send (`X-Clawdline-Actor: device`), so that device is let in beside this
// machine's own token: binding a hook is the person's act, like making the
// schedule it names.
func (s *Service) scheduleWebhookBindRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "No such route")
		return
	}
	if !httptransport.MachineAuthed(r) && !httptransport.MaySend(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "That needs a device that may send, or the orchestrator token.")
		return
	}
	body := scheduleBody(scheduleRaw(r))
	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	requestID, _ := body["request_id"].(string)
	hookID, _ := body["hook_id"].(string)
	scheduleID, _ := body["schedule_id"].(string)
	var replace *string
	replaceRaw, hasReplace := body["replace_hook_id"]
	if v, ok := replaceRaw.(string); ok {
		replace = &v
	}
	// `hook_revision` is optional: the revision a moved hook is at. Without
	// it the hook is new, at 0, which is every bind before moves existed.
	var revision *int64
	revisionRaw, hasRevision := body["hook_revision"]
	if n, ok := revisionRaw.(json.Number); ok {
		if v, err := strconv.ParseInt(n.String(), 10, 64); err == nil && v >= 0 {
			revision = &v
		}
	}
	shape := "hook_id,replace_hook_id,request_id,schedule_id"
	if hasRevision {
		shape = "hook_id,hook_revision,replace_hook_id,request_id,schedule_id"
	}
	if strings.Join(keys, ",") != shape || requestID == "" ||
		hookID == "" || scheduleID == "" || !hasReplace || (replaceRaw != nil && replace == nil) ||
		(hasRevision && revision == nil) {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "Could not read that request")
		return
	}
	status, answer := s.Book().BindWebhook(r.Context(), requestID, hookID, scheduleID, replace, revision, "local")
	if status >= 400 {
		httptransport.MarkRefusalCode(w, httptransport.ExtractRefusalCode(answer))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(answer)
}

// scheduleExportRoute is every stored schedule file, byte for byte.
func (s *Service) scheduleExportRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "No such route")
		return
	}
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "That needs the orchestrator token.")
		return
	}
	files, err := s.Book().Export(r.Context())
	if err != nil {
		httptransport.WriteAuthRefusal(w, http.StatusInternalServerError, "store_unreadable", "The schedules could not be read.")
		return
	}
	httptransport.WriteJSON(w, map[string]any{"files": files, "at": time.Now().Unix()})
}

// relayRun is the run a session's relay names, found and checked as a
// relay's run. Its refusals are the board's (*app.WorkError).
func (s *Service) relayRun(ctx context.Context, id string) (*work.Run, error) {
	rt := s.rt()
	if rt.RelayRun != nil {
		return rt.RelayRun(ctx, id)
	}
	if id == "" {
		return nil, nil
	}
	if rt.Store == nil {
		return nil, &app.WorkError{Status: http.StatusServiceUnavailable, Code: "store_unavailable",
			Message: "This daemon keeps no runs."}
	}
	run, err := (&app.Runs{Store: rt.Store}).Relay(ctx, id)
	if err != nil {
		return nil, err
	}
	return &run, nil
}
