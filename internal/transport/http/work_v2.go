package http

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	gitadapter "github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/productcopy"
)

var workV2ByServer sync.Map // *Server -> *app.WorkSystemV2

func (s *Server) workV2() *app.WorkSystemV2 {
	if v, ok := workV2ByServer.Load(s); ok {
		return v.(*app.WorkSystemV2)
	}
	v := app.NewWorkSystemV2(s.store)
	v.GateSettings = func(context.Context) (app.WorkV2GateSettings, error) {
		values, err := s.settingsFile().Read()
		if err != nil {
			return app.WorkV2GateSettings{}, err
		}
		gates := values.WorkGates()
		return app.WorkV2GateSettings{Planning: gates.Planning, Verify: gates.Verify}, nil
	}
	got, _ := workV2ByServer.LoadOrStore(s, v)
	return got.(*app.WorkSystemV2)
}

type workV2ProjectWire struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Path      string `json:"path"`
	Icon      any    `json:"icon"`
	Available bool   `json:"available"`
}

type workV2ItemWire struct {
	ID                 string            `json:"id"`
	Project            workV2ProjectWire `json:"project"`
	Kind               string            `json:"kind"`
	Title              string            `json:"title"`
	Description        string            `json:"description"`
	AcceptanceCriteria string            `json:"acceptance_criteria"`
	AcceptanceVersion  int64             `json:"acceptance_version"`
	AcceptanceDigest   string            `json:"acceptance_digest"`
	Phase              string            `json:"phase"`
	Condition          *string           `json:"condition"`
	StaleDays          int64             `json:"stale_days,omitempty"`
	UserAction         string            `json:"user_action"`
	// DecisionID is the open decision a waiting_user points at; absent when
	// the item waits on nothing, or on a user_action the daemon wrote.
	DecisionID       string `json:"decision_id,omitempty"`
	Area             string `json:"area"`
	DeploymentPolicy string `json:"deployment_policy"`
	// ReviewRequired is the person's "Needs independent review" switch; it
	// is false on every item but a Feature the person checked.
	ReviewRequired bool                  `json:"review_required"`
	OwnerSession   *string               `json:"owner_session"`
	CreatedBy      string                `json:"created_by"`
	CreatedVia     *workV2CreatedViaWire `json:"created_via,omitempty"`
	// ParentID is the Epic this item was broken out of by the Epic's owner
	// Session; absent for every other item.
	ParentID string `json:"parent_id,omitempty"`
	// IssueSync is the item's GitHub or Jira issue (issue_sync.go); absent
	// when the person did not choose to sync it.
	IssueSync *issueSyncWire `json:"issue_sync,omitempty"`
	// ClaimedVia is the person's message the owning Session claimed the item
	// on, or a Session assigned it to the owning new Session on (Assigned);
	// absent when the person assigned it, or nobody holds it.
	ClaimedVia         *workV2CreatedViaWire `json:"claimed_via,omitempty"`
	CreatedAt          int64                 `json:"created_at"`
	UpdatedAt          int64                 `json:"updated_at"`
	ClosedAt           *int64                `json:"closed_at"`
	PhaseEnteredAt     *int64                `json:"phase_entered_at"`
	DeploymentEvidence string                `json:"deployment_evidence,omitempty"`
	NoDeploymentReason string                `json:"no_deployment_reason,omitempty"`
	// NoLandingReason is why the latest entry into deploying rested on no
	// landing; absent when it rested on one.
	NoLandingReason string `json:"no_landing_reason,omitempty"`
	// Landings is every landing recorded for the item, the rows
	// GET /v1/orchestrator/landings?work_id= answers; on the one-item read.
	Landings          []contract.RecordedLanding `json:"landings,omitempty"`
	Cycle             int64                      `json:"cycle"`
	GateSnapshotCycle int64                      `json:"gate_snapshot_cycle"`
	GateSnapshotAt    *int64                     `json:"gate_snapshot_at"`
	PlanningGate      bool                       `json:"planning_gate"`
	VerifyGate        bool                       `json:"verify_gate"`
	Verification      any                        `json:"verification,omitempty"`
	Version           int64                      `json:"version"`
	Assignments       []workV2AssignmentWire     `json:"assignments,omitempty"`
	Documents         []workV2DocumentWire       `json:"documents,omitempty"`
	Images            []workV2ImageWire          `json:"images"`
	Steps             []workV2StepWire           `json:"steps,omitempty"`
	StepCounts        *workV2StepCountsWire      `json:"step_counts,omitempty"`
	Events            []workV2EventWire          `json:"events,omitempty"`
}

func optionalPositiveUnix(seconds int64) *int64 {
	if seconds <= 0 {
		return nil
	}
	return &seconds
}

