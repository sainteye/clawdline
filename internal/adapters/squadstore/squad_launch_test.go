package squadstore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

func TestSquadLaunchPersistsOriginalSnapshotAndBindsOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	document := json.RawMessage(`{"definition_id":"community.example.persona.editor","scope_id":"project-test","handbook":"first"}`)
	first, err := squadstore.NewLaunch(s.DB()).PrepareSquadLaunch(ctx, document)
	if err != nil {
		t.Fatal(err)
	}
	second, err := squadstore.NewLaunch(s.DB()).PrepareSquadLaunch(ctx, document)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID || first.ActorCapability == second.ActorCapability || first.SnapshotID != second.SnapshotID {
		t.Fatal("launch identity, capability or content-addressed snapshot was not isolated")
	}
	if _, ok, err := squadstore.NewLaunch(s.DB()).AuthenticateSquadActor(ctx, first.ActorCapability); err != nil || ok {
		t.Fatalf("pending actor authenticated: ok=%t err=%v", ok, err)
	}
	if err := squadstore.NewLaunch(s.DB()).BindSquadConversation(ctx, first.ID, "conversation-1"); !errors.Is(err, squadstore.ErrSquadLaunchConflict) {
		t.Fatalf("bound without terminal: %v", err)
	}
	if err := squadstore.NewLaunch(s.DB()).RecordSquadTerminal(ctx, first.ID, "terminal-1"); err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(s.DB()).RecordSquadTerminal(ctx, first.ID, "terminal-1"); err != nil {
		t.Fatalf("same terminal retry: %v", err)
	}
	if err := squadstore.NewLaunch(s.DB()).RecordSquadTerminal(ctx, first.ID, "terminal-other"); !errors.Is(err, squadstore.ErrSquadLaunchConflict) {
		t.Fatalf("terminal reassignment: %v", err)
	}
	if err := squadstore.NewLaunch(s.DB()).BindSquadConversation(ctx, first.ID, "conversation-1"); err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(s.DB()).BindSquadConversation(ctx, first.ID, "conversation-1"); err != nil {
		t.Fatalf("same conversation retry: %v", err)
	}
	if err := squadstore.NewLaunch(s.DB()).BindSquadConversation(ctx, first.ID, "conversation-other"); !errors.Is(err, squadstore.ErrSquadLaunchConflict) {
		t.Fatalf("conversation reassignment: %v", err)
	}
	if err := squadstore.NewLaunch(s.DB()).RecordSquadTerminal(ctx, second.ID, "terminal-2"); err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(s.DB()).BindSquadConversation(ctx, second.ID, "conversation-1"); !errors.Is(err, squadstore.ErrSquadConversationTaken) {
		t.Fatalf("duplicate conversation: %v", err)
	}
	actor, ok, err := squadstore.NewLaunch(s.DB()).AuthenticateSquadActor(ctx, first.ActorCapability)
	if err != nil || !ok || actor.LaunchID != first.ID || actor.ConversationID != "conversation-1" ||
		actor.DefinitionID != "community.example.persona.editor" || actor.ScopeID != "project-test" {
		t.Fatalf("bound actor = %+v, %t, %v", actor, ok, err)
	}
	if _, ok, err := squadstore.NewLaunch(s.DB()).AuthenticateSquadActor(ctx, second.ActorCapability); err != nil || ok {
		t.Fatalf("unbound actor authenticated: ok=%t err=%v", ok, err)
	}
	if binding, ok, err := squadstore.NewLaunch(s.DB()).SquadBindingForSession(ctx, "terminal-1", "conversation-1"); err != nil || !ok ||
		binding.SnapshotID != first.SnapshotID || binding.DefinitionID != "community.example.persona.editor" ||
		binding.ScopeID != "project-test" {
		t.Fatalf("authoritative binding = %+v, %t, %v", binding, ok, err)
	}
	if _, ok, err := squadstore.NewLaunch(s.DB()).SquadBindingForSession(ctx, "terminal-2", "conversation-1"); err != nil || ok {
		t.Fatalf("wrong terminal inherited a binding: %t, %v", ok, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, snapshotID, ok, err := squadstore.NewLaunch(s.DB()).SquadSnapshotForConversation(ctx, "conversation-1")
	if err != nil || !ok || snapshotID != first.SnapshotID || !bytes.Equal(got, document) {
		t.Fatalf("reopened snapshot = %q, %q, %t, %v", got, snapshotID, ok, err)
	}
	if _, _, ok, err := squadstore.NewLaunch(s.DB()).SquadSnapshotForConversation(ctx, "legacy-conversation"); err != nil || ok {
		t.Fatalf("legacy lookup = %t, %v", ok, err)
	}
	if _, err := squadstore.NewLaunch(s.DB()).PrepareSquadResume(ctx, "legacy-conversation"); !errors.Is(err, ledger.ErrSquadLaunchUnknown) {
		t.Fatalf("legacy resume = %v", err)
	}
	if _, err := squadstore.NewLaunch(s.DB()).PrepareSquadLaunch(ctx, json.RawMessage(`{"definition_id":"community.example.persona.editor","scope_id":"project-test","handbook":"changed"}`)); err != nil {
		t.Fatal(err)
	}
	resume, err := squadstore.NewLaunch(s.DB()).PrepareSquadResume(ctx, "conversation-1")
	if err != nil || resume.SnapshotID != first.SnapshotID || resume.ID == first.ID {
		t.Fatalf("resume identity = %q, %q, %v", resume.ID, resume.SnapshotID, err)
	}
	if err := squadstore.NewLaunch(s.DB()).RecordSquadTerminal(ctx, resume.ID, "terminal-resumed"); err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(s.DB()).BindSquadConversation(ctx, resume.ID, "conversation-1"); err != nil {
		t.Fatalf("same conversation restore = %v", err)
	}
	if actor, ok, err := squadstore.NewLaunch(s.DB()).AuthenticateSquadActor(ctx, resume.ActorCapability); err != nil || !ok ||
		actor.ConversationID != "conversation-1" || actor.SnapshotID != first.SnapshotID {
		t.Fatalf("resumed actor = %+v, %t, %v", actor, ok, err)
	}
	if binding, ok, err := squadstore.NewLaunch(s.DB()).SquadBindingForSession(ctx, "terminal-resumed", "conversation-1"); err != nil || !ok ||
		binding.SnapshotID != first.SnapshotID {
		t.Fatalf("resumed binding = %+v, %t, %v", binding, ok, err)
	}
	got, snapshotID, ok, err = squadstore.NewLaunch(s.DB()).SquadSnapshotForConversation(ctx, "conversation-1")
	if err != nil || !ok || snapshotID != first.SnapshotID || !bytes.Equal(got, document) {
		t.Fatalf("resumed snapshot drifted = %q, %q, %t, %v", got, snapshotID, ok, err)
	}
}

func TestSquadConversationRebindKeepsTheTerminalAndConversationExclusive(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	document := json.RawMessage(`{"definition_id":"clawdline.persona.architect","scope_id":"project-test"}`)
	first, err := squadstore.NewLaunch(s.DB()).PrepareSquadLaunch(ctx, document)
	if err != nil {
		t.Fatal(err)
	}
	second, err := squadstore.NewLaunch(s.DB()).PrepareSquadLaunch(ctx, document)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ launch, terminal, conversation string }{{first.ID, "terminal-a", "startup"}, {second.ID, "terminal-b", "taken"}} {
		if err := squadstore.NewLaunch(s.DB()).RecordSquadTerminal(ctx, tc.launch, tc.terminal); err != nil {
			t.Fatal(err)
		}
		if err := squadstore.NewLaunch(s.DB()).BindSquadConversation(ctx, tc.launch, tc.conversation); err != nil {
			t.Fatal(err)
		}
	}
	if err := squadstore.NewLaunch(s.DB()).RebindSquadConversation(ctx, first.ID, "terminal-other", "assigned"); !errors.Is(err, squadstore.ErrSquadLaunchConflict) {
		t.Fatalf("wrong terminal rebound: %v", err)
	}
	if err := squadstore.NewLaunch(s.DB()).RebindSquadConversation(ctx, first.ID, "terminal-a", "taken"); !errors.Is(err, squadstore.ErrSquadConversationTaken) {
		t.Fatalf("another launch's conversation rebound: %v", err)
	}
	if err := squadstore.NewLaunch(s.DB()).RebindSquadConversation(ctx, first.ID, "terminal-a", "assigned"); err != nil {
		t.Fatal(err)
	}
	actor, ok, err := squadstore.NewLaunch(s.DB()).AuthenticateSquadActor(ctx, first.ActorCapability)
	if err != nil || !ok || actor.ConversationID != "assigned" {
		t.Fatalf("rebound actor = %+v, %t, %v", actor, ok, err)
	}
	if _, ok, err := squadstore.NewLaunch(s.DB()).SquadBindingForSession(ctx, "terminal-a", "startup"); err != nil || ok {
		t.Fatalf("old conversation remains bound: %t, %v", ok, err)
	}
}

