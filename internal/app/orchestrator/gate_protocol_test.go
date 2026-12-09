package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/snippet"
)

func gateFixture(t *testing.T, repo string) (*brokerstate.GateOrigin, string, string) {
	t.Helper()
	commit := gitIn(t, repo, "rev-parse", "HEAD")
	tree := gitIn(t, repo, "rev-parse", "HEAD^{tree}")
	criteria := "The exact candidate passes its focused checks."
	digest := digestGate([]byte(criteria))
	return &brokerstate.GateOrigin{
		Origin: brokerstate.TaskKindVerificationGate, RoundID: "a7111111-1111-4111-8111-111111111111", Attempt: 0,
		BaseCommit: commit,
		Acceptance: contract.WorkGateAcceptance{Criteria: criteria, Version: 1, Digest: digest},
		Candidate: contract.WorkGateCandidateReceipt{
			Repository: repo, Worktree: repo, Branch: "feature/candidate", Commit: commit, Tree: tree,
			AssignmentID: "a7222222-2222-4222-8222-222222222222", OwnerSessionID: rootConversation,
			Cycle: 1, CriteriaVersion: 1, CriteriaDigest: digest, CreatedAt: time.Now().Unix(),
		},
	}, commit, tree
}

func gateBriefMap(g *brokerstate.GateOrigin) map[string]any {
	return map[string]any{
		"kind": brokerstate.TaskKindVerificationGate, "assistant": "codex", "permission_mode": "full",
		"isolation": brokerstate.IsolationWorktree, "claims": []string{}, "verification_gate": g,
	}
}

func TestGateAdmissionPinsTheCandidateAndReadOnlyLaunch(t *testing.T) {
	b, ctx := newTestBroker(t)
	b.Dispatch.Executable = filepath.Join(t.TempDir(), "bin", "clawdline")
	repo := gitRepo(t)
	id := "a7333333-3333-4333-8333-333333333333"
	g, commit, _ := gateFixture(t, repo)
	writeBrief(t, b, id, repo, gateBriefMap(g))
	r, err := b.Dispatch.ReadDraft(id)
	if err != nil || r.Gate == nil || r.Gate.Candidate.Commit != commit {
		t.Fatalf("gate draft: %+v, %v", r.Gate, err)
	}
	commitFile(t, repo, "moved.go", "package a\n")
	w, _, err := b.Dispatch.PlanGateWorktree(ctx, r)
	if err != nil || w.Base != commit || !w.Detached || w.Branch != "" {
		t.Fatalf("planned checker after HEAD moved: %+v, %v", w, err)
	}
	r.Dir = b.Ledger.Resources.Tasks.Path(id)
	r.Repository = w.Repository
	r.Worktree = w
	launch, _ := projects.Admit(projects.LaunchRequest{ProjectRoot: w.Path, Assistant: "codex"})
	line := shellCommandWithExecutable(project.Launch(launch), r, taskRoot(b.Ledger.Resources.Tasks), w.Path, b.Dispatch.TaskExecutable())
	wantFilesystem := `permissions.clawdline-gate.filesystem={` + strings.Join([]string{
		strconv.Quote(":minimal") + `="read"`,
		strconv.Quote(w.Path) + `="read"`,
		strconv.Quote(r.Dir) + `="read"`,
		strconv.Quote(filepath.Join(repo, ".git")) + `="read"`,
		strconv.Quote(b.Dispatch.TaskExecutable()) + `="read"`,
		strconv.Quote(filepath.Join(r.Dir, "work", "build")) + `="write"`,
		strconv.Quote(filepath.Join(r.Dir, "work", "cache")) + `="write"`,
		strconv.Quote(filepath.Join(r.Dir, "work", "tmp")) + `="write"`,
	}, ",") + `}`
	if !strings.Contains(line, wantFilesystem) {
		t.Fatalf("checker filesystem profile is not the exact closed set\nwant: %s\n got: %s", wantFilesystem, line)
	}
	for _, want := range []string{
		"--strict-config", `default_permissions="clawdline-gate"`,
		`permissions.clawdline-gate.filesystem=`, `":minimal"="read"`,
		strconv.Quote(w.Path) + `="read"`,
		strconv.Quote(r.Dir) + `="read"`,
		strconv.Quote(filepath.Join(repo, ".git")) + `="read"`,
		strconv.Quote(b.Dispatch.TaskExecutable()) + `="read"`,
		`features.network_proxy=true`, `permissions.clawdline-gate.network.enabled=true`,
		`permissions.clawdline-gate.network.domains=`, `"127.0.0.1"="allow"`,
		"work/build", "work/cache", "work/tmp", "--ask-for-approval never",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("read-only launch is missing %q: %s", want, line)
		}
	}
	for _, forbidden := range []string{`":root"`, "--sandbox", "workspace-write", "--add-dir"} {
		if strings.Contains(line, forbidden) {
			t.Errorf("read-only launch contains %q: %s", forbidden, line)
		}
	}

	brief := b.Dispatch.ChildBrief(r, w.Path)
	for _, instructions := range []string{snippet.ReviewAssessment, snippet.IntegrationReviewInstructions, snippet.ReviewEvidenceLimits, "You remain this round's ONE checker"} {
		if !strings.Contains(brief, instructions) {
			t.Fatalf("immutable checker omitted its scope or D instructions: %q", instructions)
		}
	}
	if !strings.Contains(brief, commit) || !strings.Contains(brief, "## Submit one closed verdict") {
		t.Fatal("review guidance lost frozen identity or closed verdict")
	}

	badID := "a7444444-4444-4444-8444-444444444444"
	bad := gateBriefMap(g)
	bad["assistant"] = "claude"
	writeBrief(t, b, badID, repo, bad)
	if _, err := b.Dispatch.ReadDraft(badID); refusalCode(err) != "bad_gate_origin" {
		t.Fatalf("non-Codex gate: %v", err)
	}
}

