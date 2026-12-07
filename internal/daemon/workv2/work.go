package workv2

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Shared work route helpers and the participation board keeper. The v1 board,
// Backlog and item HTTP routes were retired; the v2 dispatcher and the
// proposals, decisions and digests routes still use these helpers.

// ——— Wire ———

type workTaskWire struct {
	TaskID     string  `json:"task_id"`
	Title      string  `json:"title"`
	State      string  `json:"state"`
	Landing    *string `json:"landing"`
	Outcome    string  `json:"outcome"`
	Owner      *string `json:"owner_session"`
	CreatedAt  int64   `json:"created_at"`
	FinishedAt *int64  `json:"finished_at"`
	LandedAt   *int64  `json:"landed_at"`
}

type workDerivedWire struct {
	State          string          `json:"state"`
	Reason         string          `json:"reason"`
	Landed         bool            `json:"landed"`
	Tasks          work.TaskCounts `json:"tasks"`
	LastEvidenceAt *int64          `json:"last_evidence_at"`
	StallAt        *int64          `json:"stall_at"`
	ClosureDueAt   *int64          `json:"closure_due_at"`
}

type workItemWire struct {
	ID           string          `json:"id"`
	Project      string          `json:"project"`
	Title        string          `json:"title"`
	Acceptance   *string         `json:"acceptance"`
	CreatedAt    int64           `json:"created_at"`
	CreatedBy    string          `json:"created_by"`
	Place        string          `json:"place"`
	State        *string         `json:"state"`
	Owner        *string         `json:"owner"`
	Commitment   *string         `json:"commitment"`
	StartOn      *string         `json:"start_on"`
	Rank         *int64          `json:"rank"`
	ClosedReason *string         `json:"closed_reason"`
	ClosedAt     *int64          `json:"closed_at"`
	PlacedAt     int64           `json:"placed_at"`
	Version      int64           `json:"version"`
	Section      *string         `json:"section"`
	Derived      workDerivedWire `json:"derived"`
	UnknownTasks int             `json:"unknown_tasks"`
	Tasks        []workTaskWire  `json:"tasks,omitempty"`
}

func optionalInt(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

func workItemOf(v app.WorkView, withTasks bool) workItemWire {
	it, d := v.Item, v.Derived
	out := workItemWire{
		ID: it.ID, Project: it.Project, Title: it.Title, Acceptance: optionalString(it.Acceptance),
		CreatedAt: it.CreatedAt.Unix(), CreatedBy: it.CreatedBy, Place: string(it.Place),
		State: optionalString(string(it.State)), Owner: optionalString(it.Owner),
		Commitment: optionalString(string(it.Commitment)), StartOn: optionalString(it.StartOn),
		Rank: optionalInt(it.Rank), ClosedReason: optionalString(it.ClosedReason), ClosedAt: optionalUnix(it.ClosedAt),
		PlacedAt: it.PlacedAt.Unix(), Version: it.Version, Section: optionalString(string(v.Section)),
		UnknownTasks: v.Unknown,
		Derived: workDerivedWire{State: string(d.State), Reason: d.Reason, Landed: d.Landed, Tasks: d.Tasks,
			LastEvidenceAt: optionalUnix(d.LastEvidenceAt), StallAt: optionalUnix(d.StallAt),
			ClosureDueAt: optionalUnix(d.ClosureDueAt)},
	}
	if withTasks {
		out.Tasks = []workTaskWire{}
		for _, t := range v.Tasks {
			out.Tasks = append(out.Tasks, workTaskWire{TaskID: t.Task, Title: t.Title, State: t.State,
				Landing: optionalString(t.Landing), Outcome: string(work.OutcomeOf(t)), Owner: optionalString(t.Owner),
				CreatedAt: t.CreatedAt.Unix(), FinishedAt: optionalUnix(t.FinishedAt), LandedAt: optionalUnix(t.LandedAt)})
		}
	}
	return out
}

// ——— Routes ———

// workRoute dispatches the v2 board. The old v1 board, Backlog and item
// paths have no handler; participation routes are registered separately.
func (s *workCore) workRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/work/")
	if strings.HasPrefix(rest, "v2/") {
		s.workV2Route(w, r)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

// workQuery reads a read route's query, refusing a field it does not know
// (D34: no selector grammar beyond these).
func workQuery(w http.ResponseWriter, r *http.Request, allowed ...string) (map[string]string, bool) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "This is read with GET.")
		return nil, false
	}
	known := map[string]bool{}
	for _, k := range allowed {
		known[k] = true
	}
	out := map[string]string{}
	for key, v := range r.URL.Query() {
		if !known[key] || len(v) != 1 || v[0] == "" || len(v[0]) > 1024 {
			httptransport.WriteRawRefusal(w, http.StatusBadRequest, "bad_request", "Unknown or repeated query field "+key+".")
			return nil, false
		}
		out[key] = v[0]
	}
	return out, true
}

