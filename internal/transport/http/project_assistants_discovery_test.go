package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	board "github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type discoveryFixtureSession struct {
	paServerSession
	open   app.OpenRequest
	result chan error
	run    func(context.Context, app.OpenRequest) error
}

func (s *discoveryFixtureSession) Send(context.Context, app.PromptRequest) (app.PendingPrompt, error) {
	return discoveryFixturePending{s}, nil
}

type discoveryFixturePending struct{ session *discoveryFixtureSession }

func (p discoveryFixturePending) Wait(ctx context.Context) (app.PromptResult, error) {
	s := p.session
	err := s.run(ctx, s.open)
	s.result <- err
	return app.PromptResult{FinalText: "Discovery work was recorded."}, err
}

func runDiscoveryFixtureRound(ctx context.Context, open app.OpenRequest) error {
	tool := open.Tools.(app.DiscoveryTools)
	if tool.DiscoveryAvailable(false) {
		if _, err := tool.Discovery(ctx, app.DiscoveryRequest{Action: "save_profile", Profile: &work.DiscoveryProfile{Surface: "docs", Location: "guide.html", Sources: []string{"guide.html"}}}); err != nil {
			return err
		}
		q := app.DiscoveryRequest{Action: "start", ID: "one-round", Focus: "Find a shorter route to the project guide"}
		first, err := tool.Discovery(ctx, q)
		if err != nil {
			return err
		}
		again, err := tool.Discovery(ctx, q)
		if err != nil || first.(map[string]string)["round_id"] != again.(map[string]string)["round_id"] {
			return fmt.Errorf("start retry: %v and %v: %w", first, again, err)
		}
		return nil
	}
	if !tool.DiscoveryAvailable(true) {
		return fmt.Errorf("discovery tool missing for worker %s", open.Bot.Key.BotID)
	}
	visibility := open.Tools.(app.ToolVisibility)
	if !visibility.ToolVisible("record_discovery") || visibility.ToolVisible("dispatch_work") || visibility.ToolVisible("read_memory") {
		return fmt.Errorf("wrong advertised tool scope for the discovery worker")
	}
	if _, err := tool.Discovery(ctx, app.DiscoveryRequest{Action: "progress", LookingAt: "Opening project guide"}); err != nil {
		return err
	}
	output, err := open.Tools.(app.OutputTools).PublishOutput(ctx, "mock", app.OutputRequest{Path: filepath.Join(open.Directory, "mock.html"), Title: "Guide mockup", HTML: true})
	if err != nil {
		return err
	}
	seconds := 1.0
	finding := work.DiscoveryFinding{Type: "workflow", Topic: "guide-navigability", Before: work.DiscoveryEvidence{Steps: []string{"Open Help", "Open Project guide"}},
		After: work.DiscoveryEvidence{Steps: []string{"Open Project guide"}, Seconds: &seconds}, Benefit: "One fewer step",
		Source: "guide.html", SourceKind: "docs", Size: "small"}
	q := app.DiscoveryRequest{Action: "submit", ID: "one-finding", Finding: &finding, Title: "Open the project guide from the toolbar",
		Acceptance: "The toolbar guide link opens the Project guide.", Description: "Add a guide link to the toolbar.", AfterOutputID: output.ID}
	for range 2 {
		got, err := tool.Discovery(ctx, q)
		if err != nil || got.(map[string]string)["status"] != "pending" {
			return fmt.Errorf("record valid finding: %v: %w", got, err)
		}
	}
	q.ID, q.AfterOutputID = "missing-mock", "unknown-output"
	got, err := tool.Discovery(ctx, q)
	if err != nil || got.(map[string]string)["reason"] != "no_after_mock" {
		return fmt.Errorf("record invalid finding: %v: %w", got, err)
	}
	finding.Before = work.DiscoveryEvidence{Quote: "This was never said", QuoteMessageID: "unknown-message"}
	q.ID, q.AfterOutputID = "invented-quotation", output.ID
	got, err = tool.Discovery(ctx, q)
	if err != nil || got.(map[string]string)["reason"] != "no_before_evidence" {
		return fmt.Errorf("record unverified quotation: %v: %w", got, err)
	}
	finding.Before = work.DiscoveryEvidence{Steps: []string{"Open Help", "Open Project guide"}}
	q.ID, q.Description = "missing-description", " "
	got, err = tool.Discovery(ctx, q)
	if err != nil || got.(map[string]string)["reason"] != "missing_information" {
		return fmt.Errorf("record blank description: %v: %w", got, err)
	}
	return nil
}

