package daemonports

import (
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

const workScope = "work"

// workKey reads the request's Idempotency-Key.
func workKey(w http.ResponseWriter, r *http.Request, principal string) (store.ReceiptKey, bool) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || len(key) > 200 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "idempotency_key_required",
			"Every board write carries an Idempotency-Key header (at most 200 characters), so a retry is answered, not repeated.")
		return store.ReceiptKey{}, false
	}
	return store.ReceiptKey{Scope: workScope, Actor: principal, Key: key}, true
}

func writeWorkV2Error(w http.ResponseWriter, err error) {
	WriteWorkV2Error(w, err)
}

// WriteWorkV2Error encodes shared work-system errors.
func WriteWorkV2Error(w http.ResponseWriter, err error) {
	workV2BodyCodec.WriteError(w, err)
}

func assignmentErrorWire(err error) map[string]string {
	return workv2.New(workv2.Routes{FixedRefusalKey: httptransport.FixedRefusalKey}).AssignmentErrorWire(err)
}

func requirePersonWorkV2(w http.ResponseWriter, r *http.Request) (string, bool) {
	return RequirePersonWorkV2(w, r)
}

// RequirePersonWorkV2 admits a person with Send and returns their receipt principal.
func RequirePersonWorkV2(w http.ResponseWriter, r *http.Request) (string, bool) {
	if httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "session_cannot_create_item", "A Session cannot perform a person's work-system action.")
		return "", false
	}
	if !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a device that may send.")
		return "", false
	}
	return httptransport.PersonPrincipal(r), true
}

var workV2BodyCodec = workv2.New(workv2.Routes{
	WriteRefusal:    httptransport.WriteRefusal,
	WriteRawRefusal: httptransport.WriteRawRefusal,
	MarkRefusalCode: httptransport.MarkRefusalCode,
})

func readWorkV2Body(w http.ResponseWriter, r *http.Request, into any) ([]byte, bool) {
	return ReadWorkV2Body(w, r, into)
}

// ReadWorkV2Body decodes a bounded work-system request.
func ReadWorkV2Body(w http.ResponseWriter, r *http.Request, into any) ([]byte, bool) {
	return workV2BodyCodec.ReadBodyAtMost(w, r, into, workV2BodyLimit, "A work-system request is at most 96 KiB.")
}

func ReadWorkV2BodyAtMost(w http.ResponseWriter, r *http.Request, into any, limit int64, message string) ([]byte, bool) {
	return workV2BodyCodec.ReadBodyAtMost(w, r, into, limit, message)
}

func beginWorkV2Write(st *store.Store, w http.ResponseWriter, r *http.Request, actor string, raw []byte) (store.ReceiptKey, bool) {
	k, ok := workKey(w, r, actor)
	if !ok {
		return store.ReceiptKey{}, false
	}
	replay, proceed := httptransport.ClaimReceipt(st, w, r, k, httptransport.RequestDigest([]byte(r.Method), []byte(httptransport.RoutePath(r)), raw),
		store.ReceiptPolicy{}, "idempotency_key_reused")
	if replay != nil {
		httptransport.WriteReceiptReplay(w, replay)
		return store.ReceiptKey{}, false
	}
	return k, proceed
}

const workV2BodyLimit = capacity.WorkV2BodyBytes

func IsWorkID(s string) bool { return workv2.IsWorkID(s) }

type WorkRootCloseIdentity struct {
	ID                string              `json:"report_id"`
	Close             session.ReportClose `json:"close"`
	Terminal          string              `json:"terminal"`
	Conversation      string              `json:"conversation"`
	Assistant         string              `json:"assistant"`
	At                int64               `json:"at"`
	PID               int                 `json:"pid"`
	ProcessStart      time.Time           `json:"process_start"`
	WorkInputRevision int64               `json:"work_input_revision,omitempty"`
}

type WorkRootCloseReport struct {
	WorkRootCloseIdentity
	Seq      int64  `json:"-"`
	Commit   string `json:"landed_commit"`
	Checkout string `json:"landing_checkout"`
	Evidence string `json:"delivery_evidence"`
}

type workRootCloseIdentity = WorkRootCloseIdentity

type workRootCloseReport = WorkRootCloseReport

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

const (
	CloseBudget           = closeBudget
	EventSessionDelivered = eventSessionDelivered
	workBodyLimit         = 16 << 10
)

func ExecutionPinned(row session.Session) bool { return executionPinned(row) }

func CountedCapacityReading(n int64, err error, note string) capacity.Reading {
	return countedCapacityReading(n, err, note)
}

var (
	taskSecretWord = regexp.MustCompile(`TASK_SECRET=\S+`)
	machineTag     = regexp.MustCompile(`(?s)<(system-reminder|task-notification)>.*?</(system-reminder|task-notification)>`)
)

func ScrubText(text string) string {
	text = machineTag.ReplaceAllString(text, "")
	text = taskSecretWord.ReplaceAllString(text, "")
	return strings.TrimSpace(text)
}

func CapBytes(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	text = text[:limit]
	for !utf8.ValidString(text) && len(text) > 0 {
		text = text[:len(text)-1]
	}
	return strings.TrimSpace(text)
}

func SortedStrings(values []string) []string { return sortedStrings(values) }

func RecordedLandingsWire(in []app.ItemLandingV2) []contract.RecordedLanding {
	if in == nil {
		return nil
	}
	out := make([]contract.RecordedLanding, 0, len(in))
	for _, l := range in {
		row := contract.RecordedLanding{ID: l.ID, Source: contract.RecordedLandingSource(l.Source), TaskID: l.Task,
			State: l.State, Repository: l.Repository, Target: l.Target, Commit: l.Commit, TargetCommit: l.TargetCommit,
			Remote: l.Remote, RemoteCommit: l.RemoteCommit}
		if !l.RecordedAt.IsZero() {
			row.RecordedAt = l.RecordedAt.Unix()
		}
		out = append(out, row)
	}
	return out
}

// UnacknowledgedCompletionWire is one completion notice a root has not
// acknowledged, on the list that root reads at every turn boundary.
type UnacknowledgedCompletionWire struct {
	TaskID string `json:"task_id"`
	Title  string `json:"title"`
	State  string `json:"state"`
	// Kind is the notice's own kind: task_finished, or task_stalled for a
	// child that sat idle after its briefing and was ended spawn_failed.
	Kind        string                    `json:"kind"`
	ResultPath  string                    `json:"result_path"`
	NoticeID    string                    `json:"notice_id"`
	NoticeState string                    `json:"notice_state"`
	LastError   *orchestrator.NoticeError `json:"last_error,omitempty"`
	AckPath     string                    `json:"ack_path"`
}

// WorkBodyLimit is the size bound for legacy participation commands.
func WorkBodyLimit() int64 { return workBodyLimit }
