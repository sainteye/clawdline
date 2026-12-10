package projectassistanthost

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type multiProjectResolver struct {
	fixtureResolver
	rows         []pa.ProjectResolution
	ownAmbiguous *atomic.Bool
}

func (r multiProjectResolver) Resolve(ctx context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
	res, err := r.fixtureResolver.Resolve(ctx, q)
	if err == nil && r.ownAmbiguous != nil && r.ownAmbiguous.Load() {
		res.AmbiguousName = true
	}
	return res, err
}

func (r multiProjectResolver) ResolveTeamFolder(_ context.Context, _ string, _ string) (pa.ProjectResolution, error) {
	return pa.ProjectResolution{}, failure(pa.NotFound, "project")
}

func (r multiProjectResolver) ListRegisteredProjects(_ context.Context, _ string) ([]pa.ProjectResolution, error) {
	return append([]pa.ProjectResolution(nil), r.rows...), nil
}

func TestHostListProjectsEnforcesPermissionsAndAmbiguityRules(t *testing.T) {
	otherUnique := filepath.Join(t.TempDir(), "alpha-repo")
	dupA := filepath.Join(t.TempDir(), "a", "shared-name")
	dupB := filepath.Join(t.TempDir(), "b", "shared-name")
	personalDir := filepath.Join(t.TempDir(), "personal-space")

	ownAmbiguous := &atomic.Bool{}
	var resolver multiProjectResolver
	n := startNative(t, func(f *hostFixture) {
		resolver = multiProjectResolver{
			fixtureResolver: fixtureResolver{f},
			ownAmbiguous:    ownAmbiguous,
			rows: []pa.ProjectResolution{
				{Scope: f.scope, Directory: f.repo},
				{Scope: pa.ProjectScope{MachineID: f.scope.MachineID, ProjectID: "proj-alpha", CanonicalID: "c-alpha", Kind: pa.RepositoryProject}, Directory: otherUnique},
				{Scope: pa.ProjectScope{MachineID: f.scope.MachineID, ProjectID: "proj-dup-a", CanonicalID: "c-dup-a", Kind: pa.RepositoryProject}, Directory: dupA},
				{Scope: pa.ProjectScope{MachineID: f.scope.MachineID, ProjectID: "proj-dup-b", CanonicalID: "c-dup-b", Kind: pa.RepositoryProject}, Directory: dupB},
				{Scope: pa.ProjectScope{MachineID: f.scope.MachineID, ProjectID: "proj-personal", CanonicalID: "c-personal", Kind: pa.PersonalWorkspace}, Directory: personalDir},
			},
		}
		f.o.Projects = resolver
		f.rawBroker.Host.Live = func(context.Context) []session.Session {
			return []session.Session{{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex, ConversationID: "worker-conv"}}
		}
	})

	// 1) Direct user turn with ProjectDispatchAskable: lists all registered
	// repository Projects (excluding non-repository workspaces), exposes full
	// paths ONLY on ambiguous basenames, and marks approval_required on others.
	listed, err := n.tools.ListProjects(t.Context())
	if err != nil {
		t.Fatalf("ListProjects on direct user turn: %v", err)
	}
	if len(listed) != 4 {
		t.Fatalf("listed count = %d (%+v), want 4 repository projects", len(listed), listed)
	}
	byID := map[string]app.ListedProject{}
	for _, p := range listed {
		byID[p.ID] = p
	}
	if _, leaked := byID["proj-personal"]; leaked {
		t.Fatalf("non-repository personal workspace leaked: %+v", listed)
	}
	own := byID[n.f.scope.ProjectID]
	if !own.Current || own.ApprovalRequired || own.AmbiguousName || own.DispatchProject != filepath.Base(n.f.repo) {
		t.Fatalf("current project entry = %+v", own)
	}
	alpha := byID["proj-alpha"]
	if alpha.Current || !alpha.ApprovalRequired || alpha.AmbiguousName || alpha.DispatchProject != "alpha-repo" {
		t.Fatalf("unique other project leaked path or wrong flags: %+v", alpha)
	}
	for _, id := range []string{"proj-dup-a", "proj-dup-b"} {
		dup := byID[id]
		if !dup.AmbiguousName || !dup.ApprovalRequired || !filepath.IsAbs(dup.DispatchProject) {
			t.Fatalf("ambiguous project %s should expose disambiguating path: %+v", id, dup)
		}
	}

	// 2) Dispatch a child task, verify resolved agent/model fields, then cancel
	// it end-to-end via Host -> WorkBridge -> Broker.
	s := fixtureReceive(t, n.f.p.sessions)
	link, err := n.tools.Dispatch(t.Context(), "host-cancel-dispatch", "Task to cancel", "Check files.", []string{})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if link.Agent == "" {
		t.Fatalf("dispatched link missing resolved agent: %+v", link)
	}
	waitHostChildOpening(t, n.f.rawBroker, link.TaskID)
	cancelledLink, err := n.tools.CancelWork(t.Context(), link.TaskID, "Stop now via host", "host-cancel-1")
	if err != nil {
		t.Fatalf("host CancelWork: %v", err)
	}
	if cancelledLink.State != pa.WorkFailed || cancelledLink.ReviewEndReason != "cancelled" {
		t.Fatalf("host CancelWork link = %+v, want failed/cancelled", cancelledLink)
	}

	// 3) Dispatch a second child task, finish it so a non-direct review turn
	// opens (HostNoticeOrigin without user message), and verify ListProjects on
	// that review turn ONLY returns the Bot's own Project (no cross-Project leak).
	link2, err := n.tools.Dispatch(t.Context(), "host-review-dispatch", "Task to review", "Check files.", []string{})
	if err != nil {
		t.Fatalf("dispatch 2: %v", err)
	}
	s.reply <- app.PromptResult{FinalText: "Dispatched."}
	fixtureEventually(t, func() bool {
		turn, err := n.f.h.store.Turn(t.Context(), n.bot.Key, n.prompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	waitHostChildOpening(t, n.f.rawBroker, link2.TaskID)
	_, secret, err := taskdir.LoadCredential(n.f.rawBroker.Ledger.Resources.Tasks.Path(link2.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.f.rawBroker.Ledger.Accept(t.Context(), link2.TaskID, secret); err != nil {
		t.Fatal(err)
	}
	reportBotWorkRound(t, n.f.rawBroker, link2.TaskID, "All checks passed.", 1)
	reviewTools := fixtureReceive(t, n.openedTools)
	reviewSession := fixtureReceive(t, n.f.p.sessions)
	reviewPrompt := fixtureReceive(t, n.f.p.sent)
	reviewProjects, err := reviewTools.ListProjects(t.Context())
	if err != nil {
		t.Fatalf("ListProjects on review turn: %v", err)
	}
	if len(reviewProjects) != 1 || reviewProjects[0].ID != n.f.scope.ProjectID || !reviewProjects[0].Current {
		t.Fatalf("non-direct review turn leaked other projects: %+v", reviewProjects)
	}
	// When the visible Project's basename collides with another registered
	// folder, single-project fallback exposes its absolute dispatch_project
	// without leaking the other folder.
	ownAmbiguous.Store(true)
	ambiguousOnly, err := reviewTools.ListProjects(t.Context())
	if err != nil {
		t.Fatalf("ListProjects on ambiguous single-project fallback: %v", err)
	}
	if len(ambiguousOnly) != 1 || !ambiguousOnly[0].AmbiguousName || ambiguousOnly[0].DispatchProject != n.f.repo {
		t.Fatalf("ambiguous single-project fallback = %+v, want absolute %q", ambiguousOnly, n.f.repo)
	}
	reviewSession.reply <- app.PromptResult{FinalText: "Reviewed."}
	fixtureEventually(t, func() bool {
		turn, err := n.f.h.store.Turn(t.Context(), n.bot.Key, reviewPrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
}
