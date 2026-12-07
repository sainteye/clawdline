package task

import (
	"encoding/json"
	"errors"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// ErrNoResult is the ordinary state of work still being done. It is returned
// rather than a zero value so that "nothing yet" cannot be read as "empty
// result".
var ErrNoResult = errors.New("no result yet")

// ErrResultExists is an adoption that found result.json already there. The
// file that is there is the child's own, renamed into place, and adoption
// stands aside for it rather than writing over it (D16).
var ErrResultExists = errors.New("result.json already exists")

// ErrCredentialUnreadable is an open or read that failed without saying
// anything about the credential itself — a descriptor limit, a permission
// changed for a moment. It never authenticates; callers ask again later
// instead of refusing the task's receipts for good.
var ErrCredentialUnreadable = errors.New("task_credential_unreadable")

// Brief is what goes into task.json. The field names are the protocol: a child
// reads this file with its own tools, and every assistant on this machine has
// been told these names.
type Brief struct {
	Investigation *schedulewebhook.InvestigationRef `json:"investigation,omitempty"`
	Protocol      int                               `json:"clawdline_protocol"`
	TaskID        string                            `json:"task_id"`
	// CredentialSHA256 identifies local-credential tasks without disclosing the value.
	CredentialSHA256 string   `json:"credential_sha256,omitempty"`
	Kind             string   `json:"kind"`
	Assistant        string   `json:"assistant"`
	PermissionMode   string   `json:"permission_mode"`
	Claims           []string `json:"claims"`
	Isolation        string   `json:"isolation"`
	ProjectDir       string   `json:"project_dir"`
	Title            string   `json:"title"`
	Instructions     string   `json:"instructions"`
	Deliverables     []string `json:"deliverables,omitempty"`
	TimeoutMinutes   int      `json:"timeout_minutes"`
	Persona          string   `json:"persona,omitempty"`
	CreatedAt        string   `json:"created_at"`
	Root             *RootRef `json:"root,omitempty"`
	// WorkID is the work item the dispatch named, kept in the file so a
	// respawn — which copies this file — is the same work (D36).
	WorkID string `json:"work_id,omitempty"`
	// AlsoWorkIDs are the further work items the same dispatch carries, kept
	// for a respawn as WorkID is.
	AlsoWorkIDs []string `json:"also_work_ids,omitempty"`
	// Graph is the task graph this task is a node of, kept in the file for the
	// child's own validator — a review node owes a closed review receipt —
	// and for a respawn, which copies this file.
	Graph json.RawMessage `json:"graph,omitempty"`
	// AutoCompactWindow is the window the dispatch asked the child to be
	// launched with — a number, or null for none — kept for a respawn, which
	// copies this file. Absent when the dispatch left it to the setting.
	AutoCompactWindow json.RawMessage `json:"auto_compact_window,omitempty"`
	// VerificationGate is the broker-internal frozen checker origin. It is
	// raw here so taskdir remains only the file exchange; orchestrator owns
	// its semantic validation.
	VerificationGate json.RawMessage `json:"verification_gate,omitempty"`
}

// RootRef is who the task is working for. `poll_only` is carried even when
// false because a reader that has to infer it cannot tell an attended root from
// one that was never recorded.
type RootRef struct {
	SessionID  string `json:"session_id"`
	Assistant  string `json:"assistant"`
	ProjectDir string `json:"project_dir"`
	Label      string `json:"label"`
	PollOnly   bool   `json:"poll_only"`
}

// Result is what a child writes when it is finished, or has failed for good.
//
// Only `status` and `summary` are required of it. The rest is what the child
// chose to say about itself, and it is kept verbatim in `Extra` rather than
// dropped: a broker that silently discards a field the protocol documents is
// how a protocol stops being one.
type Result struct {
	InvestigationReport json.RawMessage      `json:"investigation_report,omitempty"`
	Protocol            int                  `json:"clawdline_protocol"`
	TaskID              string               `json:"task_id"`
	Secret              string               `json:"task_secret"`
	Status              string               `json:"status"`
	Close               *session.ReportClose `json:"close,omitempty"`
	ReportRound         int                  `json:"report_round,omitempty"`
	CloseInputRevision  *int64               `json:"close_input_revision,omitempty"`
	Summary             string               `json:"summary"`
	Symbols             []string             `json:"symbols,omitempty"`
	Artifacts           []string             `json:"artifacts,omitempty"`
	ReportFiles         []session.ReportFile `json:"report_files,omitempty"`
	Review              json.RawMessage      `json:"review,omitempty"`
	// PairingComparison contains fingerprints observed over the helper's existing remote access.
	PairingComparison json.RawMessage `json:"pairing_comparison,omitempty"`
	Verify            *Verification   `json:"verification,omitempty"`
	// GateVerdict is filled only by the broker after it independently reads a
	// durable verification-gate submission. Ordinary result.json files cannot
	// author it.
	GateVerdict *contract.WorkGateResult `json:"gate_verdict,omitempty"`
	// Leftovers is the child's own account of what it did not do, in the
	// shape a machine reads (work.Leftover). It is optional and always was:
	// a child that writes none has delivered, and the field is absent rather
	// than empty so that "nothing was left over" and "this child never said"
	// stay the same silence they are on the wire.
	Leftovers []work.Leftover `json:"leftovers,omitempty"`
	// Carries names other tasks whose work this delivery brought along, for
	// example by cherry-picking it. When this task's own landing is proved,
	// the broker records each one incorporated if git shows every one of its
	// commits patch-equivalent in the landing commit, and leaves it pending
	// with the reason otherwise.
	Carries    []string `json:"carries,omitempty"`
	FinishedAt string   `json:"finished_at,omitempty"`
}

func (r Result) CloseDecision() session.ReportClose {
	if r.Close == nil {
		return session.EffectiveReportClose(session.ReportClose{})
	}
	return *r.Close
}

// Verification is the child's own account of what it ran.
type Verification struct {
	Runs    int    `json:"runs"`
	Seconds int    `json:"seconds"`
	Last    string `json:"last"`
	Scope   string `json:"scope"`
}

// Progress is one material boundary change. The child replaces the whole file
// each time; the broker keeps the newest few.
type Progress struct {
	Secret string `json:"task_secret"`
	Note   string `json:"note,omitempty"`
}

// VerificationScopeLimit is the longest `verification.scope` a result may
// carry, in UTF-16 units — the old validator's limit, kept.
const VerificationScopeLimit = 300

// GateStorageError is a durable-submission refusal callers branch on without
// parsing filesystem prose.
type GateStorageError struct{ Code string }

func (e *GateStorageError) Error() string { return e.Code }
