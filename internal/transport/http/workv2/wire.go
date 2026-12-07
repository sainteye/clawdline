// Package workv2 owns the HTTP route dispatch, wire DTOs, request body decoding,
// and error mapping for the /v1/work/v2/ surface without importing adapters.
package workv2

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type ProjectWire struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Path      string `json:"path"`
	Icon      any    `json:"icon"`
	Available bool   `json:"available"`
}

type IssueSyncWire struct {
	Provider    string `json:"provider"`
	Repo        string `json:"repo,omitempty"`
	JiraSite    string `json:"jira_site,omitempty"`
	JiraProject string `json:"jira_project,omitempty"`
	State       string `json:"state"`
	ExternalKey string `json:"external_key,omitempty"`
	URL         string `json:"url,omitempty"`
	Error       string `json:"error,omitempty"`
	RetryAt     *int64 `json:"retry_at,omitempty"`
}

type StepCountsWire struct {
	Total     int `json:"total"`
	Done      int `json:"done"`
	Open      int `json:"open"`
	Cancelled int `json:"cancelled"`
}

type ItemWire struct {
	ID                 string                     `json:"id"`
	Project            ProjectWire                `json:"project"`
	Kind               string                     `json:"kind"`
	Title              string                     `json:"title"`
	Description        string                     `json:"description"`
	AcceptanceCriteria string                     `json:"acceptance_criteria"`
	AcceptanceVersion  int64                      `json:"acceptance_version"`
	AcceptanceDigest   string                     `json:"acceptance_digest"`
	Phase              string                     `json:"phase"`
	Condition          *string                    `json:"condition"`
	StaleDays          int64                      `json:"stale_days,omitempty"`
	UserAction         string                     `json:"user_action"`
	DecisionID         string                     `json:"decision_id,omitempty"`
	Area               string                     `json:"area"`
	DeploymentPolicy   string                     `json:"deployment_policy"`
	ReviewRequired     bool                       `json:"review_required"`
	OwnerSession       *string                    `json:"owner_session"`
	CreatedBy          string                     `json:"created_by"`
	CreatedVia         *CreatedViaWire            `json:"created_via,omitempty"`
	ParentID           string                     `json:"parent_id,omitempty"`
	IssueSync          *IssueSyncWire             `json:"issue_sync,omitempty"`
	ClaimedVia         *CreatedViaWire            `json:"claimed_via,omitempty"`
	CreatedAt          int64                      `json:"created_at"`
	UpdatedAt          int64                      `json:"updated_at"`
	ClosedAt           *int64                     `json:"closed_at"`
	PhaseEnteredAt     *int64                     `json:"phase_entered_at"`
	DeploymentEvidence string                     `json:"deployment_evidence,omitempty"`
	NoDeploymentReason string                     `json:"no_deployment_reason,omitempty"`
	NoLandingReason    string                     `json:"no_landing_reason,omitempty"`
	Landings           []contract.RecordedLanding `json:"landings,omitempty"`
	Cycle              int64                      `json:"cycle"`
	GateSnapshotCycle  int64                      `json:"gate_snapshot_cycle"`
	GateSnapshotAt     *int64                     `json:"gate_snapshot_at"`
	PlanningGate       bool                       `json:"planning_gate"`
	VerifyGate         bool                       `json:"verify_gate"`
	Verification       any                        `json:"verification,omitempty"`
	Version            int64                      `json:"version"`
	Assignments        []AssignmentWire           `json:"assignments,omitempty"`
	Documents          []DocumentWire             `json:"documents,omitempty"`
	Images             []ImageWire                `json:"images"`
	Steps              []StepWire                 `json:"steps,omitempty"`
	StepCounts         *StepCountsWire            `json:"step_counts,omitempty"`
	Events             []EventWire                `json:"events,omitempty"`
}

func OptionalPositiveUnix(seconds int64) *int64 {
	if seconds <= 0 {
		return nil
	}
	return &seconds
}

// CreatedViaWire is the person's message a Session created an item on:
// its run, when it was said, and the start of what was said. Absent for an
// item a person created as themselves.
type CreatedViaWire struct {
	Run        string `json:"run"`
	SessionID  string `json:"session_id"`
	At         int64  `json:"at"`
	Excerpt    string `json:"excerpt,omitempty"`
	EpicID     string `json:"epic_id,omitempty"`
	Assigned   bool   `json:"assigned,omitempty"`
	Persona    string `json:"persona,omitempty"`
	DecisionID string `json:"decision_id,omitempty"`
	BotID      string `json:"bot_id,omitempty"`
}

// ClaimedViaWire is the wire of the person's message an assignment was made
// on, as a claim or as a Session's assignment to a new Session.
func ClaimedViaWire(via *work.CreatedViaV2) *CreatedViaWire {
	return &CreatedViaWire{
		Run:       via.Run,
		SessionID: via.Session,
		At:        via.At,
		Excerpt:   via.Excerpt,
		Assigned:  via.Assigned,
		Persona:   via.Persona,
	}
}