func TestSquadLaunchPrepareIsAtomicAndBounded(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := squadstore.NewLaunch(s.DB()).PrepareSquadLaunch(ctx, json.RawMessage(`not-json`)); err == nil {
		t.Fatal("invalid JSON accepted")
	}
	tooLarge := append([]byte(`{"x":"`), bytes.Repeat([]byte("x"), squadstore.MaxSquadSnapshotBytes)...)
	tooLarge = append(tooLarge, []byte(`"}`)...)
	if _, err := squadstore.NewLaunch(s.DB()).PrepareSquadLaunch(ctx, tooLarge); !errors.Is(err, ledger.ErrSquadSnapshotTooLarge) {
		t.Fatalf("large snapshot = %v", err)
	}
	if _, err := s.DB().Writer().Exec(`CREATE TRIGGER refuse_squad_intent BEFORE INSERT ON squad_launches
		BEGIN SELECT RAISE(ABORT, 'injected intent failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := squadstore.NewLaunch(s.DB()).PrepareSquadLaunch(ctx, json.RawMessage(`{"definition_id":"x"}`)); err == nil {
		t.Fatal("injected intent failure was ignored")
	}
	var snapshots, launches int
	if err := s.DB().Writer().QueryRow(`SELECT COUNT(*) FROM squad_snapshots`).Scan(&snapshots); err != nil {
		t.Fatal(err)
	}
	if err := s.DB().Writer().QueryRow(`SELECT COUNT(*) FROM squad_launches`).Scan(&launches); err != nil {
		t.Fatal(err)
	}
	if snapshots != 0 || launches != 0 {
		t.Fatalf("partial prepare persisted: %d snapshots, %d launches", snapshots, launches)
	}
}

func TestSquadRoleFollowsTheLiveLaunchAndTerminal(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	launch, err := squadstore.NewLaunch(s.DB()).PrepareSquadLaunch(ctx, json.RawMessage(`{"definition_id":"personal.persona.editor","scope_id":"project-test"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(s.DB()).RecordSquadTerminal(ctx, launch.ID, "%1"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, launch, terminal, want string }{
		{"before conversation binding", launch.ID, "%1", "personal.persona.editor"},
		{"another terminal", launch.ID, "%2", ""},
		{"new process in same terminal", "", "%1", ""},
		{"unknown launch", "unknown", "%1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := squadstore.NewLaunch(s.DB()).SquadRoleForLaunch(ctx, tc.launch, tc.terminal)
			if err != nil || got != tc.want {
				t.Fatalf("role=%q err=%v; want %q", got, err, tc.want)
			}
		})
	}
	if err := squadstore.NewLaunch(s.DB()).BindSquadConversation(ctx, launch.ID, "conversation"); err != nil {
		t.Fatal(err)
	}
	if got, err := squadstore.NewLaunch(s.DB()).SquadRoleForLaunch(ctx, launch.ID, "%1"); err != nil || got != "personal.persona.editor" {
		t.Fatalf("bound launch role=%q err=%v", got, err)
	}
	if _, err := s.DB().Writer().ExecContext(ctx, `UPDATE squad_snapshots SET document=? WHERE id=?`, []byte(`{"definition_id":"personal.persona.changed"}`), launch.SnapshotID); err != nil {
		t.Fatal(err)
	}
	if got, err := squadstore.NewLaunch(s.DB()).SquadRoleForLaunch(ctx, launch.ID, "%1"); err == nil || got != "" {
		t.Fatalf("corrupt snapshot role=%q err=%v", got, err)
	}
}
