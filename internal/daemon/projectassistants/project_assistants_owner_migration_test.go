package projectassistants

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"net/http"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

func legacyContentHash(t *testing.T, principal string, key pa.BotKey, operation pa.Operation, payload any) string {
	t.Helper()
	b, err := json.Marshal(struct {
		Principal string       `json:"principal"`
		Key       pa.BotKey    `json:"key"`
		Operation pa.Operation `json:"operation"`
		Payload   any          `json:"payload"`
	}{principal, key, operation, payload})
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestOwnerReaderUpgradeMigratesLegacyCursorsReactionsAndPreservesReplay(t *testing.T) {
	f, provider := groupsManagerFixture(t, false)
	f.pin(t, "owner-cloud", domaincloud.ScopeOperate, false)

	// Create a second Bot that only a read-only device has read, to verify
	// read-only cursors are never promoted into the owner reader.
	roBot := f.create()
	roBot.Command.Key.BotID, roBot.Command.IdempotencyKey = "ro-only", "create-ro-only"
	roBot.Settings.Name = "RO Only"
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, roBot))

	// Create a direct local browser token (same class as localhost:7727).
	wBrowser := f.request(t, http.MethodPost, "/v1/auth/devices/browser", f.local, map[string]any{})
	paServerOK(t, wBrowser)
	var browser contract.BrowserDevice
	if err := json.Unmarshal(wBrowser.Body.Bytes(), &browser); err != nil || browser.Token == "" {
		t.Fatalf("browser device: %v %s", err, wBrowser.Body.String())
	}

	// Produce one reply on both Bots so each has an assistant message to read and react to.
	provider.run = func(context.Context, app.NativeTools) error { return nil }
	paServerOK(t, f.send(t, f.local, "msg-bot-1"))
	<-provider.outcome
	waitIdle := func(botID string) contract.ProjectAssistantGetResponse {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			w := f.request(t, http.MethodGet, "/v1/project-assistants/"+botID+"?machine_id="+f.key.MachineID, f.local, nil)
			paServerOK(t, w)
			var got contract.ProjectAssistantGetResponse
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Conversation.ActiveTurnID == "" && got.Conversation.LastMessageSeq >= 2 {
				return got
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("bot %s did not finish reply", botID)
		return contract.ProjectAssistantGetResponse{}
	}
	bot1 := waitIdle(f.key.BotID)

	// Send one message to ro-only too.
	var roState contract.ProjectAssistantGetResponse
	wRO := f.request(t, http.MethodGet, "/v1/project-assistants/ro-only?machine_id="+f.key.MachineID, f.local, nil)
	paServerOK(t, wRO)
	if err := json.Unmarshal(wRO.Body.Bytes(), &roState); err != nil {
		t.Fatal(err)
	}
	roKey := pa.BotKey{MachineID: f.key.MachineID, BotID: "ro-only"}
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/ro-only/messages", f.local, contract.ProjectAssistantSendRequest{
		Command: contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(roKey), Operation: contract.ProjectAssistantOperation(pa.SendOperation), IdempotencyKey: "msg-ro-only"},
		Fence:   paWireFence(pa.Fence{Key: roKey, Project: paDomainProjectScope(roState.Bot.Project), ConversationID: roState.Conversation.ID, BindingID: roState.Conversation.BindingID, Generation: roState.Conversation.Generation}),
		Text:    "Hello ro-only",
	}))
	<-provider.outcome
	bot2 := waitIdle("ro-only")

	// Create a group chat with one person line so we can test group reaction migration and replay.
	grpKey := pa.BotKey{MachineID: f.key.MachineID, BotID: "grp-upgrade"}
	wGroup := f.request(t, http.MethodPost, "/v1/project-assistants/rooms/groups", f.local, contract.ProjectAssistantGroupCreateRequest{
		Command: contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(grpKey), Operation: contract.ProjectAssistantOperation(pa.CreateOperation), IdempotencyKey: "create-grp"},
		Settings: contract.ProjectAssistantGroupCreateSettings{
			Target:  roBot.Settings.Target,
			Name:    "Upgrade Group",
			Members: []contract.ProjectAssistantBotKey{pahttp.WireBotKey(f.key)},
		},
	})
	paServerOK(t, wGroup)
	var createdGroup contract.ProjectAssistantGroupResponse
	if err := json.Unmarshal(wGroup.Body.Bytes(), &createdGroup); err != nil {
		t.Fatal(err)
	}
	groupID := createdGroup.Group.Key.BotID
	grpKey = pa.BotKey{MachineID: f.key.MachineID, BotID: groupID}
	wGroupMsg := f.request(t, http.MethodPost, "/v1/project-assistants/rooms/groups/"+groupID+"/messages", f.local, contract.ProjectAssistantGroupSendRequest{
		Command: contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(grpKey), Operation: contract.ProjectAssistantOperation(pa.SendOperation), IdempotencyKey: "grp-msg-1"},
		Text:    "Group message before upgrade",
	})
	paServerOK(t, wGroupMsg)
	<-provider.outcome
	// The provider reports before the room turn commits its Bot and group
	// updates. Let all workers drain before seeding legacy SQLite rows.
	paResilienceAwait(t, func() bool { return f.s.projectAssistants.host.Usage().ActiveActors == 0 })

	// Fetch Bot 1's assistant message ID from history.
	wHist := f.request(t, http.MethodGet, "/v1/project-assistants/"+f.key.BotID+"/messages?machine_id="+f.key.MachineID+"&conversation_id="+bot1.Conversation.ID+"&before_seq=0&page_size=20", f.local, nil)
	paServerOK(t, wHist)
	var hist contract.ProjectAssistantHistoryResponse
	if err := json.Unmarshal(wHist.Body.Bytes(), &hist); err != nil || len(hist.Items) < 2 {
		t.Fatalf("bot1 history: %v %+v", err, hist)
	}
	targetMsg := hist.Items[0] // newest first (assistant reply)

	// Compute the pre-upgrade per-device identity of `browser` and `readonly`.
	browserDeviceID := f.s.gate().Authority().Verify(browser.Token).Device
	readonlyDeviceID := f.s.gate().Authority().Verify(f.readonly).Device
	browserIdent := auth.Hash("project-assistant-device:" + f.identity.AccountID + ":" + f.identity.MachineID + ":" + browserDeviceID)
	legacyPrincipal := "principal:" + browserIdent
	legacyReader := "reader:" + browserIdent
	legacyActor := pa.HumanReactionID(legacyReader)
	readonlyReader := "reader:" + auth.Hash("project-assistant-device:"+f.identity.AccountID+":"+f.identity.MachineID+":"+readonlyDeviceID)
	_, ownerReader := adaptercloud.ProjectAssistantOwnerIdentity(f.identity.AccountID)

	// Simulate pre-upgrade SQLite state:
	// 1. Bot 1 read cursor stored ONLY under legacyReader (seq = bot1.Conversation.LastMessageSeq), none under ownerReader.
	// 2. Bot 2 read cursor stored ONLY under readonlyReader (seq = bot2.Conversation.LastMessageSeq).
	// 3. Pre-upgrade /read receipt for browser on Bot 1 hashed with legacyReader.
	// 4. Pre-upgrade single-chat reaction row under legacyActor ("👍", revision=1) + its receipt.
	// 5. Pre-upgrade group-chat reaction row under legacyActor ("🎉", revision=1) + its receipt.
	db := f.s.Store.ProjectAssistantDatabase()
	setCursors := func(botID, convID string, cursors map[string]pa.ReadCursor) {
		t.Helper()
		var raw []byte
		if err := db.QueryRow(`SELECT data FROM project_assistant_bots WHERE machine=? AND bot=?`, f.key.MachineID, botID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		doc["ReadCursors"] = cursors
		next, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE project_assistant_bots SET data=? WHERE machine=? AND bot=?`, next, f.key.MachineID, botID); err != nil {
			t.Fatal(err)
		}
	}
	legacyReadCursor := pa.ReadCursor{Key: f.key, ConversationID: bot1.Conversation.ID, ReaderID: legacyReader, MessageSeq: bot1.Conversation.LastMessageSeq}
	setCursors(f.key.BotID, bot1.Conversation.ID, map[string]pa.ReadCursor{legacyReader: legacyReadCursor})
	setCursors("ro-only", bot2.Conversation.ID, map[string]pa.ReadCursor{
		readonlyReader: {Key: roKey, ConversationID: bot2.Conversation.ID, ReaderID: readonlyReader, MessageSeq: bot2.Conversation.LastMessageSeq},
	})

	// Seed pre-upgrade /read event & receipt for legacy browser retry.
	readEvent := pa.Event{
		Version: pa.ContractVersion,
		ID:      "read/" + legacyReader + "/legacy-read-key",
		Fence:   pa.Fence{Key: f.key, Project: paDomainProjectScope(bot1.Bot.Project), ConversationID: bot1.Conversation.ID, BindingID: bot1.Conversation.BindingID, Generation: bot1.Conversation.Generation},
		Kind:    pa.ReadAdvanced,
		Read:    &legacyReadCursor,
		At:      time.Now().UTC(),
	}
	readEventRaw, _ := json.Marshal(readEvent)
	var maxEventSeq int64
	if err := db.QueryRow(`SELECT coalesce(max(seq),0) FROM project_assistant_events WHERE machine=? AND bot=?`, f.key.MachineID, f.key.BotID).Scan(&maxEventSeq); err != nil {
		t.Fatal(err)
	}
	readEventSeq := maxEventSeq + 1
	if _, err := db.Exec(`INSERT INTO project_assistant_events(machine,bot,seq,event_id,data) VALUES(?,?,?,?,?)`, f.key.MachineID, f.key.BotID, readEventSeq, readEvent.ID, readEventRaw); err != nil {
		t.Fatal(err)
	}
	legacyReadHash := legacyContentHash(t, legacyPrincipal, f.key, pa.ReadOperation, legacyReadCursor)
	readReceipt := pa.Receipt{
		Command:    pa.Command{Key: f.key, Operation: pa.ReadOperation, IdempotencyKey: "legacy-read-key", ContentHash: legacyReadHash},
		ID:         "read/legacy-read-key",
		State:      pa.EffectRead,
		ResourceID: legacyReader,
		EventSeq:   readEventSeq,
	}
	readReceiptRaw, _ := json.Marshal(readReceipt)
	if _, err := db.Exec(`INSERT INTO project_assistant_receipts(machine,bot,operation,command_key,receipt_id,data) VALUES(?,?,?,?,?,?)`,
		f.key.MachineID, f.key.BotID, string(pa.ReadOperation), "legacy-read-key", readReceipt.ID, readReceiptRaw); err != nil {
		t.Fatal(err)
	}

	// Seed pre-upgrade single-chat reaction + receipt.
	singleReaction := pa.ReactionActor{ID: legacyActor, Kind: "human", Revision: 1, Emojis: []string{"👍"}}
	singleReactionRaw, _ := json.Marshal(singleReaction)
	if _, err := db.Exec(`INSERT INTO project_assistant_reactions(machine,bot,conversation,message,actor,data) VALUES(?,?,?,?,?,?)`,
		f.key.MachineID, f.key.BotID, bot1.Conversation.ID, targetMsg.ID, legacyActor, singleReactionRaw); err != nil {
		t.Fatal(err)
	}
	msgFence := pa.Fence{Key: f.key, Project: paDomainProjectScope(bot1.Bot.Project), ConversationID: bot1.Conversation.ID}
	legacyReactHash := legacyContentHash(t, legacyPrincipal, f.key, pa.ReactOperation, struct {
		Fence                  pa.Fence
		Message, Emoji, Reader string
		Present                bool
		Revision               int64
	}{msgFence, targetMsg.ID, "👍", legacyReader, true, 0})
	reactReceipt := pa.Receipt{
		Command:    pa.Command{Key: f.key, Operation: pa.ReactOperation, IdempotencyKey: "legacy-react-key", ContentHash: legacyReactHash},
		ID:         "legacy-react-receipt",
		State:      pa.EffectDelivered,
		ResourceID: targetMsg.ID,
		EventSeq:   readEventSeq,
	}
	reactReceiptRaw, _ := json.Marshal(reactReceipt)
	if _, err := db.Exec(`INSERT INTO project_assistant_receipts(machine,bot,operation,command_key,receipt_id,data) VALUES(?,?,?,?,?,?)`,
		f.key.MachineID, f.key.BotID, string(pa.ReactOperation), "legacy-react-key", reactReceipt.ID, reactReceiptRaw); err != nil {
		t.Fatal(err)
	}

	// Seed pre-upgrade group-chat reaction + receipt.
	groupReaction := pa.ReactionActor{ID: legacyActor, Kind: "human", Revision: 1, Emojis: []string{"🎉"}}
	groupReactionRaw, _ := json.Marshal(groupReaction)
	if _, err := db.Exec(`INSERT INTO project_assistant_group_reactions(machine,grp,seq,actor,data) VALUES(?,?,?,?,?)`,
		f.key.MachineID, groupID, 1, legacyActor, groupReactionRaw); err != nil {
		t.Fatal(err)
	}
	legacyGroupReactHash := legacyContentHash(t, legacyPrincipal, pa.BotKey{MachineID: f.key.MachineID, BotID: groupID}, pa.ReactOperation, struct {
		Conversation, Actor, Emoji         string
		GroupVersion, MessageSeq, Revision int64
		Present                            bool
	}{createdGroup.Group.ConversationID, legacyActor, "🎉", createdGroup.Group.Version, 1, 0, true})
	groupReactReceipt := pa.Receipt{
		Command:    pa.Command{Key: pa.BotKey{MachineID: f.key.MachineID, BotID: groupID}, Operation: pa.ReactOperation, IdempotencyKey: "legacy-group-react-key", ContentHash: legacyGroupReactHash},
		ID:         "legacy-group-react-receipt",
		State:      pa.EffectDelivered,
		ResourceID: "1",
	}
	groupReactReceiptRaw, _ := json.Marshal(groupReactReceipt)
	if _, err := db.Exec(`INSERT INTO project_assistant_group_receipts(machine,grp,operation,command_key,data) VALUES(?,?,?,?,?)`,
		f.key.MachineID, groupID, string(pa.ReactOperation), "legacy-group-react-key", groupReactReceiptRaw); err != nil {
		t.Fatal(err)
	}

	// Run the startup migration (same function called by ensureProjectAssistantHost on boot),
	// and verify running it a second time is idempotent.
	if err := f.s.migrateProjectAssistantOwnerReader(t.Context(), f.identity); err != nil {
		t.Fatalf("first migration failed: %v", err)
	}
	if err := f.s.migrateProjectAssistantOwnerReader(t.Context(), f.identity); err != nil {
		t.Fatalf("second (idempotent) migration failed: %v", err)
	}
	// Also verify direct store helper skips empty inputs safely.
	if err := projectassistantstore.MigrateOwnerReader(t.Context(), db, f.key.MachineID, ownerReader, nil); err != nil {
		t.Fatalf("empty legacy list failed: %v", err)
	}

	// 1. Both local browser and Cloud owner now see Bot 1 as read (unread_count=0),
	//    while Bot 2 (read only by readonly device) stays unread for owner!
	checkSummary := func(token, botID string) contract.ProjectAssistantBotSummary {
		t.Helper()
		w := f.request(t, http.MethodGet, "/v1/project-assistants?machine_id="+f.key.MachineID+"&query=&cursor=&page_size=20", token, nil)
		paServerOK(t, w)
		var list contract.ProjectAssistantListResponse
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		for _, item := range list.Items {
			if item.Bot.Key.BotID == botID {
				return item
			}
		}
		t.Fatalf("bot %s missing", botID)
		return contract.ProjectAssistantBotSummary{}
	}
	if got := checkSummary(browser.Token, f.key.BotID); got.UnreadCount != 0 || got.ReadCursor.MessageSeq != bot1.Conversation.LastMessageSeq || got.ReadCursor.ReaderID != ownerReader {
		t.Fatalf("upgraded browser lost previously read Bot 1 cursor: %+v", got)
	}
	rCloud := f.cloud(t, "owner-cloud", http.MethodGet, "/v1/project-assistants?machine_id="+f.key.MachineID+"&query=&cursor=&page_size=20", nil)
	if rCloud.Status != 200 {
		t.Fatalf("cloud list: %d %s", rCloud.Status, rCloud.Body)
	}
	var cloudList contract.ProjectAssistantListResponse
	if err := json.Unmarshal(rCloud.Body, &cloudList); err != nil {
		t.Fatal(err)
	}
	for _, item := range cloudList.Items {
		if item.Bot.Key.BotID == f.key.BotID && (item.UnreadCount != 0 || item.ReadCursor.MessageSeq != bot1.Conversation.LastMessageSeq) {
			t.Fatalf("cloud owner did not receive migrated Bot 1 cursor: %+v", item)
		}
		if item.Bot.Key.BotID == "ro-only" && (item.UnreadCount != 1 || item.ReadCursor.MessageSeq != 0) {
			t.Fatalf("read-only device cursor leaked into owner on Bot 2: %+v", item)
		}
	}

	// 2. Replaying the pre-upgrade /read with identical payload succeeds (no pa_idempotency_conflict),
	//    while a conflicting payload still returns 409 pa_idempotency_conflict.
	replayRead := contract.ProjectAssistantReadRequest{
		Command: contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(f.key), Operation: contract.ProjectAssistantOperation(pa.ReadOperation), IdempotencyKey: "legacy-read-key"},
		Cursor:  contract.ProjectAssistantReadCursor{Key: pahttp.WireBotKey(f.key), ConversationID: bot1.Conversation.ID, ReaderID: "hint", MessageSeq: bot1.Conversation.LastMessageSeq},
	}
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/"+f.key.BotID+"/read", browser.Token, replayRead))
	conflictRead := replayRead
	conflictRead.Cursor.MessageSeq = 0
	paAssertHTTPFailure(t, f.request(t, http.MethodPost, "/v1/project-assistants/"+f.key.BotID+"/read", browser.Token, conflictRead), 409, pa.IdempotencyConflict)

	// 3. Migrated single-chat reaction is owned by the unified owner reader and can be removed cleanly;
	//    replaying the pre-upgrade /react command also succeeds.
	wHistAfter := f.request(t, http.MethodGet, "/v1/project-assistants/"+f.key.BotID+"/messages?machine_id="+f.key.MachineID+"&conversation_id="+bot1.Conversation.ID+"&before_seq=0&page_size=20", browser.Token, nil)
	paServerOK(t, wHistAfter)
	var histAfter contract.ProjectAssistantHistoryResponse
	if err := json.Unmarshal(wHistAfter.Body.Bytes(), &histAfter); err != nil {
		t.Fatal(err)
	}
	foundOwn := false
	for _, r := range histAfter.Items[0].Reactions {
		if r.Own && len(r.Emojis) == 1 && r.Emojis[0] == "👍" && r.Revision == 1 {
			foundOwn = true
		}
	}
	if !foundOwn {
		t.Fatalf("migrated single-chat reaction lost ownership: %+v", histAfter.Items[0].Reactions)
	}
	// Replay pre-upgrade /react.
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/"+f.key.BotID+"/react", browser.Token, contract.ProjectAssistantReactRequest{
		Command:          contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(f.key), Operation: contract.ProjectAssistantOperation(pa.ReactOperation), IdempotencyKey: "legacy-react-key"},
		Fence:            paWireFence(msgFence),
		MessageID:        targetMsg.ID,
		Emoji:            "👍",
		Present:          true,
		ExpectedRevision: 0,
	}))
	// Remove migrated single-chat reaction from the unified browser reader.
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/"+f.key.BotID+"/react", browser.Token, contract.ProjectAssistantReactRequest{
		Command:          contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(f.key), Operation: contract.ProjectAssistantOperation(pa.ReactOperation), IdempotencyKey: "remove-migrated-single"},
		Fence:            paWireFence(msgFence),
		MessageID:        targetMsg.ID,
		Emoji:            "👍",
		Present:          false,
		ExpectedRevision: 1,
	}))

	// 4. Migrated group-chat reaction is owned by the unified owner reader, can be removed,
	//    and replaying the pre-upgrade group /react succeeds.
	wGroupHist := f.request(t, http.MethodGet, "/v1/project-assistants/rooms/groups/"+groupID+"?machine_id="+f.key.MachineID+"&before_seq=0&page_size=20", browser.Token, nil)
	paServerOK(t, wGroupHist)
	var groupHist contract.ProjectAssistantGroupHistoryResponse
	if err := json.Unmarshal(wGroupHist.Body.Bytes(), &groupHist); err != nil || len(groupHist.Lines) == 0 {
		t.Fatalf("group history: %v %+v", err, groupHist)
	}
	foundGroupOwn := false
	for _, line := range groupHist.Lines {
		if line.Seq != 1 {
			continue
		}
		for _, r := range line.Reactions {
			if r.Own && len(r.Emojis) == 1 && r.Emojis[0] == "🎉" && r.Revision == 1 {
				foundGroupOwn = true
			}
		}
	}
	if !foundGroupOwn {
		t.Fatalf("migrated group reaction lost ownership: %+v", groupHist.Lines)
	}
	// Replay pre-upgrade group /react.
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/rooms/groups/"+groupID+"/reactions", browser.Token, contract.ProjectAssistantGroupReactRequest{
		Command:          contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(grpKey), Operation: contract.ProjectAssistantOperation(pa.ReactOperation), IdempotencyKey: "legacy-group-react-key"},
		ConversationID:   createdGroup.Group.ConversationID,
		GroupVersion:     createdGroup.Group.Version,
		MessageSeq:       1,
		Emoji:            "🎉",
		Present:          true,
		ExpectedRevision: 0,
	}))
	// Remove migrated group reaction cleanly.
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/rooms/groups/"+groupID+"/reactions", browser.Token, contract.ProjectAssistantGroupReactRequest{
		Command:          contract.ProjectAssistantCommand{Key: pahttp.WireBotKey(grpKey), Operation: contract.ProjectAssistantOperation(pa.ReactOperation), IdempotencyKey: "remove-migrated-group"},
		ConversationID:   createdGroup.Group.ConversationID,
		GroupVersion:     createdGroup.Group.Version,
		MessageSeq:       1,
		Emoji:            "🎉",
		Present:          false,
		ExpectedRevision: 1,
	}))
}