type ImageWire struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	MediaType string `json:"media_type"`
	ByteCount int64  `json:"byte_count"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Position  int64  `json:"position"`
	CreatedBy string `json:"created_by"`
	CreatedAt int64  `json:"created_at"`
}

type AssignmentWire struct {
	ID             string          `json:"id"`
	Mode           string          `json:"mode"`
	SessionID      string          `json:"session_id,omitempty"`
	TerminalID     string          `json:"terminal_id,omitempty"`
	Assistant      string          `json:"assistant,omitempty"`
	Model          string          `json:"model,omitempty"`
	State          string          `json:"state"`
	RootAssignment string          `json:"root_assignment_id,omitempty"`
	Failure        string          `json:"failure,omitempty"`
	CreatedAt      int64           `json:"created_at"`
	UpdatedAt      int64           `json:"updated_at"`
	ClaimedVia     *CreatedViaWire `json:"claimed_via,omitempty"`
	Persona        string          `json:"persona,omitempty"`
}

type DocumentWire struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Reference string `json:"reference"`
	Position  int64  `json:"position"`
	Version   int64  `json:"version"`
	CreatedAt int64  `json:"created_at"`
}

type StepWire struct {
	Status       string `json:"status"`
	CancelledAt  *int64 `json:"cancelled_at"`
	CancelledBy  string `json:"cancelled_by"`
	CancelReason string `json:"cancel_reason"`
	ID           string `json:"id"`
	Title        string `json:"title"`
	CreatedBy    string `json:"created_by"`
	CompletedBy  string `json:"completed_by"`
	Done         bool   `json:"done"`
	Position     int64  `json:"position"`
	Version      int64  `json:"version"`
	CompletedAt  *int64 `json:"completed_at"`
}

type EventWire struct {
	Seq             int64           `json:"seq"`
	Kind            string          `json:"kind"`
	Actor           string          `json:"actor"`
	PreviousVersion int64           `json:"previous_version"`
	NextVersion     int64           `json:"next_version"`
	Payload         json.RawMessage `json:"payload"`
	At              int64           `json:"at"`
}

type LandingRequest struct {
	Commit  string `json:"commit"`
	Target  string `json:"target"`
	Remote  string `json:"remote"`
	Project string `json:"project"`
}

type CandidateRequest struct {
	Worktree string `json:"worktree"`
	Branch   string `json:"branch"`
	Commit   string `json:"commit"`
}

func DeterministicGateID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	// UUID v5/variant bits keep the id inside the broker's existing closed
	// task-id grammar while the digest keeps replay deterministic.
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	h := hex.EncodeToString(sum[:16])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func optionalTimeUnix(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	v := t.Unix()
	return &v
}

func ProposalWire(p work.ProposalV2) map[string]any {
	return map[string]any{
		"id": p.ID, "project_id": p.ProjectID, "project_path": p.ProjectPath, "kind": p.Kind,
		"title": p.Title, "description": p.Description, "reason": p.Reason, "suggested_acceptance": p.SuggestedAcceptance,
		"session_id": p.SessionID, "source_work_id": p.SourceWorkID, "source_todo_id": p.SourceTodoID, "state": p.State,
		"accepted_work_id": p.AcceptedWorkID, "created_at": p.CreatedAt.Unix(), "resolved_at": optionalTimeUnix(p.ResolvedAt), "version": p.Version,
	}
}

func EncodeAnswer(v ItemWire) []byte {
	b, _ := json.Marshal(map[string]any{"ok": true, "item": v})
	return b
}

// IssueSyncRequest is the person's choice on the create and assign forms.
// A GitHub target is the Project's own repository; a Jira target is a
// project and issue type on the site this machine is connected to.
type IssueSyncRequest struct {
	Provider      string `json:"provider"`
	JiraProject   string `json:"jira_project"`
	JiraIssueType string `json:"jira_issue_type"`
}

type DirectTodoWire struct {
	ID          string `json:"id"`
	Text        string `json:"text"`
	CreatedAt   int64  `json:"created_at"`
	SentAt      *int64 `json:"sent_at"`
	ReadAt      *int64 `json:"read_at"`
	CompletedAt *int64 `json:"completed_at"`
	CompletedBy string `json:"completed_by,omitempty"`
	// CreatedBy is who wrote the row: the person's actor, or the Session's own
	// conversation id when the Session added it on the person's request.
	CreatedBy string `json:"created_by"`
	// TakenAt is when the Session took this row at its own turn boundary,
	// under the session_todo_auto_take setting; absent when it never did.
	TakenAt *int64      `json:"taken_at,omitempty"`
	Version int64       `json:"version"`
	Images  []ImageWire `json:"images,omitempty"`
}
