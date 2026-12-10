package projectassistants

import (
	"context"
	"encoding/json"
	"fmt"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"net/http"
	"strings"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

func TestLeadManagesBotsThroughTheConsoleOperations(t *testing.T) {
	f, provider := groupsManagerFixture(t, true)
	groupsManagerDesignateLead(t, f, f.get(t, f.local).Bot)
	rows, err := projects.OpenPlaceRegistry(f.s.cfg.Dir).Add([]string{t.TempDir()}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	q := f.create()
	q.Command.Key.BotID, q.Command.IdempotencyKey = "foreign", "foreign"
	q.Settings.Target.ProjectID = projects.PlaceID(rows[0].Path)
	q.Settings.Name, q.Settings.Instructions = "Original", "Preserve these instructions"
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, q))

	live := make(chan app.LeadBotTools, 1)
	finish := make(chan struct{})
	provider.run = func(ctx context.Context, native app.NativeTools) error {
		tools, ok := native.(app.LeadBotTools)
		if !ok {
			return fmt.Errorf("missing Lead controls")
		}
		if err := tools.LeadBotAvailable(ctx); err != nil {
			return err
		}
		live <- tools
		select {
		case <-finish:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer close(finish)
	paServerOK(t, f.send(t, f.local, "Manage this Bot in the other Project"))
	var tools app.LeadBotTools
	select {
	case tools = <-live:
	case err := <-provider.outcome:
		t.Fatalf("Lead could not open the owner controls: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Lead's live turn did not start")
	}
	call := func(method, path, id, body string) (contract.ProjectAssistantBot, error) {
		t.Helper()
		raw, err := tools.ManageBots(t.Context(), app.LeadBotRequest{Method: method, Path: path, IdempotencyKey: id, Body: json.RawMessage(body)})
		var result contract.ProjectAssistantBotResponse
		if err == nil {
			err = json.Unmarshal(raw, &result)
		}
		return result.Bot, err
	}
	before, err := call("GET", "/foreign", "", "")
	if err != nil || before.Name != "Original" || before.Project.ProjectID != q.Settings.Target.ProjectID {
		t.Fatalf("wrong Bot read: %+v, %v", before, err)
	}
	edit := fmt.Sprintf(`{"settings":{"expected_version":%d,"name":"Renamed","notify":"off","permission_policy":"auto_read"}}`, before.Version)
	after, err := call("PATCH", "/foreign", "edit", edit)
	if err != nil || after.Name != "Renamed" || after.Instructions.Text != before.Instructions.Text || after.Project != before.Project || after.Notify != "off" || string(after.PermissionPolicy) != "auto_read" {
		t.Fatalf("the Lead's direct edit did not apply: %+v, %v", after, err)
	}
	replayed, err := call("PATCH", "/foreign", "edit", edit)
	if err != nil || replayed.Version != after.Version {
		t.Fatalf("retry changed the Bot twice: %+v, %v", replayed, err)
	}
	_, err = call("PATCH", "/foreign", "stale", edit)
	if pa.Code(err) != pa.StaleVersion {
		t.Fatalf("expected version was ignored: %v", err)
	}
	hidden, err := call("POST", "/foreign/visibility", "hide", `{"hidden":true}`)
	if err != nil || !hidden.Hidden {
		t.Fatalf("visibility did not apply: %+v, %v", hidden, err)
	}
	_, err = call("POST", "/foreign/permissions/example/answer", "approve", `{}`)
	if pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("the Lead could impersonate a permission answer: %v", err)
	}
	_, err = call("GET", "/../../settings", "", "")
	if pa.Code(err) != pa.Invalid {
		t.Fatalf("the tool could escape the Bot routes: %v", err)
	}
	_, err = call("POST", "/foreign/visibility", "forge", `{"hidden":false,"command":{"key":{"machine_id":"other","bot_id":"foreign"}}}`)
	if pa.Code(err) != pa.Invalid {
		t.Fatalf("the tool accepted caller-supplied authority: %v", err)
	}
	shown, err := call("POST", "/foreign/visibility", "show", `{"hidden":false}`)
	if err != nil || shown.Hidden {
		t.Fatalf("could not bring back the hidden Bot: %+v, %v", shown, err)
	}
	readRoutines := func() contract.ProjectAssistantRoutineListResponse {
		t.Helper()
		raw, err := tools.ManageBots(t.Context(), app.LeadBotRequest{Method: "GET", Path: "/foreign/routines"})
		if err != nil {
			t.Fatal(err)
		}
		var page contract.ProjectAssistantRoutineListResponse
		if err = json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	createSettings := q.Settings
	createSettings.Target = contract.ProjectAssistantProjectSelection{}
	encoded, err := json.Marshal(createSettings)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "target")
	creation, err := json.Marshal(map[string]any{"settings": fields, "folder": rows[0].Path})
	if err != nil {
		t.Fatal(err)
	}
	created, err := call("POST", "", "create", string(creation))
	if err != nil || created.Key.BotID == "" || created.Project != shown.Project {
		t.Fatalf("the Lead could not create a Bot in the named Project: %+v %v", created, err)
	}
	if _, err = call("POST", "/"+created.Key.BotID+"/delete", "delete", ""); err != nil {
		t.Fatalf("the Lead could not delete the synthetic Bot: %v", err)
	}
	if _, err = call("GET", "/"+created.Key.BotID, "", ""); pa.Code(err) != pa.NotFound {
		t.Fatalf("deleted Bot remains readable: %v", err)
	}
	page := readRoutines()
	body, err := json.Marshal(map[string]any{
		"fence": page.Fence, "id": "", "expected_revision": 0, "name": "Synthetic routine", "instruction": "Check the fixture",
		"triggers": []map[string]string{{"type": "cron", "expression": "0 20 * * *", "timeZone": "Asia/Taipei"}}, "timeout_seconds": 3600, "enabled": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tools.ManageBots(t.Context(), app.LeadBotRequest{Method: "POST", Path: "/foreign/routines", IdempotencyKey: "save-routine", Body: body}); err != nil {
		t.Fatalf("could not manage another Bot's routine: %v", err)
	}
	if page = readRoutines(); len(page.Definitions) != 1 || !page.Definitions[0].Enabled || page.Definitions[0].Name != "Synthetic routine" ||
		len(page.Definitions[0].Triggers) != 1 || page.Definitions[0].Triggers[0].Expression != "0 20 * * *" ||
		page.Definitions[0].Triggers[0].TimeZone != "Asia/Taipei" || page.Definitions[0].NextDue == "" {
		t.Fatalf("the other Bot's saved routine did not round trip: %+v", page)
	}
	latest, err := call("GET", "/foreign", "", "")
	if err != nil {
		t.Fatal(err)
	}
	transfer := fmt.Sprintf(`{"settings":{"expected_version":%d,"roster":{"designate_lead":true}}}`, latest.Version)
	newLead, err := call("PATCH", "/foreign", "transfer-role", transfer)
	if err != nil || !newLead.Lead {
		t.Fatalf("role transfer did not return its committed result: %+v %v", newLead, err)
	}
	_, err = call("POST", "/foreign/visibility", "after-transfer", `{"hidden":true}`)
	if pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("the former Lead kept direct control: %v", err)
	}
}

func TestLeadRosterMarksPerspectiveAndReportsUserUnreadAcrossLocalAndCloud(t *testing.T) {
	f, provider := groupsManagerFixture(t, true)
	leadBot := f.get(t, f.local).Bot
	groupsManagerDesignateLead(t, f, leadBot)

	// Create a second Bot ("worker") that the person chats with and reads across domains.
	workerCreate := f.create()
	workerCreate.Command.Key.BotID, workerCreate.Command.IdempotencyKey = "worker", "create-worker"
	workerCreate.Settings.Name = "Worker"
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, workerCreate))

	workerKey := pa.BotKey{MachineID: f.key.MachineID, BotID: "worker"}
	reset := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	setLimit := func() {
		repo := projectassistantstore.New(f.s.Store.ProjectAssistantDatabase())
		worker, err := repo.Bot(t.Context(), workerKey)
		if err != nil {
			t.Fatal(err)
		}
		worker.EngineLimit = &pa.EngineLimit{Code: pa.EngineRateLimited, Agent: worker.Agent, ResetAt: &reset}
		cmd := pa.Command{Key: workerKey, Operation: pa.SendOperation, IdempotencyKey: "fixture-engine-limit", ContentHash: strings.Repeat("a", 64)}
		_, err = repo.Commit(t.Context(), app.Mutation{Command: cmd, ExpectedVersion: worker.Version, Bot: &worker,
			Receipt: pa.Receipt{ID: "fixture-engine-limit", State: pa.EffectFailed}})
		if err != nil {
			t.Fatal(err)
		}
	}

	// Pair Cloud owner devices (desktop + mobile) and an invited guest, plus two local
	// browsers opened through /v1/auth/devices/browser (the localhost:7727 / 127.0.0.1:7727 path).
	f.pin(t, "owner-desktop", domaincloud.ScopeOperate, false)
	f.pin(t, "owner-phone", domaincloud.ScopeOperate, false)
	f.pin(t, "guest", domaincloud.ScopeOperate, true)
	makeBrowser := func() string {
		t.Helper()
		w := f.request(t, http.MethodPost, "/v1/auth/devices/browser", f.local, map[string]any{})
		paServerOK(t, w)
		var b contract.BrowserDevice
		if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil || b.Token == "" {
			t.Fatalf("browser device: %v %s", err, w.Body.String())
		}
		return b.Token
	}
	browserOne := makeBrowser()
	browserTwo := makeBrowser()
	_, ownerReader := adaptercloud.ProjectAssistantOwnerIdentity(f.identity.AccountID)

	sendWorker := func(id, text string) int64 {
		t.Helper()
		var got contract.ProjectAssistantGetResponse
		w := f.request(t, http.MethodGet, "/v1/project-assistants/worker?machine_id="+f.key.MachineID, f.local, nil)
		paServerOK(t, w)
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		fence := pa.Fence{
			Key:            pa.BotKey{MachineID: f.key.MachineID, BotID: "worker"},
			Project:        paDomainProjectScope(got.Bot.Project),
			ConversationID: got.Conversation.ID,
			BindingID:      got.Conversation.BindingID,
			Generation:     got.Conversation.Generation,
		}
		req := contract.ProjectAssistantSendRequest{
			Command: contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(fence.Key), Operation: contract.ProjectAssistantOperation(pa.SendOperation), IdempotencyKey: id},
			Fence:   paWireFence(fence),
			Text:    text,
		}
		paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/worker/messages", f.local, req))
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			w = f.request(t, http.MethodGet, "/v1/project-assistants/worker?machine_id="+f.key.MachineID, f.local, nil)
			paServerOK(t, w)
			var current contract.ProjectAssistantGetResponse
			if err := json.Unmarshal(w.Body.Bytes(), &current); err != nil {
				t.Fatal(err)
			}
			if current.Conversation.ActiveTurnID == "" && current.Conversation.LastMessageSeq > got.Conversation.LastMessageSeq+1 {
				return current.Conversation.LastMessageSeq
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("worker did not finish reply for %s", id)
		return 0
	}

	// Have the worker complete its first turn before starting the Lead's live turn.
	provider.run = func(context.Context, app.NativeTools) error { return nil }
	seq1 := sendWorker("worker-turn-1", "First user question")
	<-provider.outcome

	listLocal := func(token string) contract.ProjectAssistantBotSummary {
		t.Helper()
		w := f.request(t, http.MethodGet, "/v1/project-assistants?machine_id="+f.key.MachineID+"&query=&cursor=&page_size=20", token, nil)
		paServerOK(t, w)
		var out contract.ProjectAssistantListResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		for _, item := range out.Items {
			if item.Bot.Key.BotID == "worker" {
				return item
			}
		}
		t.Fatal("worker missing from local list")
		return contract.ProjectAssistantBotSummary{}
	}
	listCloud := func(sender string) contract.ProjectAssistantBotSummary {
		t.Helper()
		r := f.cloud(t, sender, http.MethodGet, "/v1/project-assistants?machine_id="+f.key.MachineID+"&query=&cursor=&page_size=20", nil)
		if r.Status != 200 {
			t.Fatalf("cloud %s list: %d %s", sender, r.Status, r.Body)
		}
		var out contract.ProjectAssistantListResponse
		if err := json.Unmarshal(r.Body, &out); err != nil {
			t.Fatal(err)
		}
		for _, item := range out.Items {
			if item.Bot.Key.BotID == "worker" {
				return item
			}
		}
		t.Fatalf("worker missing from cloud %s list", sender)
		return contract.ProjectAssistantBotSummary{}
	}
	workerConvID := func() string {
		t.Helper()
		w := f.request(t, http.MethodGet, "/v1/project-assistants/worker?machine_id="+f.key.MachineID, f.local, nil)
		paServerOK(t, w)
		var got contract.ProjectAssistantGetResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Conversation.ID
	}
	readReq := func(id string, seq int64) contract.ProjectAssistantReadRequest {
		key := pa.BotKey{MachineID: f.key.MachineID, BotID: "worker"}
		return contract.ProjectAssistantReadRequest{
			Command: contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(key), Operation: contract.ProjectAssistantOperation(pa.ReadOperation), IdempotencyKey: id},
			Cursor:  contract.ProjectAssistantReadCursor{Key: pahttp.WireBotKey(key), ConversationID: workerConvID(), ReaderID: "client-hint", MessageSeq: seq},
		}
	}

	// Open a live Lead turn so we can call manage_bots GET roster repeatedly.
	live := make(chan app.LeadBotTools, 1)
	finish := make(chan struct{})
	provider.run = func(ctx context.Context, native app.NativeTools) error {
		if tools, ok := native.(app.LeadBotTools); ok {
			if err := tools.LeadBotAvailable(ctx); err == nil {
				live <- tools
				select {
				case <-finish:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		return nil
	}
	paServerOK(t, f.send(t, f.local, "Check roster unread status"))
	var tools app.LeadBotTools
	select {
	case tools = <-live:
	case err := <-provider.outcome:
		t.Fatalf("Lead turn failed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Lead turn did not start")
	}
	ownerFinished := false
	defer func() {
		if !ownerFinished {
			close(finish)
		}
	}()

	type leadRosterItem struct {
		contract.ProjectAssistantBotSummary
		UnreadPerspective string                               `json:"unread_perspective"`
		UserUnreadCount   *int64                               `json:"user_unread_count"`
		UserHasActivity   *bool                                `json:"user_has_activity"`
		UserReadCursor    *contract.ProjectAssistantReadCursor `json:"user_read_cursor"`
	}
	type leadRosterResponse struct {
		ContractVersion   string           `json:"contract_version"`
		UnreadPerspective string           `json:"unread_perspective"`
		CallerReaderID    string           `json:"caller_reader_id"`
		UserReaderID      string           `json:"user_reader_id"`
		Items             []leadRosterItem `json:"items"`
		NextCursor        string           `json:"next_cursor"`
	}
	leadRoster := func(query map[string]string) leadRosterResponse {
		t.Helper()
		raw, err := tools.ManageBots(t.Context(), app.LeadBotRequest{Method: http.MethodGet, Path: "", Query: query})
		if err != nil {
			t.Fatalf("manage_bots GET roster: %v", err)
		}
		var out leadRosterResponse
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode lead roster: %v (%s)", err, raw)
		}
		return out
	}
	findWorker := func(resp leadRosterResponse) leadRosterItem {
		t.Helper()
		for _, item := range resp.Items {
			if item.Bot.Key.BotID == "worker" {
				return item
			}
		}
		t.Fatalf("worker missing from lead roster: %+v", resp)
		return leadRosterItem{}
	}

	// Before the user reads anything: unread is 1 on local browser, Cloud, and Lead roster.
	before := leadRoster(nil)
	wantLeadReader := "lead-bot:" + leadBot.Key.BotID
	if before.UnreadPerspective != "lead_bot" || before.CallerReaderID != wantLeadReader || before.UserReaderID != ownerReader {
		t.Fatalf("lead roster header lacks perspective metadata: %+v", before)
	}
	wBefore := findWorker(before)
	if wBefore.UnreadPerspective != "lead_bot" || wBefore.UnreadCount != 1 || wBefore.ReadCursor.ReaderID != wantLeadReader || wBefore.ReadCursor.MessageSeq != 0 {
		t.Fatalf("lead roster caller perspective mismatch: %+v", wBefore)
	}
	if wBefore.UserUnreadCount == nil || *wBefore.UserUnreadCount != 1 || wBefore.UserHasActivity == nil || wBefore.UserReadCursor == nil || wBefore.UserReadCursor.ReaderID != ownerReader || wBefore.UserReadCursor.MessageSeq != 0 {
		t.Fatalf("lead roster user perspective mismatch before read: %+v", wBefore)
	}

	// Step 1: User reads on local browser (localhost:7727).
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/worker/read", browserOne, readReq("local-browser-read-1", seq1)))
	if got := listLocal(browserOne); got.UnreadCount != 0 || got.ReadCursor.MessageSeq != seq1 || got.ReadCursor.ReaderID != ownerReader {
		t.Fatalf("local browser 1 did not share owner reader: %+v", got)
	}
	if got := listLocal(browserTwo); got.UnreadCount != 0 || got.ReadCursor.MessageSeq != seq1 || got.ReadCursor.ReaderID != ownerReader {
		t.Fatalf("local browser 2 did not sync with local browser 1: %+v", got)
	}
	for _, sender := range []string{"owner-desktop", "owner-phone"} {
		if got := listCloud(sender); got.UnreadCount != 0 || got.ReadCursor.MessageSeq != seq1 || got.ReadCursor.ReaderID != ownerReader {
			t.Fatalf("cloud %s did not sync after local browser read: %+v", sender, got)
		}
	}
	afterLocal := findWorker(leadRoster(nil))
	if afterLocal.UnreadCount != 1 || afterLocal.ReadCursor.MessageSeq != 0 {
		t.Fatalf("lead caller cursor unexpectedly moved: %+v", afterLocal)
	}
	if afterLocal.UserUnreadCount == nil || *afterLocal.UserUnreadCount != 0 || afterLocal.UserReadCursor == nil || afterLocal.UserReadCursor.MessageSeq != seq1 || afterLocal.UserReadCursor.ReaderID != ownerReader {
		t.Fatalf("lead roster did not reflect user read from local browser: %+v", afterLocal)
	}

	// Step 2: A second reply arrives; user reads on Cloud mobile (app.clawdline.com).
	seq2 := sendWorker("worker-turn-2", "Second user question")
	<-provider.outcome
	if got := listLocal(browserOne); got.UnreadCount != 1 {
		t.Fatalf("local browser should see 1 unread before cloud read: %+v", got)
	}
	if r := f.cloud(t, "owner-phone", http.MethodPost, "/v1/project-assistants/worker/read", readReq("cloud-phone-read-2", seq2)); r.Status != 200 {
		t.Fatalf("cloud phone read: %d %s", r.Status, r.Body)
	}
	for _, token := range []string{browserOne, browserTwo} {
		if got := listLocal(token); got.UnreadCount != 0 || got.ReadCursor.MessageSeq != seq2 || got.ReadCursor.ReaderID != ownerReader {
			t.Fatalf("local browser did not sync after cloud mobile read: %+v", got)
		}
	}
	afterCloud := findWorker(leadRoster(nil))
	if afterCloud.UnreadCount != 2 || afterCloud.ReadCursor.MessageSeq != 0 {
		t.Fatalf("lead caller perspective should keep its own count (2): %+v", afterCloud)
	}
	if afterCloud.UserUnreadCount == nil || *afterCloud.UserUnreadCount != 0 || afterCloud.UserReadCursor == nil || afterCloud.UserReadCursor.MessageSeq != seq2 {
		t.Fatalf("lead roster did not reflect cloud mobile read: %+v", afterCloud)
	}

	setLimit()
	limited := findWorker(leadRoster(nil)).Bot.EngineLimit
	if limited == nil || limited.Code != contract.ProjectAssistantEngineLimitCode(pa.EngineRateLimited) || limited.ResetAt != reset.Format(time.RFC3339) {
		t.Fatalf("manage_bots roster lost engine limit: %+v", limited)
	}

	// Step 3: Paginated manage_bots GET roster preserves user perspective across pages.
	page1 := leadRoster(map[string]string{"page_size": "1"})
	if len(page1.Items) != 1 || page1.NextCursor == "" {
		t.Fatalf("expected paginated roster page 1: %+v", page1)
	}
	page2 := leadRoster(map[string]string{"page_size": "1", "cursor": page1.NextCursor})
	if len(page2.Items) != 1 {
		t.Fatalf("expected paginated roster page 2: %+v", page2)
	}
	foundWorkerOnPages := false
	for _, item := range append(page1.Items, page2.Items...) {
		if item.UnreadPerspective != "lead_bot" || item.UserUnreadCount == nil || item.UserReadCursor == nil {
			t.Fatalf("paginated item missing perspective fields: %+v", item)
		}
		if item.Bot.Key.BotID == "worker" {
			foundWorkerOnPages = true
			if *item.UserUnreadCount != 0 || item.UserReadCursor.MessageSeq != seq2 {
				t.Fatalf("paginated worker user cursor mismatch: %+v", item)
			}
		}
	}
	if !foundWorkerOnPages {
		t.Fatal("worker missing across paginated lead roster pages")
	}

	// Step 4: Read-only local device and invited Cloud guest stay isolated from owner reader.
	ro := listLocal(f.readonly)
	if ro.ReadCursor.ReaderID == ownerReader || ro.UnreadCount != 2 || ro.ReadCursor.MessageSeq != 0 {
		t.Fatalf("read-only local device should stay isolated from owner: %+v", ro)
	}
	guest := listCloud("guest")
	if guest.ReadCursor.ReaderID == ownerReader || guest.UnreadCount != 2 || guest.ReadCursor.MessageSeq != 0 {
		t.Fatalf("invited cloud guest should stay isolated from owner: %+v", guest)
	}

	// Step 5: Cross-turn cursor rejection and invited Cloud operator isolation.
	// Save page1.NextCursor from the owner's Lead turn before finishing it, then
	// start a new Lead turn submitted by the invited Cloud guest.
	ownerTurnCursor := page1.NextCursor
	ownerFinished = true
	close(finish)
	<-provider.outcome
	// Wait until Lead returns to idle so the invited guest's turn starts cleanly.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if f.get(t, f.local).Conversation.ActiveTurnID == "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	liveGuest := make(chan app.LeadBotTools, 1)
	finishGuest := make(chan struct{})
	provider.run = func(ctx context.Context, native app.NativeTools) error {
		if tTools, ok := native.(app.LeadBotTools); ok {
			if err := tTools.LeadBotAvailable(ctx); err == nil {
				liveGuest <- tTools
				select {
				case <-finishGuest:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		return nil
	}
	defer close(finishGuest)
	leadState := f.get(t, f.local)
	leadFence := pa.Fence{
		Key:            f.key,
		Project:        paDomainProjectScope(leadState.Bot.Project),
		ConversationID: leadState.Conversation.ID,
		BindingID:      leadState.Conversation.BindingID,
		Generation:     leadState.Conversation.Generation,
	}
	guestSend := contract.ProjectAssistantSendRequest{
		Command: contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(f.key), Operation: contract.ProjectAssistantOperation(pa.SendOperation), IdempotencyKey: "guest-lead-turn"},
		Fence:   paWireFence(leadFence),
		Text:    "Check roster as invited operator",
	}
	if r := f.cloud(t, "guest", http.MethodPost, "/v1/project-assistants/"+f.key.BotID+"/messages", guestSend); r.Status != 200 {
		t.Fatalf("guest lead send: %d %s", r.Status, r.Body)
	}
	var guestTools app.LeadBotTools
	select {
	case guestTools = <-liveGuest:
	case err := <-provider.outcome:
		t.Fatalf("guest Lead turn failed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("guest Lead turn did not start")
	}

	// Passing the previous turn's pagination cursor into this turn must be refused.
	if _, err := guestTools.ManageBots(t.Context(), app.LeadBotRequest{
		Method: http.MethodGet, Path: "", Query: map[string]string{"page_size": "1", "cursor": ownerTurnCursor},
	}); pa.Code(err) != pa.CursorExpired {
		t.Fatalf("cross-turn cursor was not rejected with pa_cursor_expired: %v", err)
	}

	// Invited operator sees its OWN unread state (2 unread, seq 0), never the owner's (0 unread, seq2).
	rawGuestRoster, err := guestTools.ManageBots(t.Context(), app.LeadBotRequest{Method: http.MethodGet, Path: ""})
	if err != nil {
		t.Fatalf("guest manage_bots GET roster: %v", err)
	}
	var guestRoster leadRosterResponse
	if err := json.Unmarshal(rawGuestRoster, &guestRoster); err != nil {
		t.Fatal(err)
	}
	if guestRoster.UserReaderID == "" || guestRoster.UserReaderID == ownerReader || guestRoster.UserReaderID != guest.ReadCursor.ReaderID {
		t.Fatalf("invited operator leaked owner reader or mismatched guest reader: got=%q owner=%q guest=%q", guestRoster.UserReaderID, ownerReader, guest.ReadCursor.ReaderID)
	}
	wGuest := findWorker(guestRoster)
	if wGuest.UserUnreadCount == nil || *wGuest.UserUnreadCount != 2 || wGuest.UserReadCursor == nil || wGuest.UserReadCursor.MessageSeq != 0 || wGuest.UserReadCursor.ReaderID != guest.ReadCursor.ReaderID {
		t.Fatalf("invited operator did not get its own unread perspective: %+v", wGuest)
	}
}

func TestLeadRosterOmitsUserPerspectiveWhenUnverifiedAndTracksActivityDot(t *testing.T) {
	f, provider := groupsManagerFixture(t, true)
	leadBot := f.get(t, f.local).Bot
	groupsManagerDesignateLead(t, f, leadBot)

	workerCreate := f.create()
	workerCreate.Command.Key.BotID, workerCreate.Command.IdempotencyKey = "worker", "create-worker"
	workerCreate.Settings.Name = "Worker"
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, workerCreate))

	// Seed a non-counted activity message (ForPerson=false, routine reply) directly in SQLite
	// so worker has unread_count=0 and has_activity=true for the owner.
	var workerState contract.ProjectAssistantGetResponse
	w := f.request(t, http.MethodGet, "/v1/project-assistants/worker?machine_id="+f.key.MachineID, f.local, nil)
	paServerOK(t, w)
	if err := json.Unmarshal(w.Body.Bytes(), &workerState); err != nil {
		t.Fatal(err)
	}
	db := f.s.Store.ProjectAssistantDatabase()
	var headRaw []byte
	if err := db.QueryRow(`SELECT data FROM project_assistant_bots WHERE machine=? AND bot=?`, f.key.MachineID, "worker").Scan(&headRaw); err != nil {
		t.Fatal(err)
	}
	var head map[string]any
	if err := json.Unmarshal(headRaw, &head); err != nil {
		t.Fatal(err)
	}
	conv := head["Conversation"].(map[string]any)
	conv["last_message_seq"] = float64(1)
	updatedHead, err := json.Marshal(head)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE project_assistant_bots SET data=? WHERE machine=? AND bot=?`, updatedHead, f.key.MachineID, "worker"); err != nil {
		t.Fatal(err)
	}
	forPersonFalse := false
	msg := pa.Message{
		ID:        "routine-reply-1",
		Seq:       1,
		Fence:     pa.Fence{Key: pa.BotKey{MachineID: f.key.MachineID, BotID: "worker"}, Project: paDomainProjectScope(workerState.Bot.Project), ConversationID: workerState.Conversation.ID},
		Kind:      pa.AssistantMessage,
		Text:      "Routine check complete",
		ForPerson: &forPersonFalse,
		At:        time.Now().UTC(),
	}
	msgRaw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data) VALUES(?,?,?,?,?,?)`,
		f.key.MachineID, "worker", "Messages", "00000000000000000001", 1, msgRaw); err != nil {
		t.Fatal(err)
	}

	// Start a Lead turn from the owner and verify user_has_activity flips from true to false on read.
	live := make(chan app.LeadBotTools, 1)
	finish := make(chan struct{})
	provider.run = func(ctx context.Context, native app.NativeTools) error {
		if tTools, ok := native.(app.LeadBotTools); ok {
			if err := tTools.LeadBotAvailable(ctx); err == nil {
				live <- tTools
				select {
				case <-finish:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		return nil
	}
	paServerOK(t, f.send(t, f.local, "Check activity dot"))
	var tools app.LeadBotTools
	select {
	case tools = <-live:
	case err := <-provider.outcome:
		t.Fatalf("Lead turn failed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Lead turn did not start")
	}

	type leadItem struct {
		contract.ProjectAssistantBotSummary
		UnreadPerspective string                               `json:"unread_perspective"`
		UserUnreadCount   *int64                               `json:"user_unread_count"`
		UserHasActivity   *bool                                `json:"user_has_activity"`
		UserReadCursor    *contract.ProjectAssistantReadCursor `json:"user_read_cursor"`
	}
	type leadResp struct {
		UnreadPerspective string     `json:"unread_perspective"`
		UserReaderID      string     `json:"user_reader_id"`
		Items             []leadItem `json:"items"`
	}
	readRoster := func(t *testing.T, svc *app.Service) leadResp {
		t.Helper()
		var raw json.RawMessage
		var err error
		if svc != nil {
			raw, err = f.s.manageBots(t.Context(), svc, f.key, app.LeadBotRequest{Method: http.MethodGet, Path: ""})
		} else {
			raw, err = tools.ManageBots(t.Context(), app.LeadBotRequest{Method: http.MethodGet, Path: ""})
		}
		if err != nil {
			t.Fatalf("manage_bots GET roster: %v", err)
		}
		var resp leadResp
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	find := func(resp leadResp) leadItem {
		for _, it := range resp.Items {
			if it.Bot.Key.BotID == "worker" {
				return it
			}
		}
		t.Fatal("worker missing")
		return leadItem{}
	}

	before := find(readRoster(t, nil))
	if before.UserUnreadCount == nil || *before.UserUnreadCount != 0 || before.UserHasActivity == nil || !*before.UserHasActivity {
		t.Fatalf("expected user_unread_count=0 and user_has_activity=true before read: %+v", before)
	}

	// Mark read as local owner browser -> user_has_activity must flip to false.
	wBrowser := f.request(t, http.MethodPost, "/v1/auth/devices/browser", f.local, map[string]any{})
	paServerOK(t, wBrowser)
	var b contract.BrowserDevice
	if err := json.Unmarshal(wBrowser.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	key := pa.BotKey{MachineID: f.key.MachineID, BotID: "worker"}
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/worker/read", b.Token, contract.ProjectAssistantReadRequest{
		Command: contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(key), Operation: contract.ProjectAssistantOperation(pa.ReadOperation), IdempotencyKey: "activity-read"},
		Cursor:  contract.ProjectAssistantReadCursor{Key: pahttp.WireBotKey(key), ConversationID: workerState.Conversation.ID, ReaderID: "hint", MessageSeq: 1},
	}))

	after := find(readRoster(t, nil))
	if after.UserUnreadCount == nil || *after.UserUnreadCount != 0 || after.UserHasActivity == nil || *after.UserHasActivity {
		t.Fatalf("expected user_has_activity=false after read: %+v", after)
	}

	// Fail closed: when CallerReaderID is empty (e.g., pre-upgrade turn), omit user_* fields.
	svc, err := f.s.projectAssistants.host.Service()
	if err != nil {
		t.Fatal(err)
	}
	unverified := svc.WithAuthority(func(ctx context.Context, key pa.BotKey, write bool) (app.Authority, error) {
		source, err := f.s.projectAssistantSource(ctx, key, write)
		if err != nil {
			return app.Authority{}, err
		}
		feature, err := f.s.projectAssistantFeature(ctx)
		if err != nil {
			return app.Authority{}, err
		}
		principal := "lead-bot:" + leadBot.Key.BotID
		return app.Authority{PrincipalID: principal, ReaderID: principal, AuthorizationRevision: "legacy-turn", Feature: feature, Source: source}, nil
	})
	omitted := readRoster(t, unverified)
	wOmitted := find(omitted)
	if omitted.UnreadPerspective != "lead_bot" || omitted.UserReaderID != "" ||
		wOmitted.UserUnreadCount != nil || wOmitted.UserHasActivity != nil || wOmitted.UserReadCursor != nil {
		t.Fatalf("expected user_* fields omitted when caller reader is unverified: %+v / %+v", omitted, wOmitted)
	}

	close(finish)
	<-provider.outcome
}