func storedGateTask(t *testing.T, b *Broker, repo, id string) (brokerstate.Record, string) {
	t.Helper()
	g, commit, _ := gateFixture(t, repo)
	path := filepath.Join(t.TempDir(), "checker")
	if err := b.Ledger.Resources.Git.AddDetachedWorktree(ctxForTest(), repo, path, commit); err != nil {
		t.Fatal(err)
	}
	r := brokerstate.Record{
		Protocol:        brokerstate.Protocol,
		ID:              id,
		Kind:            brokerstate.TaskKindVerificationGate,
		Assistant:       "codex",
		PermissionMode:  "ask",
		Claims:          []string{},
		Isolation:       brokerstate.IsolationWorktree,
		LeaseScope:      brokerstate.LeaseWorktree,
		ProjectDir:      repo,
		Repository:      repo,
		Title:           "check",
		Instructions:    "verify",
		TimeoutMinutes:  30,
		CreatedAt:       time.Now(),
		State:           model.StateBriefed,
		Worktree:        &brokerstate.Worktree{Repository: repo, Path: path, Base: commit, Head: commit, Detached: true},
		Dir:             b.Ledger.Resources.Tasks.Path(id),
		RecordOwnership: brokerstate.RecordOwnership{Gate: g},
	}
	if err := b.Ledger.Save(ctxForTest(), r, brokerstate.HashSecret(w1Secret), "task.briefed"); err != nil {
		t.Fatal(err)
	}
	return r, commit
}

func ctxForTest() context.Context { return context.Background() }

