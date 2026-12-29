package projectassistanthost

import (
	"context"
	"slices"
	"testing"
	"time"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestPlaybookProposalFromATeammateRequestWaitsForThePerson(t *testing.T) {
	ctx := t.Context()
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	requester, editor := f.create(t, "requester"), f.create(t, "editor")
	saveFixtureCharter(t, f, editor.Project, 0, "Ask before deploying.")
	saved, err := charterStore(f.h).SaveCharterPlaybook(ctx, featurestore.CharterPlaybookWrite{
		MachineID: editor.Project.MachineID, ProjectID: editor.Project.ProjectID, ExpectedVersion: 1,
		Playbook:       pa.CharterPlaybook{Title: "Review", Text: "Read the diff.", BotIDs: []string{requester.Key.BotID}},
		IdempotencyKey: "review", At: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := saved.Playbooks[0].ID
	if _, err := f.send(t, requester, "Ask the editor."); err != nil {
		t.Fatal(err)
	}
	sender := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)

	x, err := sender.q.Tools.(interface {
		MessageBot(context.Context, pa.BotMessageRequest) (pa.Exchange, error)
	}).MessageBot(ctx, pa.BotMessageRequest{TargetBotID: editor.Key.BotID, Text: "Update my Review Playbook.", IdempotencyKey: "review-edit"})
	if err != nil || !x.MainConversation || x.RequestWorkerID != "" {
		t.Fatalf("main-chat request: %+v, %v", x, err)
	}
	worker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	tools := worker.q.Tools.(app.PlaybookTools)
	edit := app.PlaybookEdit{ID: id, BaseVersion: saved.Version, Title: "Review steps", Text: "Read the diff and run tests.", Reason: "Add tests to review."}
	if err = tools.PlaybooksAvailable(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := tools.ReadPlaybooks(ctx, "", ""); err != nil || got.Version != saved.Version || len(got.Playbooks) != 1 || got.Playbooks[0].ID != id || got.Playbooks[0].Text != "" {
		t.Fatalf("project Playbook listing: %+v, %v", got, err)
	}
	if got, err := tools.ReadPlaybooks(ctx, "", id); err != nil || len(got.Playbooks) != 1 || got.Playbooks[0].Text != "Read the diff." {
		t.Fatalf("teammate's Playbook: %+v, %v", got, err)
	}
	proposal, err := tools.ProposePlaybookEdit(ctx, edit)
	if err != nil || proposal.ID == "" || proposal.BotID != editor.Key.BotID {
		t.Fatalf("pending proposal must name the visible editor: %+v, %v", proposal, err)
	}
	again, err := tools.ProposePlaybookEdit(ctx, edit)
	if err != nil || again.ID != proposal.ID {
		t.Fatalf("a retry returns the same proposal: %+v, %v", again, err)
	}
	got, err := charterStore(f.h).Charter(ctx, editor.Project.MachineID, editor.Project.ProjectID)
	if err != nil || got.Version != saved.Version || got.Playbooks[0].Text != saved.Playbooks[0].Text {
		t.Fatalf("a proposal must leave the existing Playbook in effect: %+v, %v", got, err)
	}
	stale := edit
	stale.BaseVersion--
	if _, err := tools.ProposePlaybookEdit(ctx, stale); pa.Code(err) != pa.StaleVersion {
		t.Fatalf("stale proposal accepted: %v", err)
	}
	_, err = charterStore(f.h).ApplyCharterProposal(ctx, editor.Project.MachineID, editor.Project.ProjectID, proposal.ID, saved.Version, "old-client-apply", "", time.Now())
	if pa.Code(err) != pa.Invalid {
		t.Fatalf("an older client cannot approve a Playbook proposal without reviewing it: %v", err)
	}
	got, err = charterStore(f.h).ApplyCharterProposal(ctx, editor.Project.MachineID, editor.Project.ProjectID, proposal.ID, saved.Version, "person-applies", edit.ID, time.Now())
	if err != nil || got.Version != saved.Version+1 || got.Text != saved.Text || got.Author != pa.CharterByLeadProposal ||
		len(got.Playbooks) != 1 || got.Playbooks[0].Title != edit.Title || got.Playbooks[0].Text != edit.Text || !slices.Equal(got.Playbooks[0].BotIDs, saved.Playbooks[0].BotIDs) ||
		got.Reason != edit.Reason || got.DeliveryVersion(requester.Key.BotID) != got.Version {
		t.Fatalf("approved charter: %+v, %v", got, err)
	}
	worker.reply <- app.PromptResult{FinalText: "Playbook edited."}
	sender.reply <- app.PromptResult{FinalText: "Request sent."}
}

type charterPersonalResolver struct {
	projects peerMultiProjectResolver
	personal string
}

func (r charterPersonalResolver) Resolve(ctx context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
	if pa.IsPersonalWorkspaceID(q.ProjectID) {
		return pa.ProjectResolution{Scope: pa.PersonalScope(q), Directory: r.personal, Current: true, Available: true}, nil
	}
	return r.projects.Resolve(ctx, q)
}

func (r charterPersonalResolver) ProvisionPersonalWorkspace(ctx context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
	return r.Resolve(ctx, q)
}

func TestCrossProjectAndPersonalWorkspaceCharterPlaybookTools(t *testing.T) {
	ctx := t.Context()
	f := newHostFixture(t)
	dirB := t.TempDir()
	personalDir := t.TempDir()
	projectA := pa.ProjectScope{MachineID: "source", ProjectID: "proj-a", CanonicalID: "canonical-a", Kind: pa.RepositoryProject}
	projectB := pa.ProjectScope{MachineID: "source", ProjectID: "proj-b", CanonicalID: "canonical-b", Kind: pa.RepositoryProject}
	f.scope = projectA
	f.o.Projects = charterPersonalResolver{
		projects: peerMultiProjectResolver{
			"proj-a": {Scope: projectA, Directory: f.repo, Current: true, Available: true},
			"proj-b": {Scope: projectB, Directory: dirB, Current: true, Available: true},
		},
		personal: personalDir,
	}
	f.start(t)
	f.enable(t)

	svc, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	botA, _, err := svc.Create(ctx,
		pa.Command{Key: pa.BotKey{MachineID: "source", BotID: "bot-a"}, Operation: pa.CreateOperation, IdempotencyKey: "create-a"},
		pa.CreateBot{Target: pa.ProjectSelection{MachineID: "source", ProjectID: "proj-a"}, Name: "Bot A", Agent: pa.Codex, Appearance: pa.Appearance{Shape: pa.Blob, Color: "#e39567"}, PermissionPolicy: pa.Ask, Instructions: "Helper"})
	if err != nil {
		t.Fatal(err)
	}
	personalBot, _, err := svc.Create(ctx,
		pa.Command{Key: pa.BotKey{MachineID: "source", BotID: "personal-bot"}, Operation: pa.CreateOperation, IdempotencyKey: "create-personal"},
		pa.CreateBot{Target: pa.ProjectSelection{MachineID: "source"}, Name: "Personal", Agent: pa.Codex, Appearance: pa.Appearance{Shape: pa.Blob, Color: "#e39567"}, PermissionPolicy: pa.Ask, Instructions: "Helper"})
	if err != nil {
		t.Fatal(err)
	}

	saveFixtureCharter(t, f, projectA, 0, "Charter A.")
	saveFixtureCharter(t, f, projectB, 0, "Charter B.")
	savedA, err := charterStore(f.h).SaveCharterPlaybook(ctx, featurestore.CharterPlaybookWrite{
		MachineID: "source", ProjectID: "proj-a", ExpectedVersion: 1,
		Playbook:       pa.CharterPlaybook{Title: "Deploy", Text: "Deploy A."},
		IdempotencyKey: "deploy-a", At: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	savedB, err := charterStore(f.h).SaveCharterPlaybook(ctx, featurestore.CharterPlaybookWrite{
		MachineID: "source", ProjectID: "proj-b", ExpectedVersion: 1,
		Playbook:       pa.CharterPlaybook{Title: "Deploy", Text: "Deploy B."},
		IdempotencyKey: "deploy-b", At: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	idB := savedB.Playbooks[0].ID

	if _, err := f.send(t, botA, "Read and propose for Project B."); err != nil {
		t.Fatal(err)
	}
	sessA := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	charterA := sessA.q.Tools.(app.CharterReadTools)
	playbooksA := sessA.q.Tools.(app.PlaybookTools)

	if got, err := charterA.ReadCharter(ctx, "proj-b"); err != nil || got.ProjectID != "proj-b" || got.Text != "Charter B." {
		t.Fatalf("cross-project ReadCharter: %+v, %v", got, err)
	}
	if got, err := playbooksA.ReadPlaybooks(ctx, "proj-b", idB); err != nil || got.ProjectID != "proj-b" || len(got.Playbooks) != 1 || got.Playbooks[0].Text != "Deploy B." {
		t.Fatalf("cross-project ReadPlaybooks: %+v, %v", got, err)
	}
	propB, err := playbooksA.ProposePlaybookEdit(ctx, app.PlaybookEdit{
		Project: "proj-b", ID: idB, BaseVersion: savedB.Version, Title: "Deploy B v2", Text: "Run checks then deploy B.", Reason: "Add checks before deploy.",
	})
	if err != nil || propB.ProjectID != "proj-b" {
		t.Fatalf("cross-project ProposePlaybookEdit: %+v, %v", propB, err)
	}
	// Project A must remain untouched; Project B waits for person approval.
	if gotA, err := charterStore(f.h).Charter(ctx, "source", "proj-a"); err != nil || gotA.Version != savedA.Version || gotA.Playbooks[0].Text != "Deploy A." {
		t.Fatalf("proj-a changed unexpectedly: %+v, %v", gotA, err)
	}
	if gotB, err := charterStore(f.h).Charter(ctx, "source", "proj-b"); err != nil || gotB.Version != savedB.Version || gotB.Playbooks[0].Text != "Deploy B." {
		t.Fatalf("proj-b applied without person approval: %+v, %v", gotB, err)
	}
	sessA.reply <- app.PromptResult{FinalText: "Proposed."}

	// Personal-workspace Bot: omitted project is refused; explicit project succeeds.
	if _, err := f.send(t, personalBot, "Check Project B playbook."); err != nil {
		t.Fatal(err)
	}
	sessP := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	charterP := sessP.q.Tools.(app.CharterReadTools)
	playbooksP := sessP.q.Tools.(app.PlaybookTools)
	if _, err := charterP.ReadCharter(ctx, ""); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("personal workspace omitted ReadCharter: %v", err)
	}
	if _, err := playbooksP.ReadPlaybooks(ctx, "", ""); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("personal workspace omitted ReadPlaybooks: %v", err)
	}
	if got, err := charterP.ReadCharter(ctx, "proj-b"); err != nil || got.ProjectID != "proj-b" || got.Text != "Charter B." {
		t.Fatalf("personal workspace explicit ReadCharter: %+v, %v", got, err)
	}
	if got, err := playbooksP.ReadPlaybooks(ctx, "proj-b", ""); err != nil || got.ProjectID != "proj-b" || len(got.Playbooks) != 1 || got.Playbooks[0].ID != idB {
		t.Fatalf("personal workspace explicit ReadPlaybooks: %+v, %v", got, err)
	}
	if propP, err := playbooksP.ProposePlaybookEdit(ctx, app.PlaybookEdit{
		Project: "proj-b", ID: idB, BaseVersion: savedB.Version, Title: "Deploy B v3", Text: "Personal bot proposal.", Reason: "Clarify steps.",
	}); err != nil || propP.ProjectID != "proj-b" {
		t.Fatalf("personal workspace explicit ProposePlaybookEdit: %+v, %v", propP, err)
	}
	sessP.reply <- app.PromptResult{FinalText: "Done."}
}