// workV2CreatedViaWire is the person's message a Session created an item on:
// its run, when it was said, and the start of what was said. Absent for an
// item a person created as themselves.
type workV2CreatedViaWire struct {
	Run       string `json:"run"`
	SessionID string `json:"session_id"`
	At        int64  `json:"at"`
	Excerpt   string `json:"excerpt,omitempty"`
	// EpicID names the Epic whose owner Session created the item; such an
	// item carries no run, because the person's assignment of the Epic is its
	// authority.
	EpicID string `json:"epic_id,omitempty"`
	// Assigned says the Session named by SessionID did not take the item
	// itself but, on this message, handed it to a new Session opened as
	// Persona (none when empty). Absent on a claim.
	Assigned bool   `json:"assigned,omitempty"`
	Persona  string `json:"persona,omitempty"`
	// DecisionID and BotID name the Bot question card whose answer the item
	// was created on; Run then repeats the card's id.
	DecisionID string `json:"decision_id,omitempty"`
	BotID      string `json:"bot_id,omitempty"`
}

// claimedViaWire is the wire of the person's message an assignment was made
// on, as a claim or as a Session's assignment to a new Session.
func claimedViaWire(via *work.CreatedViaV2) *workV2CreatedViaWire {
	return &workV2CreatedViaWire{Run: via.Run, SessionID: via.Session, At: via.At, Excerpt: via.Excerpt,
		Assigned: via.Assigned, Persona: via.Persona}
}