func gateResultBody(t *testing.T, r brokerstate.Record, artifact string) []byte {
	t.Helper()
	claim := contract.WorkGateClaim{Criterion: r.Gate.Acceptance.Criteria, State: contract.WorkGateClaimStatePassed,
		Evidence: []string{"focused check passed"}, EvidenceArtifacts: []string{}, Reason: ""}
	if artifact != "" {
		claim.EvidenceArtifacts = []string{artifact}
	}
	result := contract.WorkGateResult{
		RoundID: r.Gate.RoundID, TaskID: r.ID, CandidateCommit: r.Gate.Candidate.Commit,
		CandidateTree: r.Gate.Candidate.Tree, CriteriaVersion: r.Gate.Acceptance.Version,
		CriteriaDigest: r.Gate.Acceptance.Digest, Verdict: contract.WorkGateVerdictPASS,
		Claims: []contract.WorkGateClaim{claim}, Summary: "candidate verified",
	}
	body, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestGateDispatchReplayRefusesADifferentImmutableIdentity(t *testing.T) {
	b, _ := newTestBroker(t)
	repo := gitRepo(t)
	gate, _, _ := gateFixture(t, repo)
	id := "a7666666-6666-4666-8666-666666666666"
	brief := brokerstate.Record{
		Protocol:            brokerstate.Protocol,
		ID:                  id,
		Kind:                brokerstate.TaskKindVerificationGate,
		Assistant:           "codex",
		PermissionMode:      "ask",
		Claims:              []string{},
		Isolation:           brokerstate.IsolationWorktree,
		ProjectDir:          repo,
		Title:               "check",
		Instructions:        "verify",
		TimeoutMinutes:      30,
		WorkID:              "a7777777-7777-4777-8777-777777777777",
		CreatedAt:           time.Now(),
		RecordLaunchOptions: brokerstate.RecordLaunchOptions{Persona: "reality-checker"},
		RecordOwnership:     brokerstate.RecordOwnership{Gate: gate},
	}.Brief()
	if _, err := b.Ledger.Resources.Tasks.Write(brief, ""); err != nil {
		t.Fatal(err)
	}
	changed := *gate
	changed.Candidate.Commit = strings.Repeat("f", 40)
	_, err := b.Coordination.DispatchGate(context.Background(), dispatchsvc.GateDispatch{TaskID: id, WorkID: brief.WorkID,
		Persona: brief.Persona, Gate: changed})
	if refusalCode(err) != "gate_replay_mismatch" {
		t.Fatalf("different replay identity = %v", err)
	}
}

func TestGateResultRecoversAfterPersistenceAndIgnoresOrdinaryResult(t *testing.T) {
	b, ctx := newTestBroker(t)
	repo := gitRepo(t)
	id := "a7555555-5555-4555-8555-555555555555"
	r, _ := storedGateTask(t, b, repo, id)
	r.Dir = b.Ledger.Resources.Tasks.Path(id)
	evidence := []byte("test output")
	meta := contract.WorkGateEvidenceSubmission{ArtifactID: "focused-log", MediaType: "text/plain",
		ByteCount: int64(len(evidence)), Sha256: digestGate(evidence)}
	if _, err := b.Coordination.SubmitGateEvidence(ctx, id, w1Secret, "evidence-key", meta, bytes.NewReader(evidence)); err != nil {
		t.Fatal(err)
	}
	// The caller can discard the first response and replay the same intent.
	if receipt, err := b.Coordination.SubmitGateEvidence(ctx, id, w1Secret, "evidence-key", meta, bytes.NewReader(evidence)); err != nil || !receipt.Replayed {
		t.Fatalf("evidence replay after response loss: %+v, %v", receipt, err)
	}

	// A direct malformed ordinary result has no gate authority and is ignored
	// by the collector rather than being interpreted as a gate verdict.
	if err := os.MkdirAll(b.Ledger.Resources.Tasks.Path(id), 0o700); err != nil {
		t.Fatal(err)
	}
	direct := `{malformed ordinary result`
	if err := os.WriteFile(filepath.Join(b.Ledger.Resources.Tasks.Path(id), "result.json"), []byte(direct), 0o600); err != nil {
		t.Fatal(err)
	}
	if settled, err := b.Beat.Collect(ctx, r); settled || !errors.Is(err, taskdir.ErrNoResult) {
		t.Fatalf("ordinary result settled gate: settled=%v err=%v", settled, err)
	}

	body := gateResultBody(t, r, "focused-log")
	originalTasks := b.Ledger.Store.Tasks
	b.Ledger.Store.Tasks = failedGateSettlement{BrokerTaskRepository: originalTasks}
	if _, err := b.Coordination.SubmitGateResult(ctx, id, w1Secret, "result-key", body); err == nil {
		t.Fatal("expected the durable verdict's first settlement to fail")
	}
	b.Ledger.Store.Tasks = originalTasks
	before, _, _ := b.Ledger.Record(ctx, id)
	if before.State != model.StateBriefed {
		t.Fatalf("settled despite injected boundary: %s", before.State)
	}
	restarted := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     b.Ledger.Store,
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: b.Ledger.Resources.Tasks, Git: b.Ledger.Resources.Git},
			Dir:       b.Ledger.Dir,
		},
		Host: brokerstate.SessionHost{
			Live: b.Host.Live,
		},
	})
	receipt, err := restarted.Coordination.SubmitGateResult(ctx, id, w1Secret, "result-key", body)
	if err != nil || !receipt.Replayed {
		t.Fatalf("replay after response loss: %+v, %v", receipt, err)
	}
	after, _, _ := b.Ledger.Record(ctx, id)
	if after.State != model.StateSuccess || after.Result == nil || after.Result.GateVerdict == nil || after.Landing != nil {
		t.Fatalf("settled gate record: %+v", after)
	}
	if _, err := b.ResourceService().PreservationDigest(ctx, id); err != nil {
		t.Fatal("durable gate result was not preservation proof", err)
	}
	if err := b.Ledger.Resources.Tasks.PurgeGateSubmissions(id); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ResourceService().PreservationDigest(ctx, id); err == nil {
		t.Fatal("missing gate submission still authorized scratch cleanup")
	}

}

