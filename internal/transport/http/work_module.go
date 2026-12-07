package http

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// WorkBroker is the live Session and task behavior used by the work HTTP module.
type WorkBroker interface {
	RootAssignmentByID(context.Context, string) (orchestrator.RootAssignment, error)
	SessionTodos(context.Context, string, orchestrator.TodoFilter, string) (orchestrator.TodoPage, error)
	Record(context.Context, string) (orchestrator.Record, string, error)
	Authenticate(context.Context, string, string) (orchestrator.Record, string, error)
	NoticeSeen(context.Context, string, string)
	BindWork(context.Context, string, string, string) error
	LiveCaller(context.Context, string) (session.Session, error)
	WhoAmI(context.Context, string) (orchestrator.Identity, error)
	RunEffects(context.Context, []int64)
}

// WorkRuntime supplies the shared state and callbacks the extracted work routes use.
type WorkRuntime struct {
	Store              *store.Store
	Board              *app.WorkBoard
	Broker             WorkBroker
	Reading            func(context.Context) session.Inventory
	FindSession        func(context.Context, string) (session.Session, error)
	FindSessionForRead func(context.Context, string) (session.Session, error)
	RelayRun           func(context.Context, string) (*work.Run, error)
	ProductLanguage    func() string
	PushEnabled        func() bool
	PushDecision       func(context.Context, string, string, string) (int, int, error)
	DecisionClosed     func(context.Context, app.DecisionClosure)
	WaitingWorkUnits   func() int
	CloudMachineID     func() string
	SecretPending      func(string, string) bool
	SubmitSecret       func(http.ResponseWriter, *http.Request, string, string, string)
	ClaimSecret        func(http.ResponseWriter, *http.Request, string)
}

// WorkV2Hooks connects transport-owned dispatchers and read models to the work module.
type WorkV2Hooks struct {
	BoardTitles             func(context.Context, string, string, []string, []orchestrator.RootAssignment) (map[string]ownrecords.BoardTitle, error)
	OwnBoardTitles          func(context.Context, []ownrecords.Live, []orchestrator.RootAssignment) []ownrecords.BoardTitle
	SessionTodos            func(http.ResponseWriter, *http.Request, string)
	SessionTodosRead        func(http.ResponseWriter, *http.Request, string)
	HumanInterventions      func(http.ResponseWriter, *http.Request, []string)
	AgentHumanInterventions func(http.ResponseWriter, *http.Request, []string)
	HeardFrom               func(session.Session)
	SweepParticipation      func(context.Context) error
	ProposalDiagnostics     func(context.Context) *contract.ProposalDiagnostics
	DecisionTrace           func(http.ResponseWriter, *http.Request) bool
	LogDecisionAnswer       func(string, string, string, string, string, bool, int64, string, error)
}

// WorkRuntime exposes the live dependencies used by the work module.
func (s *Server) WorkRuntime() WorkRuntime {
	rt := WorkRuntime{
		Store:              s.store,
		Board:              s.work(),
		Reading:            s.Reading,
		FindSession:        s.FindSession,
		FindSessionForRead: s.FindSessionForRead,
		RelayRun:           s.relayRun,
		ProductLanguage:    s.productLanguage,
		PushEnabled:        func() bool { return s.notificationEnabled("push_on_board_decision") },
		PushDecision: func(ctx context.Context, title, body, tag string) (int, int, error) {
			d, err := s.PushSend(ctx, title, body, "", tag, "")
			return d.Sent, d.Failed, err
		},
		DecisionClosed: func(ctx context.Context, c app.DecisionClosure) {
			s.tellFormerOwner(ctx, c.Owner, c.Notice())
		},
		WaitingWorkUnits: func() int { return s.workUnits().Waiting() },
		CloudMachineID:   s.noteCloudMachineID,
		SecretPending:    func(id, conversation string) bool { return s.secretHandoffs.Pending(id, conversation) },
		SubmitSecret:     s.personSubmitSecretHandoff,
		ClaimSecret:      s.agentClaimSecretHandoff,
	}
	if s.broker != nil {
		rt.Broker = s.broker
	}
	return rt
}

func (s *Server) noteCloudMachineID() string {
	line, _ := cloudLines.Load(s.cfg.Dir)
	if holder, ok := line.(CloudPairingLine); ok {
		if pairing := holder.Pairing(); pairing != nil {
			return pairing.MachineID
		}
	}
	return ""
}

func (s *Server) boardTitles(ctx context.Context, projectPath, assistant string, conversations []string,
	known []orchestrator.RootAssignment) (map[string]ownrecords.BoardTitle, error) {
	if hook := s.workHooks().BoardTitles; hook != nil {
		return hook(ctx, projectPath, assistant, conversations, known)
	}
	return nil, nil
}

func (s *Server) ownBoardTitles(ctx context.Context, lives []ownrecords.Live, known []orchestrator.RootAssignment) []ownrecords.BoardTitle {
	if hook := s.workHooks().OwnBoardTitles; hook != nil {
		return hook(ctx, lives, known)
	}
	return nil
}

func (s *Server) sessionTodos(w http.ResponseWriter, r *http.Request, id string) {
	if hook := s.workHooks().SessionTodos; hook != nil {
		hook(w, r, id)
		return
	}
	writeNoSuchRoute(w, r)
}

func (s *Server) sessionTodosRead(w http.ResponseWriter, r *http.Request, id string) {
	if hook := s.workHooks().SessionTodosRead; hook != nil {
		hook(w, r, id)
		return
	}
	writeNoSuchRoute(w, r)
}

func (s *Server) workV2HumanInterventions(w http.ResponseWriter, r *http.Request, parts []string) {
	if hook := s.workHooks().HumanInterventions; hook != nil {
		hook(w, r, parts)
		return
	}
	writeNoSuchRoute(w, r)
}