type workV2ImageWire struct {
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

type workV2AssignmentWire struct {
	ID             string `json:"id"`
	Mode           string `json:"mode"`
	SessionID      string `json:"session_id,omitempty"`
	TerminalID     string `json:"terminal_id,omitempty"`
	Assistant      string `json:"assistant,omitempty"`
	Model          string `json:"model,omitempty"`
	State          string `json:"state"`
	RootAssignment string `json:"root_assignment_id,omitempty"`
	Failure        string `json:"failure,omitempty"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
	// ClaimedVia is the person's message a Session claimed the item on;
	// absent for an assignment a person made.
	ClaimedVia *workV2CreatedViaWire `json:"claimed_via,omitempty"`
	// Persona is the built-in persona the new Session was opened as; absent
	// for none and for an existing Session.
	Persona string `json:"persona,omitempty"`
}

type workV2DocumentWire struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Reference string `json:"reference"`
	Position  int64  `json:"position"`
	Version   int64  `json:"version"`
	CreatedAt int64  `json:"created_at"`
}

type workV2StepWire struct {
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

type workV2EventWire struct {
	Seq             int64           `json:"seq"`
	Kind            string          `json:"kind"`
	Actor           string          `json:"actor"`
	PreviousVersion int64           `json:"previous_version"`
	NextVersion     int64           `json:"next_version"`
	Payload         json.RawMessage `json:"payload"`
	At              int64           `json:"at"`
}

type workV2LandingRequest struct {
	Commit string `json:"commit"`
	Target string `json:"target"`
	Remote string `json:"remote"`
	// Project names another catalog Project whose repository holds the
	// commit, when the work landed outside the item's own Project.
	Project string `json:"project"`
}

type workV2CandidateRequest struct {
	Worktree string `json:"worktree"`
	Branch   string `json:"branch"`
	Commit   string `json:"commit"`
}

func deterministicWorkGateID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	// UUID v5/variant bits keep the id inside the broker's existing closed
	// task-id grammar while the digest keeps replay deterministic.
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	h := hex.EncodeToString(sum[:16])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func verifyWorkV2Candidate(ctx context.Context, g *gitadapter.Git, item app.WorkV2View, sessionID string,
	req *workV2CandidateRequest, now time.Time) (*contract.WorkGateCandidateReceipt, error) {
	if req == nil || strings.TrimSpace(req.Worktree) == "" || strings.TrimSpace(req.Branch) == "" ||
		strings.TrimSpace(req.Commit) == "" {
		return nil, &app.WorkError{Status: http.StatusUnprocessableEntity, Code: "verification_candidate_required",
			Message: "Entering verification requires this Session's worktree, branch, and exact HEAD commit, and the " +
				"request carried none. Run `clawdline item phase " + item.Item.ID + " verifying` from the owning " +
				"Session's worktree: it sends all three itself."}
	}
	i := item.Item
	if i.CycleBaseCommit == "" {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_cycle_base_unknown",
			Message: "This verify-on assignment has no captured Project HEAD; reassign it before verification."}
	}
	worktree, err := filepath.Abs(strings.TrimSpace(req.Worktree))
	if err != nil {
		return nil, &app.WorkError{Status: http.StatusUnprocessableEntity, Code: "verification_worktree_invalid", Message: err.Error()}
	}
	repository, err := g.Toplevel(ctx, worktree)
	if err != nil || filepath.Clean(repository) != filepath.Clean(i.ProjectPath) {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_project_mismatch",
			Message: "The candidate must be a registered worktree of the item's own Project repository."}
	}
	entries, err := g.Worktrees(ctx, i.ProjectPath)
	if err != nil {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_worktrees_unreadable",
			Message: "The Project's registered worktrees could not be read."}
	}
	var entry *gitadapter.WorktreeEntry
	for n := range entries {
		if filepath.Clean(entries[n].Path) == filepath.Clean(worktree) {
			entry = &entries[n]
			break
		}
	}
	branch := strings.TrimPrefix(strings.TrimSpace(req.Branch), "refs/heads/")
	if entry == nil || entry.Detached || entry.Branch != "refs/heads/"+branch {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_worktree_unregistered",
			Message: "The candidate path must be a registered, branch-attached worktree matching the submitted branch."}
	}
	commit, err := g.ResolveCommit(ctx, worktree, strings.TrimSpace(req.Commit))
	if err != nil || entry.Head != commit {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_head_moved",
			Message: "The registered worktree branch HEAD no longer equals the requested candidate commit."}
	}
	head, err := g.ResolveCommit(ctx, worktree, "HEAD")
	if err != nil || head != commit {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_head_moved",
			Message: "The worktree HEAD no longer equals the requested candidate commit."}
	}
	status, err := g.Changes(ctx, worktree)
	if err != nil {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_status_unreadable",
			Message: "The candidate worktree status could not be read."}
	}
	untracked := int64(0)
	for _, file := range status.Files {
		if file.Kind == gitadapter.KindUntracked {
			untracked++
			continue
		}
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_tracked_dirty",
			Message: "Commit every tracked candidate change before requesting independent verification."}
	}
	strict, err := g.IsAncestor(ctx, i.ProjectPath, i.CycleBaseCommit, commit)
	if err != nil {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_ancestry_unreadable",
			Message: "The candidate's ancestry from the captured cycle base could not be proved."}
	}
	if !strict || commit == i.CycleBaseCommit {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_candidate_not_descendant",
			Message: "The candidate must be a strict descendant of this cycle's captured base commit."}
	}
	tree, err := g.Tree(ctx, i.ProjectPath, commit)
	if err != nil {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "verification_tree_unreadable",
			Message: "The candidate's Git tree could not be resolved."}
	}
	// The candidate binds the item's active assignment and cycle; the Session
	// that registers it is its maker, which the checker's results go back to.
	// That need not be the assigned owner (2026-11-29).
	active := workV2ActiveOwner(item)
	if active.ID == "" || strings.TrimSpace(sessionID) == "" {
		return nil, &app.WorkError{Status: http.StatusConflict, Code: "item_unassigned",
			Message: "A verification candidate belongs to the item's active assignment, and this item has none, or the " +
				"request named no Session. Assign it first, then run `clawdline item phase " + i.ID + " verifying` " +
				"from the Session's worktree.", RawMessage: true}
	}
	return &contract.WorkGateCandidateReceipt{Repository: filepath.Clean(i.ProjectPath), Worktree: filepath.Clean(worktree),
		Branch: branch, Commit: commit, Tree: tree, AssignmentID: active.ID, OwnerSessionID: sessionID,
		Cycle: i.Cycle, CriteriaVersion: i.AcceptanceVersion, CriteriaDigest: i.AcceptanceDigest,
		UntrackedFiles: untracked, CreatedAt: now.Unix()}, nil
}

type workV2GitReader interface {
	ValidBranchName(context.Context, string) bool
	ResolveCommit(context.Context, string, string) (string, error)
	IsAncestor(context.Context, string, string, string) (bool, error)
}

// workV2PhaseInstruction names the command that moves the phase, in every
// brief an owner receives: a Session told only to "implement, verify, merge
// and deploy" finished the work and left its item in assigned, because nothing
// it read named the route (2026-09-26).
type workV2ProjectCatalog map[string]workV2ProjectWire

// workV2Projects takes the live Project reading once. Callers prepare this
// snapshot before opening a work transaction, then response projection is a
// pure mapping over the committed view and this immutable catalog.
func (s *Server) workV2Projects(ctx context.Context) workV2ProjectCatalog {
	return s.workV2ProjectsFrom(s.liveProjectSessions(ctx))
}

func (s *Server) workV2Project(ctx context.Context, id string) (workV2ProjectWire, bool) {
	p, ok := s.workV2Projects(ctx)[id]
	if ok && !projects.MayInspectInBackground(p.Path) {
		// This route names one selected Project. Resolve it now, while the
		// catalog above remains safe to build for every saved Project.
		p.Path, ok = projects.CanonicalProjectKey(p.Path)
	}
	return p, ok
}

func (s *Server) workV2ItemOf(catalog workV2ProjectCatalog, v app.WorkV2View) workV2ItemWire {
	return s.workV2ItemWithSessions(catalog, session.Inventory{}, nil, time.Now(), v)
}

func (s *Server) workV2ItemWithSessions(catalog workV2ProjectCatalog, inv session.Inventory, liveOwners map[string]work.OwnerLiveness, now time.Time, v app.WorkV2View) workV2ItemWire {
	i := v.Item
	p, ok := catalog[i.ProjectID]
	if !ok {
		label := filepath.Base(i.ProjectPath)
		p = workV2ProjectWire{ID: i.ProjectID, Label: label, Path: i.ProjectPath,
			Icon: wireIcon(icon.Generated(i.ProjectPath))}
	}
	effectiveCond, staleDays := work.EffectiveCondition(i, ownerLivenessFor(i, inv, liveOwners, now), now)
	var stepCounts *workV2StepCountsWire
	if v.StepCounts.Total > 0 {
		stepCounts = &workV2StepCountsWire{
			Total: v.StepCounts.Total, Done: v.StepCounts.Done,
			Open: v.StepCounts.Open, Cancelled: v.StepCounts.Cancelled,
		}
	}
	out := workV2ItemWire{ID: i.ID, Project: p, Kind: string(i.Kind), Title: i.Title, Description: i.Description,
		AcceptanceCriteria: i.AcceptanceCriteria, AcceptanceVersion: i.AcceptanceVersion, AcceptanceDigest: i.AcceptanceDigest,
		Phase: string(i.Phase), Condition: optionalString(string(effectiveCond)), StaleDays: staleDays,
		UserAction: i.UserAction, DecisionID: i.DecisionID, Area: i.Area(),
		DeploymentPolicy: string(i.DeploymentPolicy), ReviewRequired: i.ReviewRequired, OwnerSession: optionalString(i.OwnerSession),
		CreatedBy: i.CreatedBy, CreatedAt: i.CreatedAt.Unix(), UpdatedAt: i.UpdatedAt.Unix(),
		ClosedAt: optionalUnix(i.ClosedAt), Cycle: i.Cycle, GateSnapshotCycle: i.GateSnapshotCycle,
		PhaseEnteredAt:     optionalPositiveUnix(v.CardProgress.PhaseEnteredAt),
		DeploymentEvidence: v.CardProgress.DeploymentEvidence, NoDeploymentReason: v.CardProgress.NoDeploymentReason,
		NoLandingReason: v.CardProgress.NoLandingReason, Landings: recordedLandingsWire(v.Landings),
		GateSnapshotAt: optionalUnix(i.GateSnapshotAt), PlanningGate: i.PlanningGate, VerifyGate: i.VerifyGate,
		Version: i.Version, ParentID: i.ParentID, Images: make([]workV2ImageWire, 0, len(v.Images)),
		StepCounts: stepCounts, IssueSync: issueSyncWireOf(v.IssueLink)}
	if v.Gate != nil {
		out.Verification = v.Gate
	} else if v.GateCompact != nil {
		out.Verification = v.GateCompact
	}
	if via := i.CreatedVia; via != nil && strings.HasPrefix(i.CreatedBy, work.ActorViaSession) {
		out.CreatedVia = &workV2CreatedViaWire{Run: via.Run, SessionID: via.Session, At: via.At, Excerpt: via.Excerpt}
	} else if via != nil && via.Decision != "" && strings.HasPrefix(i.CreatedBy, work.ActorViaBotDecision) {
		out.CreatedVia = &workV2CreatedViaWire{Run: via.Run, SessionID: via.Session, At: via.At, Excerpt: via.Excerpt,
			DecisionID: via.Decision, BotID: via.Bot}
	} else if via != nil && via.Epic != "" && strings.HasPrefix(i.CreatedBy, work.ActorEpicOwner) {
		out.CreatedVia = &workV2CreatedViaWire{SessionID: via.Session, At: via.At, EpicID: via.Epic}
	}
	claim := v.Claim
	for _, a := range v.Assignments {
		if a.State == "active" && a.ClaimedVia != nil {
			claim = a.ClaimedVia
		}
	}
	if claim != nil {
		out.ClaimedVia = claimedViaWire(claim)
	}
	for _, a := range v.Assignments {
		out.Assignments = append(out.Assignments, workV2AssignmentWire{ID: a.ID, Mode: a.Mode, SessionID: a.SessionID,
			TerminalID: a.TerminalID, Assistant: a.Assistant, Model: a.Model, State: a.State,
			RootAssignment: a.RootAssignment, Failure: a.Failure, CreatedAt: a.CreatedAt.Unix(), UpdatedAt: a.UpdatedAt.Unix(),
			Persona: a.Persona})
		if via := a.ClaimedVia; via != nil && strings.HasPrefix(a.HumanActor, work.ActorViaSession) {
			out.Assignments[len(out.Assignments)-1].ClaimedVia = claimedViaWire(via)
		}
	}
	for _, d := range v.Documents {
		out.Documents = append(out.Documents, workV2DocumentWire{ID: d.ID, Role: d.Role, Title: d.Title, Body: d.Body,
			Reference: d.Reference, Position: d.Position, Version: d.Version, CreatedAt: d.CreatedAt.Unix()})
	}
	for _, image := range v.Images {
		out.Images = append(out.Images, workV2ImageWire{ID: image.ID, Title: image.Title, MediaType: image.MediaType,
			ByteCount: image.ByteCount, Width: image.Width, Height: image.Height, Position: image.Position,
			CreatedBy: image.CreatedBy, CreatedAt: image.CreatedAt.Unix()})
	}
	for _, st := range v.Steps {
		out.Steps = append(out.Steps, workV2StepWire{ID: st.ID, Title: st.Title, Done: st.Done, Status: st.Status(), CancelledAt: optionalUnix(st.CancelledAt), CancelledBy: st.CancelledBy, CancelReason: st.CancelReason, Position: st.Position,
			CreatedBy: st.CreatedBy, CompletedBy: st.CompletedBy, CompletedAt: optionalUnix(st.CompletedAt), Version: st.Version})
	}
	for _, e := range v.Events {
		out.Events = append(out.Events, workV2EventWire{Seq: e.Seq, Kind: e.Kind, Actor: e.Actor,
			PreviousVersion: e.PreviousVersion, NextVersion: e.NextVersion, Payload: json.RawMessage(e.Payload), At: e.At.Unix()})
	}
	return out
}

func (s *Server) writeWorkV2Error(w http.ResponseWriter, err error) {
	var we *app.WorkError
	if errors.As(err, &we) {
		if len(we.Fields) > 0 {
			markRefusalCode(w, we.Code)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(we.Status)
			_ = json.NewEncoder(w).Encode(struct {
				contract.Refusal
				Fields []string `json:"fields"`
			}{contract.Refusal{Error: we.Code, Detail: we.Message}, we.Fields})
			return
		}
		if we.RawMessage {
			writeRawRefusal(w, we.Status, we.Code, we.Message)
		} else {
			writeRefusal(w, we.Status, we.Code, we.Message)
		}
		return
	}
	writeRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The work system could not complete that operation.")
}

func assignmentErrorWire(err error) map[string]string {
	code, message := "assignment_failed", err.Error()
	key := ""
	var workErr *app.WorkError
	if errors.As(err, &workErr) {
		code, message = workErr.Code, workErr.Message
		if !workErr.RawMessage {
			key = fixedRefusalKey(message)
		}
	}
	result := map[string]string{"code": code, "message": message}
	if key != "" {
		result["detail_key"] = key
	}
	return result
}

func requirePersonWorkV2(w http.ResponseWriter, r *http.Request) (string, bool) {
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

// workV2Route is mounted below /v1/work/v2/ while v1 remains compiled for the
// explicit reset. The Console reads only this surface after cutover.
func (s *Server) workV2Route(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(routePath(r), "/v1/work/v2/"), "/")
	parts := strings.Split(rest, "/")
	switch {
	case rest == "items":
		if r.Method == http.MethodGet {
			s.workV2List(w, r)
		} else if r.Method == http.MethodPost {
			s.workV2Create(w, r)
		} else {
			writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Items are read with GET and created with POST.")
		}
	case len(parts) == 2 && parts[0] == "images" && workID(parts[1]):
		s.workV2ReferenceImage(w, r, parts[1])
	case len(parts) == 2 && parts[0] == "items" && workID(parts[1]):
		if r.Method == http.MethodGet {
			s.workV2Item(w, r, parts[1])
		} else if r.Method == http.MethodPatch {
			s.workV2Edit(w, r, parts[1], true)
		} else {
			writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "An item is read with GET and edited with PATCH.")
		}
	case len(parts) == 3 && parts[0] == "items" && workID(parts[1]):
		if parts[2] == "gate-export" {
			s.workV2GateExport(w, r, parts[1])
		} else if parts[2] == "gate-purge" {
			s.workV2GatePurge(w, r, parts[1])
		} else if parts[2] == "gate-decision" {
			s.workV2GateDecision(w, r, parts[1], true)
		} else if parts[2] == "images" {
			s.workV2AddImage(w, r, parts[1])
		} else if parts[2] == "seen" {
			s.workV2Seen(w, r, parts[1])
		} else if parts[2] == "persona-suggestion" {
			s.workV2PersonaSuggestion(w, r, parts[1])
		} else {
			s.workV2PersonAction(w, r, parts[1], parts[2])
		}
	case len(parts) == 4 && parts[0] == "items" && workID(parts[1]) && parts[2] == "images" && workID(parts[3]):
		s.workV2DeleteImage(w, r, parts[1], parts[3])
	case len(parts) >= 2 && parts[0] == "session-todos":
		s.workV2SessionTodos(w, r, parts[1:])
	case len(parts) >= 2 && parts[0] == "human-interventions":
		s.workV2HumanInterventions(w, r, parts[1:])
	case len(parts) >= 2 && parts[0] == "agent":
		s.workV2Agent(w, r, parts[1:])
	case rest == "proposals":
		s.workV2Proposals(w, r)
	case len(parts) == 3 && parts[0] == "proposals":
		s.workV2ResolveProposal(w, r, parts[1], parts[2])
	case rest == "reset":
		s.workV2Reset(w, r)
	default:
		writeNoSuchRoute(w, r)
	}
}

// workV2Seen is the person's receipt for opening an item's detail: what a
// Session card shows as waiting for acceptance stops waiting on every device.
// The phase is the one the person was shown; a view that answers after the
// item moved on marks nothing. It is idempotent by nature, so it takes no
// Idempotency-Key, and a repeat is `marked: false`, not a refusal.
func (s *Server) workV2Seen(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "An item is marked seen with POST.")
		return
	}
	if _, ok := requirePersonWorkV2(w, r); !ok {
		return
	}
	var body struct {
		Phase string `json:"phase"`
	}
	if _, ok := readWorkV2Body(w, r, &body); !ok {
		return
	}
	// Only the phases a Session card can show as awaiting acceptance take a receipt.
	if phase := work.Phase(body.Phase); phase != work.PhaseDeploying && phase != work.PhaseDone {
		writeRefusal(w, http.StatusBadRequest, "invalid_phase", "Only an item shown in deploying or done is marked seen.")
		return
	}
	marked, err := s.store.MarkWorkV2PhaseSeen(r.Context(), id, work.Phase(body.Phase), time.Now())
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "marked": marked})
}

func (s *Server) workV2GateExport(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Verification detail is exported with GET.")
		return
	}
	if _, ok := requirePersonWorkV2(w, r); !ok {
		return
	}
	export, err := s.store.ExportWorkGateDetails(r.Context(), id)
	if err != nil {
		s.writeWorkV2Error(w, workV2GateStoreError(err))
		return
	}
	writeJSON(w, map[string]any{"ok": true, "manifest": map[string]any{"item_id": export.ItemID,
		"item_version": export.ItemVersion, "sha256": export.SHA256, "byte_count": export.ByteCount,
		"round_count": export.RoundCount}, "document": string(export.Document)})
}

func (s *Server) workV2GatePurge(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Exported verification detail is purged with POST.")
		return
	}
	actor, ok := requirePersonWorkV2(w, r)
	if !ok {
		return
	}
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		SHA256          string `json:"sha256"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	purged, err := s.store.PurgeWorkGateDetails(r.Context(), id, body.ExpectedVersion, body.SHA256,
		time.Now().UTC().Truncate(time.Second))
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, workV2GateStoreError(err))
		return
	}
	answer, _ := json.Marshal(map[string]any{"ok": true, "purged_rounds": purged, "sha256": body.SHA256})
	if err := s.store.CompleteReceipt(r.Context(), k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}); err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func workV2GateStoreError(err error) error {
	switch {
	case errors.Is(err, store.ErrConflict):
		return &app.WorkError{Status: http.StatusConflict, Code: "version_or_manifest_conflict",
			Message: "The item or eligible verification export changed; export it again before purging."}
	case errors.Is(err, store.ErrNoWorkV2):
		return &app.WorkError{Status: http.StatusNotFound, Code: "item_not_found", Message: "No such work item."}
	default:
		return err
	}
}

