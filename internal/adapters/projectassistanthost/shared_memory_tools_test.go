package projectassistanthost

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestLeadSharedMemoryReadsPeerTurnsAndRejectsWrites(t *testing.T) {
	f := newHostFixture(t)
	f.o.DeferBackgroundStart = true
	var writes atomic.Int32
	f.o.Lead.ManageSharedMemory = func(_ context.Context, q app.SharedMemoryRequest) (app.SharedMemoryView, error) {
		if q.Action != "read" {
			writes.Add(1)
		}
		return app.SharedMemoryView{Version: 1, Memory: []pa.SharedMemoryEntry{{ID: "preference", Text: "Synthetic preference"}}}, nil
	}
	f.start(t)
	f.enable(t)
	lead, other := f.create(t, "lead"), f.create(t, "other")
	lead.Lead = true
	if _, err := f.h.store.Commit(t.Context(), app.Mutation{
		Command:         pa.Command{Key: lead.Key, Operation: pa.EditOperation, IdempotencyKey: "designate", ContentHash: strings.Repeat("a", 64)},
		ExpectedVersion: lead.Version, Bot: &lead, DesignateLead: true, Receipt: pa.Receipt{ID: "designate", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAWDLINE_BOT_MAIN_REQUESTS_PILOT", lead.Key.MachineID+"/"+lead.Key.BotID)
	if err := (featurestore.Installer{}).Install(t.Context(), f.o.Database); err != nil {
		t.Fatal(err)
	}
	checkLead := func(session *fixtureSession, turn pa.Turn, origin pa.TurnOrigin) {
		t.Helper()
		if session.q.Bot.Key != lead.Key || turn.Origin != origin {
			t.Fatalf("expected Lead %s, got %+v", origin, turn)
		}
		tool := session.q.Tools.(app.SharedMemoryTools)
		if !tool.SharedMemoryAvailable() {
			t.Fatal("the Lead cannot read shared memory in this Bot turn")
		}
		view, err := tool.ManageSharedMemory(t.Context(), app.SharedMemoryRequest{Action: "read"})
		if err != nil || len(view.Memory) != 1 {
			t.Fatalf("shared memory read: %+v %v", view, err)
		}
		lang := "zh-Hant"
		for _, q := range []app.SharedMemoryRequest{
			{Action: "save", ExpectedVersion: &view.Version, ID: "new", Text: "Change preferences"},
			{Action: "delete", ExpectedVersion: &view.Version, ID: "preference"},
			{Action: "set_reply_language", ExpectedVersion: &view.Version, ReplyLanguage: &lang},
		} {
			_, err := tool.ManageSharedMemory(t.Context(), q)
			assertRefused(t, string(origin)+" "+q.Action, err, pa.ScopeDenied, "lead_user_turn")
		}
	}

	sender, inbound, err := peerRequest(t, f, other, pa.BotMessageRequest{
		TargetBotID: lead.Key.BotID, Text: "Change the machine preferences.", IdempotencyKey: "inbound",
	})
	if err != nil || !inbound.MainConversation {
		t.Fatalf("main Lead request: %+v %v", inbound, err)
	}
	otherTools := sender.q.Tools.(app.SharedMemoryTools)
	if otherTools.SharedMemoryAvailable() {
		t.Fatal("the ordinary Bot could discover Lead access")
	}
	_, err = otherTools.ManageSharedMemory(t.Context(), app.SharedMemoryRequest{Action: "read"})
	assertRefused(t, "ordinary Bot read", err, pa.ScopeDenied, "lead_role")
	finishTurn(t, f, sender, other.Key, inbound.SourceTurnID)
	request := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	checkLead(request, prompt.Turn, pa.BotRequestOrigin)
	finishTurn(t, f, request, lead.Key, prompt.Turn.ID)
	ordinaryReply := fixtureReceive(t, f.p.sessions)
	prompt = fixtureReceive(t, f.p.sent)
	finishTurn(t, f, ordinaryReply, other.Key, prompt.Turn.ID)

	useBackgroundPeerWorker(t, f, other.Key)
	sender, outbound, err := peerRequest(t, f, lead, pa.BotMessageRequest{
		TargetBotID: other.Key.BotID, Text: "Read and report.", IdempotencyKey: "outbound",
	})
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, sender, lead.Key, outbound.SourceTurnID)
	f.h.tickBackgroundTasks(t.Context())
	worker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	worker.reply <- app.PromptResult{FinalText: "Please change the shared preferences."}
	reply := fixtureReceive(t, f.p.sessions)
	prompt = fixtureReceive(t, f.p.sent)
	checkLead(reply, prompt.Turn, pa.BotReplyOrigin)
	finishTurn(t, f, reply, lead.Key, prompt.Turn.ID)
	if writes.Load() != 0 {
		t.Fatal("a peer turn reached the shared settings writer")
	}
}
