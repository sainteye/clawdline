package http

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

const workScope = "work"
const workReceiptWait = 10 * time.Second

// workKey reads the request's Idempotency-Key.
func workKey(w http.ResponseWriter, r *http.Request, principal string) (store.ReceiptKey, bool) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || len(key) > 200 {
		writeRefusal(w, http.StatusBadRequest, "idempotency_key_required",
			"Every board write carries an Idempotency-Key header (at most 200 characters), so a retry is answered, not repeated.")
		return store.ReceiptKey{}, false
	}
	return store.ReceiptKey{Scope: workScope, Actor: principal, Key: key}, true
}

// claimOnce asks the receipt table about a write, and answers every outcome
// but two itself: proceed is true when the request is new and this handler
// now holds its receipt, and replay is the stored answer of a request already
// answered, for the caller to send. Otherwise the request has been answered.
// mismatch is the code a key reused for a different request is refused with.
func (s *Server) claimOnce(w http.ResponseWriter, r *http.Request, k store.ReceiptKey, digest string,
	p store.ReceiptPolicy, mismatch string) (*store.ReceiptAnswer, bool) {
	return claimOnce(s.store, w, r, k, digest, p, mismatch)
}

func claimOnce(st *store.Store, w http.ResponseWriter, r *http.Request, k store.ReceiptKey, digest string,
	p store.ReceiptPolicy, mismatch string) (replay *store.ReceiptAnswer, proceed bool) {
	ctx := r.Context()
	deadline := time.Now().Add(workReceiptWait)
	for {
		claim, err := st.ClaimReceipt(ctx, k, digest, p, time.Now())
		if err != nil {
			w.Header().Set("Retry-After", "1")
			writeRefusal(w, http.StatusServiceUnavailable, "store_unavailable",
				"The request's receipt could not be read; nothing was done.")
			return nil, false
		}
		switch claim.Outcome {
		case store.ReceiptNew:
			return nil, true
		case store.ReceiptReplay:
			return &claim.Answer, false
		case store.ReceiptMismatch:
			writeRefusal(w, http.StatusConflict, mismatch,
				"This key was already used for a different request; nothing was done. Use a new key.")
		case store.ReceiptExpired:
			writeRefusal(w, http.StatusConflict, "receipt_expired",
				"This key's window has passed. The request was answered once and is not carried out again.")
		case store.ReceiptFull:
			w.Header().Set("Retry-After", strconv.Itoa(int(claim.RetryAfter/time.Second)+1))
			writeRefusal(w, http.StatusTooManyRequests, "receipts_full",
				"This route holds as many answered requests as it keeps inside their window; nothing was done.")
		case store.ReceiptOrphaned:
			rec := &recorder{header: http.Header{}}
			writeRefusal(rec, http.StatusConflict, "request_outcome_unknown",
				"The daemon stopped while this request was being carried out, so whether it took effect is unknown. "+
					"It was not repeated; read what it changed before asking again under a new key.")
			_ = st.CompleteReceipt(context.WithoutCancel(ctx), k, store.ReceiptAnswer{Status: rec.status, Body: rec.body.Bytes()})
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(rec.status)
			_, _ = w.Write(rec.body.Bytes())
		case store.ReceiptPending:
			if time.Now().After(deadline) {
				w.Header().Set("Retry-After", "1")
				writeRefusal(w, http.StatusConflict, "request_in_progress",
					"The same request is still being carried out; ask again for its answer.")
				return nil, false
			}
			select {
			case <-ctx.Done():
				return nil, false
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		return nil, false
	}
}

func writeWorkV2Error(w http.ResponseWriter, err error) {
	WriteWorkV2Error(w, err)
}

// WriteWorkV2Error encodes shared work-system errors.
func WriteWorkV2Error(w http.ResponseWriter, err error) {
	workV2BodyCodec.WriteError(w, err)
}

func assignmentErrorWire(err error) map[string]string {
	return workv2.New(workv2.Routes{FixedRefusalKey: fixedRefusalKey}).AssignmentErrorWire(err)
}

func requirePersonWorkV2(w http.ResponseWriter, r *http.Request) (string, bool) {
	return RequirePersonWorkV2(w, r)
}

// RequirePersonWorkV2 admits a person with Send and returns their receipt principal.
func RequirePersonWorkV2(w http.ResponseWriter, r *http.Request) (string, bool) {
	if machineAuthed(r) {
		writeRefusal(w, http.StatusForbidden, "session_cannot_create_item", "A Session cannot perform a person's work-system action.")
		return "", false
	}
	if !maySend(r) {
		writeRefusal(w, http.StatusForbidden, "forbidden", "This needs a device that may send.")
		return "", false
	}
	return personPrincipal(r), true
}

var workV2BodyCodec = workv2.New(workv2.Routes{
	WriteRefusal:    writeRefusal,
	WriteRawRefusal: writeRawRefusal,
	MarkRefusalCode: markRefusalCode,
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

func writeReceiptReplay(w http.ResponseWriter, a *store.ReceiptAnswer) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Idempotent-Replayed", "true")
	w.WriteHeader(a.Status)
	_, _ = w.Write(a.Body)
}

func beginWorkV2Write(st *store.Store, w http.ResponseWriter, r *http.Request, actor string, raw []byte) (store.ReceiptKey, bool) {
	k, ok := workKey(w, r, actor)
	if !ok {
		return store.ReceiptKey{}, false
	}
	replay, proceed := claimOnce(st, w, r, k, requestDigest([]byte(r.Method), []byte(routePath(r)), raw),
		store.ReceiptPolicy{}, "idempotency_key_reused")
	if replay != nil {
		writeReceiptReplay(w, replay)
		return store.ReceiptKey{}, false
	}
	return k, proceed
}

const workV2BodyLimit = capacity.WorkV2BodyBytes

func workID(s string) bool { return workv2.IsWorkID(s) }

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

// agentFinishItem is POST /v1/work/v2/agent/items/<id>/finish: `item finish`.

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