func (s *Server) workV2GateDecision(w http.ResponseWriter, r *http.Request, id string, person bool) {
	if r.Method != http.MethodPost {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "A verification decision is made with POST.")
		return
	}
	actor := ""
	if person {
		var ok bool
		actor, ok = requirePersonWorkV2(w, r)
		if !ok {
			return
		}
	}
	var body contract.WorkGateDecisionRequest
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	if !person {
		actor = body.SessionID
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	view, err := s.workV2().DecideWorkGate(r.Context(), id, body, person)
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	answer := workV2Answer(s.workV2ItemProjector(r.Context())(view))
	if err := s.store.CompleteReceipt(r.Context(), k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}); err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

// referenceImageFileRefusal names a reference image whose row is there and
// whose file is not, or is not the bytes the row recorded. It is 410: the
// picture was stored and cannot be served again, and asking again will not
// bring it back — not a 500, and never an empty picture.
func proposalV2Of(p work.ProposalV2) map[string]any {
	return map[string]any{"id": p.ID, "project_id": p.ProjectID, "project_path": p.ProjectPath, "kind": p.Kind,
		"title": p.Title, "description": p.Description, "reason": p.Reason, "suggested_acceptance": p.SuggestedAcceptance,
		"session_id": p.SessionID, "source_work_id": p.SourceWorkID, "source_todo_id": p.SourceTodoID, "state": p.State,
		"accepted_work_id": p.AcceptedWorkID, "created_at": p.CreatedAt.Unix(), "resolved_at": optionalUnix(p.ResolvedAt), "version": p.Version}
}