func TestDiscoveryRoundWorkerFindingAndJudgment(t *testing.T) {
	f := newPAServerFixture(t, true)
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAWDLINE_NEXT_DIR", t.TempDir())
	for name, html := range map[string]string{
		"guide.html": "<!doctype html><title>Project guide</title><a href='help.html'>Help</a>",
		"mock.html":  "<!doctype html><title>Guide mockup</title><button>Project guide</button>",
	} {
		if err := os.WriteFile(filepath.Join(f.project, name), []byte(html), 0600); err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan error, 2)
	f.s.projectAssistants.provider = func() (app.Provider, error) {
		return paServerProvider{open: func(_ context.Context, q app.OpenRequest) (app.ProviderSession, error) {
			return &discoveryFixtureSession{open: q, result: results, run: runDiscoveryFixtureRound}, nil
		}}, nil
	}
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	root := "/v1/project-assistants/" + f.key.BotID + "/discovery"
	read := func(collection, project, round, group string, target any) {
		t.Helper()
		path := root + "?machine_id=" + f.key.MachineID + "&collection=" + collection + "&project_id=" + project + "&round_id=" + round + "&group=" + group + "&type=&offset=0"
		r := f.request(t, "GET", path, f.local, nil)
		paServerOK(t, r)
		var response struct{ Discovery json.RawMessage }
		if err := json.Unmarshal(r.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(response.Discovery, target); err != nil {
			t.Fatal(err)
		}
	}
	var projects []work.DiscoveryProject
	read("projects", "", "", "", &projects)
	if len(projects) != 0 {
		t.Fatalf("discovery showed before a round: %v", projects)
	}
	paServerOK(t, f.send(t, f.local, "start-discovery"))
	for range 2 {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("discovery worker did not finish")
		}
	}
	var rounds struct{ Items []work.DiscoveryRound }
	deadline := time.Now().Add(3 * time.Second)
	for {
		read("rounds", "", "", "", &rounds)
		if len(rounds.Items) == 1 && rounds.Items[0].Status == "succeeded" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("round result: %+v", rounds.Items)
		}
		time.Sleep(20 * time.Millisecond)
	}
	round := rounds.Items[0]
	if round.CardMessageID == "" || round.Pending != 1 || round.Progress.Found != 1 || round.Progress.Discarded != 3 || round.Progress.LookingAt != "Opening project guide" {
		t.Fatalf("round facts %+v", round)
	}

	var findings struct{ Items []work.DiscoveryProposal }
	read("findings", round.ProjectID, "", "pending", &findings)
	if len(findings.Items) != 1 || findings.Items[0].Finding.After.Asset == nil {
		t.Fatalf("pending findings: %+v", findings.Items)
	}
	finding := findings.Items[0]
	asset := finding.Finding.After.Asset
	output := f.request(t, "GET", "/v1/project-assistants/"+asset.WorkerID+"/output?machine_id="+f.key.MachineID+
		"&conversation_id="+round.ID+"&message_id="+asset.MessageID+"&id="+asset.OutputID+"&artifact_id=&offset=0", f.local, nil)
	paServerOK(t, output)
	var discarded struct{ Items []work.DiscoveryCandidate }
	read("discarded", round.ProjectID, round.ID, "", &discarded)
	reasons := make(map[string]bool)
	for _, item := range discarded.Items {
		reasons[item.Reason] = true
	}
	if len(discarded.Items) != 3 || !reasons["no_after_mock"] || !reasons["no_before_evidence"] || !reasons["missing_information"] {
		t.Fatalf("discarded: %+v", discarded.Items)
	}
	if existing, _, err := f.s.workV2().Proposals(t.Context(), "pending"); err != nil || len(existing) != 0 {
		t.Fatalf("finding leaked into ordinary Board inbox: %v, %v", existing, err)
	}

	f.pin(t, "discovery-owner", adaptercloud.ScopeOperate, false)
	bridge := cloudops.Bridge{MachineID: f.key.MachineID, AllowCommands: func() bool { return true }, Router: f.cloudRouter()}
	wire := func(sequence uint64, fields map[string]any) cloudops.Answer {
		t.Helper()
		fields["session"], fields["machine_id"], fields["bot_id"] = cloudops.MachineReplySession, f.key.MachineID, f.key.BotID
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return bridge.Handle(t.Context(), cloudops.Command{Channel: "ctl/" + f.key.MachineID, Class: cloudops.ClassCtl, Sender: "discovery-owner", Sequence: sequence, Plaintext: raw})
	}
	write := func(token, decision string, version int64, dontRaise bool) *httptest.ResponseRecorder {
		t.Helper()
		id := fmt.Sprintf("%s-%d", decision, version)
		raw, _ := json.Marshal(discoveryAction{MachineID: f.key.MachineID, Action: "judge", ID: finding.ID, IdempotencyKey: id,
			DiscoveryDecision: board.DiscoveryDecision{Decision: decision, Version: version, DontRaise: dontRaise, Reason: "Off the critical path"}})
		r := httptest.NewRequest(http.MethodPost, root, bytes.NewReader(raw))
		r.Host = "localhost"
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", id)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		return w
	}
	if denied := write(f.readonly, "accept", finding.Version, false); denied.Code != 403 {
		t.Fatalf("read-only viewer judged a finding: %d %s", denied.Code, denied.Body)
	}
	view := wire(1, map[string]any{"type": "project-assistants.discovery", "request": "discovery-read", "collection": "findings",
		"project_id": round.ProjectID, "round_id": "", "group": "pending", "type_filter": "", "offset": 0})
	if !view.OK() || !bytes.Contains(view.Payload, []byte(finding.ID)) {
		t.Fatalf("Cloud read: %d %s", view.Status, view.Payload)
	}
	acceptFields := map[string]any{"type": "project-assistants.discovery-action", "request": "accept-cloud", "action": "judge",
		"project_id": round.ProjectID, "id": finding.ID, "idempotency_key": "accept-cloud", "topic": "", "reason": "", "decision": "accept",
		"dont_raise": false, "version": finding.Version}
	accepted := wire(2, acceptFields)
	if !accepted.OK() {
		t.Fatalf("Cloud accept: %d %s", accepted.Status, accepted.Payload)
	}
	replayed := wire(3, acceptFields)
	if !replayed.OK() || !bytes.Equal(accepted.Payload, replayed.Payload) {
		t.Fatalf("Cloud accept replay: %d %s", replayed.Status, replayed.Payload)
	}
	if stale := write(f.local, "reject", finding.Version, false); stale.Code != http.StatusConflict {
		t.Fatalf("stale judgment: %d %s", stale.Code, stale.Body)
	}
	read("findings", round.ProjectID, "", "judged", &findings)
	if len(findings.Items) != 1 || findings.Items[0].State != "accepted" || findings.Items[0].WorkID == "" {
		t.Fatalf("accepted findings: %+v", findings.Items)
	}
	paServerOK(t, write(f.local, "undo", finding.Version+1, false))
	paServerOK(t, write(f.local, "revisit", finding.Version+2, false))
	read("findings", round.ProjectID, "", "revisit", &findings)
	if len(findings.Items) != 1 || !findings.Items[0].Revisit {
		t.Fatalf("revisit findings: %+v", findings.Items)
	}
	paServerOK(t, write(f.local, "reject", finding.Version+3, true))
	var rulePage struct{ Items []work.DiscoveryRule }
	read("rules", round.ProjectID, "", "", &rulePage)
	rules := rulePage.Items
	if len(rules) != 1 || rules[0].Topic != "guide-navigability" {
		t.Fatalf("dont raise rules: %+v", rules)
	}
	read("projects", "", "", "", &projects)
	if len(projects) != 1 || projects[0].Pending != 0 || !projects[0].Unseen || projects[0].Running {
		t.Fatalf("finished inbox: %+v", projects)
	}
}

