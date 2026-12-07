package projectassistants

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/store"
	board "github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type discoveryFixtureSession struct {
	paServerSession
	open    app.OpenRequest
	result  chan error
	run     func(context.Context, app.OpenRequest) error
	handoff chan app.PromptRequest
}

func (s *discoveryFixtureSession) Send(_ context.Context, q app.PromptRequest) (app.PendingPrompt, error) {
	return discoveryFixturePending{s, q}, nil
}

type discoveryFixturePending struct {
	session *discoveryFixtureSession
	prompt  app.PromptRequest
}

func (p discoveryFixturePending) Wait(ctx context.Context) (app.PromptResult, error) {
	s := p.session
	if pa.DiscoveryHandoffWork(p.prompt.Turn) != "" && s.handoff != nil {
		s.handoff <- p.prompt
		return app.PromptResult{FinalText: "開始做：從工具列開啟專案指南"}, nil
	}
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
		q := app.DiscoveryRequest{Action: "start", ID: "one-round", Focus: "Find a shorter route to the project guide", Title: "  Guide   route  "}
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
		if off, ok := open.Tools.(interface{ DiscoveryNotEnabled() bool }); ok && off.DiscoveryNotEnabled() {
			return fmt.Errorf("discovery is not enabled for Bot %s", open.Bot.Key.BotID)
		}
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
	q := app.DiscoveryRequest{Action: "submit", ID: "one-finding", Finding: &finding, Title: "從工具列開啟專案指南",
		Acceptance: "工具列的指南連結會開啟專案指南。", Description: "在工具列新增專案指南連結。", AfterOutputID: output.ID}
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
	if _, err := os.Stat(filepath.Join(open.Directory, "after.png")); err == nil {
		before, err := open.Tools.(app.OutputTools).PublishOutput(ctx, "capture-before", app.OutputRequest{Path: filepath.Join(open.Directory, "before.png")})
		if err != nil {
			return err
		}
		after, err := open.Tools.(app.OutputTools).PublishOutput(ctx, "capture-after", app.OutputRequest{Path: filepath.Join(open.Directory, "after.png")})
		if err != nil {
			return err
		}
		for _, topic := range []string{"toolbar-guide", "sidebar-guide"} {
			finding.Topic = topic
			q.ID, q.Title, q.Description = topic, "同頁截圖呈現指南入口", "在同一畫面顯示指南入口。"
			q.BeforeOutputID, q.AfterOutputID, q.SameSurface = before.ID, after.ID, true
			got, err := tool.Discovery(ctx, q)
			if err != nil || got.(map[string]string)["status"] != "pending" {
				return fmt.Errorf("record same-screen pair: %v: %w", got, err)
			}
		}

	}

	return nil
}

func TestDiscoveryRoundWorkerFindingAndJudgment(t *testing.T) {
	t.Run("takeover off", func(t *testing.T) { exerciseDiscoveryJudgment(t, false) })
	t.Run("takeover on", func(t *testing.T) { exerciseDiscoveryJudgment(t, true) })
}