func (s *Server) workV2AgentHumanInterventions(w http.ResponseWriter, r *http.Request, parts []string) {
	if hook := s.workHooks().AgentHumanInterventions; hook != nil {
		hook(w, r, parts)
		return
	}
	writeNoSuchRoute(w, r)
}

func (s *Server) humanInterventions() *app.HumanInterventions {
	return app.NewHumanInterventions(s.store)
}

func (s *Server) heardFrom(sess session.Session) {
	if hook := s.workHooks().HeardFrom; hook != nil {
		hook(sess)
	}
}

func (s *Server) participationSweep(ctx context.Context) error {
	if hook := s.workHooks().SweepParticipation; hook != nil {
		return hook(ctx)
	}
	return nil
}

func (s *Server) proposalDiagnostics(ctx context.Context) *contract.ProposalDiagnostics {
	if hook := s.workHooks().ProposalDiagnostics; hook != nil {
		return hook(ctx)
	}
	return nil
}

// WorkBodyLimit is the size bound shared by legacy participation commands.
func WorkBodyLimit() int64 { return workBodyLimit }

// UnauthorizedMessage is the common unauthenticated request refusal.
const UnauthorizedMessage = unauthorizedMessage

// TaskSecret reads the credential for a child task's request.
func TaskSecret(r *http.Request) string { return taskSecret(r) }

// WorkQuery reads the accepted query fields of a legacy work read.
func WorkQuery(w http.ResponseWriter, r *http.Request, fields ...string) (map[string]string, bool) {
	return workQuery(w, r, fields...)
}

// ReadWorkBody decodes a legacy work command using its existing body limit.
func ReadWorkBody(w http.ResponseWriter, r *http.Request, dst any) ([]byte, bool) {
	return readWorkBody(w, r, dst)
}

// WriteWorkError writes a legacy work refusal and any current item.
func WriteWorkError(w http.ResponseWriter, err error) { writeWorkError(w, err) }

// WriteWorkV2Error writes a work-system refusal.
func WriteWorkV2Error(w http.ResponseWriter, err error) { writeWorkV2Error(w, err) }

// WriteBrokerError writes an orchestrator error using the broker envelope.
func WriteBrokerError(w http.ResponseWriter, err error) { writeBrokerError(w, err) }

// WorkKey reads the idempotency key for a work command.
func WorkKey(w http.ResponseWriter, r *http.Request, principal string) (store.ReceiptKey, bool) {
	return workKey(w, r, principal)
}

// WorkVia is the wire value for a Session relaying a person's decision.
type WorkVia = workViaWire

// WorkActor determines the actor and principal for a work command.
func WorkActor(w http.ResponseWriter, r *http.Request, via *WorkVia) (actor, principal, relay string, ok bool) {
	return workActor(w, r, via)
}

// ClaimOnce claims a write or returns its previously filed answer.
func ClaimOnce(st *store.Store, w http.ResponseWriter, r *http.Request, key store.ReceiptKey, digest string,
	policy store.ReceiptPolicy, mismatch string) (*store.ReceiptAnswer, bool) {
	return claimOnce(st, w, r, key, digest, policy, mismatch)
}

// BeginWorkV2Write claims the work-system receipt or answers a replay.
func BeginWorkV2Write(st *store.Store, w http.ResponseWriter, r *http.Request, actor string, body []byte) (store.ReceiptKey, bool) {
	return beginWorkV2Write(st, w, r, actor, body)
}

// WorkItem is the legacy Work view included in a proposal response.
type WorkItem = workItemWire

// WorkItemOf projects a legacy Work view into the wire contract.
func WorkItemOf(v app.WorkView, withTasks bool) WorkItem { return workItemOf(v, withTasks) }

// OptionalString encodes an empty wire string as null.
func OptionalString(v string) *string { return optionalString(v) }

// OptionalUnix encodes a zero wire time as null.
func OptionalUnix(t time.Time) *int64 { return optionalUnix(t) }

// DecisionWire is the decision contract shared with the Session to-do panel.
type DecisionWire struct {
	ID         string        `json:"id"`
	SessionID  string        `json:"session_id"`
	WorkID     *string       `json:"work_id"`
	TaskID     *string       `json:"task_id"`
	Project    *string       `json:"project"`
	Question   string        `json:"question"`
	Options    []work.Option `json:"options"`
	Default    string        `json:"default"`
	Blocking   bool          `json:"blocking"`
	State      string        `json:"state"`
	Answer     *string       `json:"answer"`
	AnsweredBy *string       `json:"answered_by"`
	AnsweredAt *int64        `json:"answered_at"`
	CreatedAt  int64         `json:"created_at"`
	DueAt      int64         `json:"due_at"`
	Push       string        `json:"push"`
	PushedAt   *int64        `json:"pushed_at"`
	Version    int64         `json:"version"`
}

// DecisionOf projects a decision into the shared wire contract.
func DecisionOf(d work.Decision) DecisionWire {
	return DecisionWire{ID: d.ID, SessionID: d.Session, WorkID: optionalString(d.WorkID), TaskID: optionalString(d.TaskID),
		Project: optionalString(d.Project), Question: d.Question, Options: d.Options, Default: d.Default,
		Blocking: d.Blocking, State: string(d.State), Answer: optionalString(d.Answer),
		AnsweredBy: optionalString(d.AnsweredBy), AnsweredAt: optionalUnix(d.AnsweredAt), CreatedAt: d.CreatedAt.Unix(),
		DueAt: d.DueAt.Unix(), Push: string(d.Push), PushedAt: optionalUnix(d.PushedAt), Version: d.Version}
}