func TestDiscoveryBotStopsActiveRound(t *testing.T) {
	f := newPAServerFixture(t, true)
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAWDLINE_NEXT_DIR", t.TempDir())
	results := make(chan error, 3)
	started := make(chan struct{})
	startedRound := make(chan string, 1)
	stopped := make(chan struct{})
	run := func(ctx context.Context, open app.OpenRequest) error {
		tool := open.Tools.(app.DiscoveryTools)
		if tool.DiscoveryAvailable(true) {
			if _, err := tool.Discovery(ctx, app.DiscoveryRequest{Action: "progress", LookingAt: "Reading the guide"}); err != nil {
				return err
			}
			close(started)
			<-ctx.Done()
			close(stopped)
			return nil
		}
		select {
		case id := <-startedRound:
			_, err := tool.Discovery(ctx, app.DiscoveryRequest{Action: "stop", RoundID: id})
			return err
		default:
		}
		if _, err := tool.Discovery(ctx, app.DiscoveryRequest{Action: "save_profile", Profile: &work.DiscoveryProfile{Surface: "history"}}); err != nil {
			return err
		}
		ans, err := tool.Discovery(ctx, app.DiscoveryRequest{Action: "start", ID: "start-before-stop", Focus: "Check help"})
		if err == nil {
			startedRound <- ans.(map[string]string)["round_id"]
		}
		return err
	}
	f.s.projectAssistants.provider = func() (app.Provider, error) {
		return paServerProvider{open: func(_ context.Context, q app.OpenRequest) (app.ProviderSession, error) {
			return &discoveryFixtureSession{open: q, result: results, run: run}, nil
		}}, nil
	}
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	paServerOK(t, f.send(t, f.local, "start-pa-discovery"))
	select {
	case <-started:
	case err := <-results:
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("worker did not enter the active round")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not enter the active round")
	}
	paServerOK(t, f.send(t, f.local, "stop-pa-discovery"))
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the Bot's stop did not cancel its worker")
	}
	root := "/v1/project-assistants/" + f.key.BotID + "/discovery"
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		path := root + "?machine_id=" + f.key.MachineID + "&collection=projects&project_id=&round_id=&group=&type=&offset=0"
		got := f.request(t, "GET", path, f.local, nil)
		paServerOK(t, got)
		var projects struct{ Discovery []work.DiscoveryProject }
		if err := json.Unmarshal(got.Body.Bytes(), &projects); err != nil || len(projects.Discovery) != 1 {
			t.Fatalf("discovery projects: %v, %v", projects, err)
		}
		if project := projects.Discovery[0]; !project.Running {
			if project.Unseen {
				t.Fatal("a cancelled round showed the completed checkmark")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stopped round did not become terminal")
		}
	}
}