func exerciseDiscoveryJudgment(t *testing.T, takeOver bool) {
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAWDLINE_NEXT_DIR", t.TempDir())
	f := newPAServerFixture(t, true)
	for name, html := range map[string]string{
		"guide.html": "<!doctype html><title>Project guide</title><a href='help.html'>Help</a>",
		"mock.html":  "<!doctype html><title>Guide mockup</title><button>Project guide</button>",
	} {
		if err := os.WriteFile(filepath.Join(f.project, name), []byte(html), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if takeOver {
		for n, name := range []string{"before.png", "after.png"} {
			frame := image.NewRGBA(image.Rect(0, 0, 16, 12))
			frame.Set(2, 3, color.RGBA{R: 255, G: uint8(n), A: 255})
			var image bytes.Buffer
			if err := png.Encode(&image, frame); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.project, name), image.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	queued, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseReply := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseReply()
	run := func(ctx context.Context, open app.OpenRequest) error {
		err := runDiscoveryFixtureRound(ctx, open)
		if err == nil && open.Bot.Key == f.key {
			close(queued)
			<-release
		}
		return err
	}

	results := make(chan error, 2)
	handoff := make(chan app.PromptRequest, 2)
	f.s.projectAssistants.provider = func() (app.Provider, error) {
		return paServerProvider{open: func(_ context.Context, q app.OpenRequest) (app.ProviderSession, error) {
			return &discoveryFixtureSession{open: q, result: results, run: run, handoff: handoff}, nil
		}}, nil
	}
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	enableBotTools(t, f, pa.ToolDiscovery)
	if !takeOver {
		original := f.get(t, f.local).Bot
		settings := map[string]any{"name": original.Name, "appearance": original.Appearance, "instructions": original.Instructions.Text,
			"expected_version": original.Version, "work_review": "off"}
		paServerOK(t, f.request(t, "PATCH", "/v1/project-assistants/"+f.key.BotID, f.local,
			map[string]any{"command": f.command(pa.EditOperation, "disable-takeover"), "settings": settings}))
	}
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
	select {
	case <-queued:
	case <-time.After(10 * time.Second):
		t.Fatal("the discovery round did not queue behind the Bot reply")
	}
	var rounds struct{ Items []work.DiscoveryRound }
	read("rounds", "", "", "", &rounds)
	if len(rounds.Items) != 1 || rounds.Items[0].Status != "waiting" || !rounds.Items[0].WaitingForReply {
		t.Fatalf("queued round lacks its reason: %+v", rounds.Items)
	}
	releaseReply()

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
	found := 1
	if takeOver {
		found = 3
	}
	if round.Title != "Guide route" {
		t.Fatalf("round title %q", round.Title)
	}
	if round.CardMessageID == "" || round.Pending != found || round.Progress.Found != found || round.Progress.Discarded != 3 || round.Progress.LookingAt != "Opening project guide" {
		t.Fatalf("round facts %+v", round)
	}

	var findings struct{ Items []work.DiscoveryProposal }
	read("findings", round.ProjectID, "", "pending", &findings)
	if len(findings.Items) != found || findings.Items[0].Finding.After.Asset == nil {
		t.Fatalf("pending findings: %+v", findings.Items)
	}
	finding := findings.Items[0]
	if finding.Finding.After.Comparable != takeOver || takeOver && (!findings.Items[1].Finding.After.Comparable || findings.Items[2].Finding.After.Comparable) {
		t.Fatalf("same-screen pair must lead the illustration: %+v", findings.Items)
	}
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
	linked := findings.Items[0].Work
	if linked == nil || linked.WorkID != findings.Items[0].WorkID || linked.State != "workCreated" {
		t.Fatalf("linked work: %+v", linked)
	}
	var cards struct{ Items []work.DiscoveryRound }
	wireCards := wire(4, map[string]any{"type": "project-assistants.discovery", "request": "discovery-card", "collection": "cards",
		"project_id": "", "round_id": fmt.Sprintf("[%q]", round.CardMessageID), "group": "", "type_filter": "", "offset": 0})
	if !wireCards.OK() || !bytes.Contains(wireCards.Payload, []byte(linked.WorkID)) {
		t.Fatalf("Cloud card did not follow the linked item: %d %s", wireCards.Status, wireCards.Payload)
	}
	read("cards", "", fmt.Sprintf("[%q]", round.CardMessageID), "", &cards)
	if len(cards.Items) != 1 || cards.Items[0].Status != "succeeded" || cards.Items[0].Progress.Found != found || cards.Items[0].Progress.Discarded != 3 || cards.Items[0].Work == nil {
		t.Fatalf("round card did not follow the round: %+v", cards.Items)
	}
	if takeOver {
		tail, err := f.s.store.Work.Assignments.DiscoveryProposals(t.Context(), f.key.MachineID, f.key.BotID, round.ProjectID, "", "pending", finding.ID, 1)
		if err != nil || len(tail) != 1 || !tail[0].Finding.After.Comparable || tail[0].ID == finding.ID {
			t.Fatalf("judging the page boundary skipped the next comparable finding: %+v %v", tail, err)
		}
		select {
		case prompt := <-handoff:
			if prompt.Turn.Origin != pa.HostNoticeOrigin || pa.DiscoveryHandoffWork(prompt.Turn) != linked.WorkID ||
				!strings.Contains(prompt.Text, finding.ID) || !strings.Contains(prompt.Text, asset.OutputID) {
				t.Fatalf("wrong handoff: %+v", prompt)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("accepted discovery did not reach the Bot")
		}
		rows, err := f.s.store.Tasks.Outbox.Effects(t.Context(), work.DiscoveryHandoffEffect, linked.WorkID)
		if err != nil || len(rows) != 1 || rows[0].Outcome != "admitted" {
			t.Fatalf("replay changed the one handoff effect: %+v %v", rows, err)
		}
		select {
		case <-handoff:
			t.Fatal("repeat accept prompted the Bot twice")
		default:
		}
		if undone := write(f.local, "undo", finding.Version+1, false); undone.Code != http.StatusConflict {
			t.Fatalf("undo removed the item after the Bot began: %d %s", undone.Code, undone.Body)
		}
		// A Session another Bot dispatched for the same card still shows here.
		link := map[string]any{"id": "fixture-link", "task_id": "fixture-task", "board_item_id": linked.WorkID, "state": "executing",
			"worker_session": "fixture-session", "worker_terminal": "fixture-terminal", "started_at": time.Now().UTC().Format(time.RFC3339)}
		data, _ := json.Marshal(link)
		if _, err := f.s.store.ProjectAssistantDatabase().ExecContext(t.Context(), `INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data)
			SELECT machine,'fixture-other-bot','WorkLinks','fixture-link',0,? FROM project_assistant_bots WHERE machine=? AND bot=?`, data, f.key.MachineID, f.key.BotID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.store.ProjectAssistantDatabase().ExecContext(t.Context(), `INSERT INTO project_assistant_bots(machine,bot,version,data)
			SELECT machine,'fixture-other-bot',version,data FROM project_assistant_bots WHERE machine=? AND bot=?`, f.key.MachineID, f.key.BotID); err != nil {
			t.Fatal(err)
		}
		read("findings", round.ProjectID, "", "judged", &findings)
		if got := findings.Items[0].Work; got.State != "implementing" || got.WorkerSession != "fixture-session" || got.TaskID != "fixture-task" {
			t.Fatalf("a linked Session left the finding at %+v", got)
		}
		// A newer dispatch that failed does not replace the live Session.
		failed := map[string]any{"id": "fixture-failed", "task_id": "fixture-failed-task", "board_item_id": linked.WorkID, "state": "failed",
			"worker_session": "dead-session", "worker_terminal": "dead-terminal", "started_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
		data, _ = json.Marshal(failed)
		if _, err := f.s.store.ProjectAssistantDatabase().ExecContext(t.Context(), `INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data)
			VALUES(?,'fixture-other-bot','WorkLinks','fixture-failed',1,?)`, f.key.MachineID, data); err != nil {
			t.Fatal(err)
		}
		read("findings", round.ProjectID, "", "judged", &findings)
		if got := findings.Items[0].Work; got.State != "implementing" || got.WorkerSession != "fixture-session" {
			t.Fatalf("a failed dispatch replaced the live Session: %+v", got)
		}
		for _, phase := range []work.Phase{work.PhaseImplementing, work.PhaseDone} {
			if err := f.s.store.Work.Items.WriteWorkV2(t.Context(), func(tx *store.WorkV2Tx) error {
				item, err := tx.Items().Item(linked.WorkID)
				if err != nil {
					return err
				}
				next := item
				next.Phase = phase
				payload := fmt.Sprintf(`{"to":%q,"deployment":"Verified fixture deployment"}`, phase)
				return tx.Items().PutItem(item, next, "item.phase_changed", "fixture", payload)
			}); err != nil {
				t.Fatal(err)
			}
			read("findings", round.ProjectID, "", "judged", &findings)
			got := findings.Items[0].Work.State
			want := "implementing"
			if phase == work.PhaseDone {
				want = "deployed"
			}
			if got != want {
				t.Fatalf("phase %s projected %s, want %s", phase, got, want)
			}
		}
		return
	}
	if linked.Handoff != "off" {
		t.Fatalf("disabled takeover was not shown: %+v", linked)
	}
	select {
	case <-handoff:
		t.Fatal("disabled takeover prompted the Bot")
	default:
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
	enableBotTools(t, f, pa.ToolDiscovery)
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

// enableBotTools saves the person's Tools selection for the fixture Bot.
func enableBotTools(t *testing.T, f *paServerFixture, tools ...string) {
	t.Helper()
	// A turn that just ended may still advance the Bot's version; reread then.
	for attempt := 0; ; attempt++ {
		bot := f.get(t, f.local).Bot
		settings := map[string]any{"name": bot.Name, "appearance": bot.Appearance, "instructions": bot.Instructions.Text,
			"expected_version": bot.Version, "tools": append([]string{}, tools...)}
		r := f.request(t, "PATCH", "/v1/project-assistants/"+f.key.BotID, f.local,
			map[string]any{"command": f.command(pa.EditOperation, fmt.Sprintf("tools-%s-%d", strings.Join(tools, "-"), bot.Version)), "settings": settings})
		if r.Code == http.StatusConflict && attempt < 50 {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		paServerOK(t, r)
		break
	}
	if got := f.get(t, f.local).Bot.Tools; strings.Join(got, ",") != strings.Join(tools, ",") {
		t.Fatalf("saved tools %v, want %v", got, tools)
	}
}

func TestDiscoveryIsOfferedOnlyToBotsThatEnabledIt(t *testing.T) {
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAWDLINE_NEXT_DIR", t.TempDir())
	f := newPAServerFixture(t, true)
	opened := make(chan app.OpenRequest, 4)
	results := make(chan error, 4)
	f.s.projectAssistants.provider = func() (app.Provider, error) {
		return paServerProvider{open: func(_ context.Context, q app.OpenRequest) (app.ProviderSession, error) {
			return &discoveryFixtureSession{open: q, result: results, run: func(context.Context, app.OpenRequest) error {
				opened <- q
				return nil
			}}, nil
		}}, nil
	}
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	if got := f.get(t, f.local).Bot.Tools; got == nil || len(got) != 0 {
		t.Fatalf("a new Bot must report an empty tool list, got %#v", got)
	}
	turn := func(id string) app.OpenRequest {
		t.Helper()
		paServerOK(t, f.send(t, f.local, id))
		select {
		case q := <-opened:
			<-results
			return q
		case <-time.After(10 * time.Second):
			t.Fatal("the Bot turn did not open")
		}
		return app.OpenRequest{}
	}
	off := turn("discovery-off")
	tool := off.Tools.(app.DiscoveryTools)
	if tool.DiscoveryAvailable(false) || tool.DiscoveryAvailable(true) {
		t.Fatal("a Bot without the Discovery tool was offered discover_project")
	}
	if n, ok := off.Tools.(interface{ DiscoveryNotEnabled() bool }); !ok || !n.DiscoveryNotEnabled() {
		t.Fatal("the withheld tool must say the person has not enabled it")
	}
	enableBotTools(t, f, pa.ToolDiscovery)
	if on := turn("discovery-on"); !on.Tools.(app.DiscoveryTools).DiscoveryAvailable(false) {
		t.Fatal("an enabled Bot was not offered discover_project")
	}
	enableBotTools(t, f)
	if again := turn("discovery-off-again"); again.Tools.(app.DiscoveryTools).DiscoveryAvailable(false) {
		t.Fatal("turning Discovery off kept discover_project")
	}
}