func (s *Server) workV2Proposals(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Proposals are read with GET.")
		return
	}
	rows, truncated, err := s.workV2().Proposals(r.Context(), r.URL.Query().Get("state"))
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, p := range rows {
		out = append(out, proposalV2Of(p))
	}
	writeJSON(w, map[string]any{"ok": true, "rows": out, "truncated": truncated})
}

func (s *Server) workV2ResolveProposal(w http.ResponseWriter, r *http.Request, id, decision string) {
	if r.Method != http.MethodPost {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "A proposal is resolved with POST.")
		return
	}
	actor, ok := requirePersonWorkV2(w, r)
	if !ok {
		return
	}
	var body struct {
		Title               string `json:"title"`
		Description         string `json:"description"`
		SuggestedAcceptance string `json:"suggested_acceptance"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	itemOf := s.workV2ItemProjector(r.Context())
	var answer []byte
	v, err := s.workV2().ResolveProposal(r.Context(), id, actor, app.ProposalDecisionV2{Decision: decision,
		Title: body.Title, Description: body.Description, SuggestedAcceptance: body.SuggestedAcceptance}, func(v app.WorkV2View) (store.ReceiptKey, store.ReceiptAnswer, bool) {
		answer = workV2Answer(itemOf(v))
		if decision == "reject" {
			answer, _ = json.Marshal(map[string]any{"ok": true, "rejected": id})
		}
		return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
	})
	_ = v
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	if decision == "reject" && len(answer) == 0 {
		answer, _ = json.Marshal(map[string]any{"ok": true, "rejected": id})
		_ = s.store.CompleteReceipt(r.Context(), k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *Server) workV2List(w http.ResponseWriter, r *http.Request) {
	q, ok := workQuery(w, r, "project", "owner", "terminal", "status", "q", "cursor", "view")
	if !ok {
		return
	}
	if q["view"] != "" && q["view"] != "cards-v1" {
		writeRawRefusal(w, http.StatusBadRequest, "bad_request", "Unknown or repeated query field "+"view"+".")
		return
	}
	status := q["status"]
	if status == "" {
		status = "open"
		if q["terminal"] == "true" {
			status = "all"
		}
	}
	// Owner/terminal reads are Session projections and keep the complete internal
	// page. The Console's Board read is the cursor-bounded public projection.
	if q["owner"] != "" || q["terminal"] == "true" {
		s.workV2ListProjection(w, r, q, status)
		return
	}
	readPage := s.workV2().ListPage
	if q["view"] == "cards-v1" {
		readPage = s.workV2().ListCardsPage
	}
	page, err := readPage(r.Context(), q["project"], status, q["q"], q["cursor"])
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	out := struct {
		OK        bool           `json:"ok"`
		Rows      []any          `json:"rows"`
		Counts    map[string]int `json:"counts"`
		Next      *string        `json:"next_cursor"`
		PageSize  int            `json:"page_size"`
		Truncated bool           `json:"truncated"`
	}{OK: true, Rows: []any{}, Counts: map[string]int{}, Next: optionalString(page.Next),
		PageSize: app.WorkV2ListPageLimit, Truncated: page.Next != ""}
	var itemOf func(app.WorkV2View) workV2ItemWire
	if len(page.Rows) > 0 {
		itemOf = s.workV2ItemProjector(r.Context())
	}
	for _, row := range page.Rows {
		wire := itemOf(row)
		if q["view"] == "cards-v1" {
			out.Rows = append(out.Rows, workV2CardOf(wire))
		} else {
			out.Rows = append(out.Rows, wire)
		}
		out.Counts[wire.Area]++
	}
	writeJSON(w, out)
}

func (s *Server) workV2ListProjection(w http.ResponseWriter, r *http.Request, q map[string]string, status string) {
	rows, truncated, err := s.workV2().List(r.Context(), q["project"], q["owner"], status, q["q"])
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	out := struct {
		OK        bool             `json:"ok"`
		Rows      []workV2ItemWire `json:"rows"`
		Counts    map[string]int   `json:"counts"`
		Truncated bool             `json:"truncated"`
	}{OK: true, Rows: []workV2ItemWire{}, Counts: map[string]int{}, Truncated: truncated}
	var itemOf func(app.WorkV2View) workV2ItemWire
	if len(rows) > 0 {
		itemOf = s.workV2ItemProjector(r.Context())
	}
	for _, row := range rows {
		wire := itemOf(row)
		out.Rows = append(out.Rows, wire)
		out.Counts[wire.Area]++
	}
	writeJSON(w, out)
}

func (s *Server) workV2Item(w http.ResponseWriter, r *http.Request, id string) {
	v, err := s.workV2().Item(r.Context(), id)
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "item": s.workV2ItemProjector(r.Context())(v)})
}

const (
	workV2BodyLimit      = capacity.WorkV2BodyBytes
	workV2ImageBodyLimit = capacity.WorkV2ImageBodyBytes
	workV2ImageByteLimit = 5 << 20
)

func readWorkV2Body(w http.ResponseWriter, r *http.Request, into any) ([]byte, bool) {
	return readWorkV2BodyAtMost(w, r, into, workV2BodyLimit, "A work-system request is at most 96 KiB.")
}

func readWorkV2BodyAtMost(w http.ResponseWriter, r *http.Request, into any, limit int64, message string) ([]byte, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		writeRefusal(w, http.StatusRequestEntityTooLarge, "body_too_large", message)
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		message := "The body is not a valid work-system request."
		// encoding/json spells a field DisallowUnknownFields refused as
		// `json: unknown field "x"`; naming it tells the caller what to drop
		// instead of leaving it to guess at the whole body.
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			message = "The body is not a valid work-system request: this route does not take the field " + field + "."
			writeRawRefusal(w, http.StatusBadRequest, "invalid_request", message)
			return nil, false
		}
		writeRefusal(w, http.StatusBadRequest, "invalid_request", message)
		return nil, false
	}
	// Every version the store issues is positive. A negative one is refused
	// here, so no body can name app.AnyVersion and skip the comparison an
	// omitted version on an Agent route deliberately skips.
	var version struct {
		ExpectedVersion *int64 `json:"expected_version"`
	}
	if json.Unmarshal(raw, &version) == nil && version.ExpectedVersion != nil && *version.ExpectedVersion < 0 {
		writeRefusal(w, http.StatusBadRequest, "invalid_request",
			"The body is not a valid work-system request: expected_version is a positive version, or omitted on an Agent route.")
		return nil, false
	}
	return raw, true
}

func writeReceiptReplay(w http.ResponseWriter, a *store.ReceiptAnswer) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Idempotent-Replayed", "true")
	w.WriteHeader(a.Status)
	_, _ = w.Write(a.Body)
}

func (s *Server) beginWorkV2Write(w http.ResponseWriter, r *http.Request, actor string, raw []byte) (store.ReceiptKey, bool) {
	k, ok := workKey(w, r, actor)
	if !ok {
		return store.ReceiptKey{}, false
	}
	replay, proceed := s.claimOnce(w, r, k, requestDigest([]byte(r.Method), []byte(routePath(r)), raw),
		store.ReceiptPolicy{}, "idempotency_key_reused")
	if replay != nil {
		writeReceiptReplay(w, replay)
		return store.ReceiptKey{}, false
	}
	return k, proceed
}

func workV2Answer(v workV2ItemWire) []byte {
	b, _ := json.Marshal(map[string]any{"ok": true, "item": v})
	return b
}

func workV2CompletionEffect(v app.WorkV2View, session, language string) store.Effect {
	terminal := ""
	for _, assignment := range v.Assignments {
		if assignment.State == "active" && assignment.SessionID == session {
			terminal = assignment.TerminalID
			break
		}
	}
	title := productcopy.Format(language, "board.title", nil)
	body := productcopy.Format(language, "board.body", map[string]string{"title": v.Item.Title})
	payload, _ := json.Marshal(orchestrator.WorkItemCompletedPush{WorkID: v.Item.ID, Terminal: terminal,
		Title: title, Body: body, Tag: "work-item-" + v.Item.ID})
	return store.Effect{Kind: orchestrator.EffectWorkItemCompletedPush, Subject: v.Item.ID, Payload: payload}
}