func TestGateCheckoutAndTaskRootAreReadOnlyExceptScratch(t *testing.T) {
	b, _ := newTestBroker(t)
	repo := gitRepo(t)
	id := "a7888888-8888-4888-8888-888888888888"
	r, _ := storedGateTask(t, b, repo, id)
	r.Dir = b.Ledger.Resources.Tasks.Path(id)
	t.Cleanup(func() {
		_ = makeTreeOwnerWritable(r.Worktree.Path)
		_ = makeTreeOwnerWritable(b.Ledger.Dir)
	})
	if _, err := b.Ledger.Resources.Tasks.Write(r.Brief(), "checker brief"); err != nil {
		t.Fatal(err)
	}
	if err := b.Coordination.PrepareGateReadonly(r); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(r.Worktree.Path, "a.go"), filepath.Join(r.Dir, "CHILD.md"), r.Worktree.Path, r.Dir} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s remained writable: %o", path, info.Mode().Perm())
		}
	}
	scratch := b.Ledger.GateScratch(id)
	for _, path := range []string{scratch.Build, scratch.Cache, scratch.Temp} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("scratch %s mode = %o, want 700", path, info.Mode().Perm())
		}
	}
}

func TestGateChangedTreeAndWrongIdentityNeverSettle(t *testing.T) {
	b, ctx := newTestBroker(t)
	repo := gitRepo(t)
	id := "a7666666-6666-4666-8666-666666666666"
	r, _ := storedGateTask(t, b, repo, id)
	body := gateResultBody(t, r, "")
	wrong := bytes.Replace(body, []byte(r.Gate.Acceptance.Digest), []byte(strings.Repeat("e", 64)), 1)
	if _, err := b.Coordination.SubmitGateResult(ctx, id, w1Secret, "wrong", wrong); refusalCode(err) != "gate_identity_mismatch" {
		t.Fatalf("wrong digest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(r.Worktree.Path, "untracked.txt"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Coordination.SubmitGateResult(ctx, id, w1Secret, "changed", body); refusalCode(err) != "gate_candidate_changed" {
		t.Fatalf("changed tree: %v", err)
	}
	after, _, _ := b.Ledger.Record(ctx, id)
	if after.State != model.StateBriefed {
		t.Fatalf("changed tree settled as %s", after.State)
	}
}

func TestGateEvidenceAdmissionRefusesOversizeAndCountAbuse(t *testing.T) {
	b, ctx := newTestBroker(t)
	repo := gitRepo(t)
	id := "a7655555-5555-4655-8655-555555555555"
	_, _ = storedGateTask(t, b, repo, id)

	tooLarge := contract.WorkGateEvidenceSubmission{
		ArtifactID: "oversize", MediaType: "application/octet-stream",
		ByteCount: contract.WorkGateEvidenceArtifactBytesLimit + 1, Sha256: digestGate(nil),
	}
	if _, err := b.Coordination.SubmitGateEvidence(ctx, id, w1Secret, "oversize-key", tooLarge, bytes.NewReader(nil)); refusalCode(err) != "gate_evidence_artifact_too_large" {
		t.Fatalf("oversize evidence: %v", err)
	}

	empty := contract.WorkGateEvidenceSubmission{MediaType: "text/plain", ByteCount: 0, Sha256: digestGate(nil)}
	for i := range contract.WorkGateEvidenceArtifactsPerTaskLimit {
		empty.ArtifactID = fmt.Sprintf("artifact-%d", i)
		if _, err := b.Coordination.SubmitGateEvidence(ctx, id, w1Secret, fmt.Sprintf("key-%d", i), empty, bytes.NewReader(nil)); err != nil {
			t.Fatalf("artifact %d: %v", i, err)
		}
	}
	empty.ArtifactID = "one-too-many"
	if _, err := b.Coordination.SubmitGateEvidence(ctx, id, w1Secret, "overflow-key", empty, bytes.NewReader(nil)); refusalCode(err) != "gate_evidence_artifacts_full" {
		t.Fatalf("artifact count overflow: %v", err)
	}
}

func TestGateRespawnHasOnePersistentDescendantAndNeverMovesCandidate(t *testing.T) {
	b, ctx := newTestBroker(t)
	t.Cleanup(func() { _ = makeTreeOwnerWritable(b.Ledger.Dir) })
	repo := gitRepo(t)
	original := "a7777777-7777-4777-8777-777777777777"
	g, commit, _ := gateFixture(t, repo)
	writeBrief(t, b, original, repo, gateBriefMap(g))
	r, err := b.Dispatch.ReadDraft(original)
	if err != nil {
		t.Fatal(err)
	}
	r.State, r.CreatedAt, r.Dir, r.Repository = model.StateSpawnFailed, time.Now(), b.Ledger.Resources.Tasks.Path(original), repo
	if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret(w1Secret), "task.spawn_failed"); err != nil {
		t.Fatal(err)
	}
	commitFile(t, repo, "head-moved.go", "package a\n")

	var wg sync.WaitGroup
	results := make(chan dispatchsvc.Respawned, 2)
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := b.Dispatch.Respawn(ctx, original, "")
			if err != nil {
				errs <- err
				return
			}
			results <- out
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	if len(results) != 1 || len(errs) != 1 {
		t.Fatalf("concurrent gate respawns: successes=%d errors=%d", len(results), len(errs))
	}
	out := <-results
	if out.Record.Worktree == nil || out.Record.Worktree.Base != commit || !out.Record.Worktree.Detached ||
		out.Record.Gate == nil || out.Record.Gate.Candidate.Commit != commit || out.Record.Gate.FamilyID != original ||
		out.Record.Gate.Attempt != 1 {
		t.Fatalf("respawn moved candidate: %+v", out.Record)
	}
	if err := <-errs; refusalCode(err) != "gate_respawn_exhausted" {
		t.Fatalf("second concurrent respawn: %v", err)
	}
}

type failedGateSettlement struct {
	brokerstate.BrokerTaskRepository
}

func (failedGateSettlement) UpdateBrokerTask(context.Context, string, func(ports.BrokerTaskTx, ledger.BrokerRow) (*ledger.BrokerWrite, error)) (ledger.BrokerRow, []int64, error) {
	return ledger.BrokerRow{}, nil, errors.New("injected settlement write failure")
}