func writeWorkError(w http.ResponseWriter, err error) {
	var we *app.WorkError
	if errors.As(err, &we) {
		if we.Current != nil {
			httptransport.MarkRefusalCode(w, we.Code)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(we.Status)
			body := map[string]any{"error": we.Code, "detail": we.Message,
				"current": workItemOf(*we.Current, false)}
			if !we.RawMessage {
				if key := httptransport.FixedRefusalKey(we.Message); key != "" {
					body["detail_key"] = key
					httptransport.MarkFixedRefusalKey(w, key)
					httptransport.MarkRefusalRule(w, key)
				}
			}
			_ = json.NewEncoder(w).Encode(body)
			return
		}
		if we.Status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "1")
		}
		if we.RawMessage {
			httptransport.WriteRawRefusal(w, we.Status, we.Code, we.Message)
		} else {
			httptransport.WriteRefusal(w, we.Status, we.Code, we.Message)
		}
		return
	}
	httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The board could not be read or written.")
}

// readWorkBody reads one command body, refusing an unknown field by name: a
// field this route ignored would be a decision the person believed was
// taken (and "state": "landed" is the one D31 exists to refuse).
func readWorkBody(w http.ResponseWriter, r *http.Request, into any) ([]byte, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, daemonports.WorkBodyLimit()+1))
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The body could not be read.")
		return nil, false
	}
	if int64(len(raw)) > daemonports.WorkBodyLimit() {
		httptransport.WriteRefusal(w, http.StatusRequestEntityTooLarge, "body_too_large", "A board command is at most 16 KiB.")
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		msg := "The body is not a board command."
		if strings.Contains(err.Error(), "unknown field") {
			msg = "The body has a field a board command does not take (" + strings.TrimPrefix(err.Error(), "json: ") +
				"). An item's state is decided by its facts and by the commands, never set."
			httptransport.WriteRawRefusal(w, http.StatusBadRequest, "invalid_command", msg)
			return nil, false
		}
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_command", msg)
		return nil, false
	}
	return raw, true
}

func optionalString(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func optionalUnix(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	v := t.Unix()
	return &v
}

// workViaWire is a session relaying what a person said to it (U4).
type workViaWire struct {
	Run string `json:"run"`
}

// workActor is who a write says it was, and which credential carried it;
// for a session's relay, the id of the run it named. ok false means the
// request was answered with a refusal.
//
// The run itself is found and checked by relayRun inside the write, after
// the request's receipt is claimed: a retry of a relay that was answered is
// the stored answer, whatever has happened to the run since.
func workActor(w http.ResponseWriter, r *http.Request, via *workViaWire) (actor, principal, relay string, ok bool) {
	a := httptransport.AccessOf(r)
	if a.IsMachine() {
		if via == nil || strings.TrimSpace(via.Run) == "" {
			httptransport.WriteRefusal(w, http.StatusForbidden, "session_cannot_decide",
				"A session does not put anything on a person's board, or change it, of its own accord (#1). "+
					"To relay what a person said in the session, name the run that carried their message: {\"via\":{\"run\":\"…\"}}; "+
					"read it with GET /v1/orchestrator/sessions/<conversation id>/run.")
			return "", "", "", false
		}
		relay = strings.TrimSpace(via.Run)
		return work.ActorViaSession + relay, "machine", relay, true
	}
	if via != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "via_is_for_sessions", "via is how a session relays a person's words; a person writes as themselves.")
		return "", "", "", false
	}
	if !a.Verdict().Allowed {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a paired device.")
		return "", "", "", false
	}
	return "user", httptransport.PersonPrincipal(r), "", true
}
