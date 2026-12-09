//go:build unix

package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A credential the broker could not read once is not a credential that is
// gone. Before, one unreadable pass refused the child's offline acceptance
// and progress receipts for the life of the process, and the task stayed
// unbriefed although its child had signed with the right credential.
func TestAnUnreadableCredentialPassDoesNotDiscardOfflineReceipts(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	b, ctx := newTestBroker(t)
	now := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	b.Ledger.Clock = func() time.Time { return now }
	id := "f1111111-1111-4111-8111-111111111111"
	secret := brokerstate.NewSecret()
	r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Assistant: "claude", State: model.StateSpawning, CreatedAt: now,
		Claims: []string{}, TimeoutMinutes: 240, SpawnedAt: now, ChildTerminalID: "%7", ChildBackend: "tmux"}
	if err := b.Ledger.Save(ctx, r, localCredentialPrefix+brokerstate.HashSecret(secret), "task.spawned"); err != nil {
		t.Fatal(err)
	}
	b.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Complete: true, Sources: map[string]bool{"tmux": true}, Sessions: []session.Session{
			{ID: "%7", Backend: session.BackendTmux, Assistant: session.AssistantClaude, State: session.StateWorking},
		}}
	}
	dir := b.Ledger.Resources.Tasks.Path(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := b.Ledger.Resources.Tasks.WriteCredential(id, secret); err != nil {
		t.Fatal(err)
	}
	if err := taskdir.WriteReceipt(dir, taskdir.Progress{Secret: secret}); err != nil {
		t.Fatal(err)
	}
	if err := taskdir.WriteReceipt(dir, taskdir.Progress{Secret: secret, Note: "The approach changed."}); err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(dir, "credential")

	// The fault: the credential cannot be opened for one pass.
	if err := os.Chmod(credential, 0o000); err != nil {
		t.Fatal(err)
	}
	b.Beat.Pass(ctx)
	if got, _, _ := b.Ledger.Record(ctx, id); got.State != model.StateSpawning || !got.AcceptedAt.IsZero() {
		t.Fatalf("an unreadable credential settled the receipt: %q accepted_at=%v", got.State, got.AcceptedAt)
	}

	// The next pass that can read it takes both receipts.
	if err := os.Chmod(credential, 0o600); err != nil {
		t.Fatal(err)
	}
	b.Beat.Pass(ctx)
	got, _, _ := b.Ledger.Record(ctx, id)
	if got.State != model.StateBriefed || got.AcceptedAt.IsZero() {
		t.Fatalf("after one unreadable pass the signed offline receipt left %q accepted_at=%v", got.State, got.AcceptedAt)
	}
	if had, err := testSQLite(b.Ledger.Store).Tasks.Broker.HasBrokerNote(ctx, id, "The approach changed."); err != nil || !had {
		t.Fatalf("after one unreadable pass the signed progress note was not kept: %v %v", had, err)
	}

	// The control: a credential that is really gone is still refused.
	if err := os.Remove(credential); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Ledger.Accept(ctx, id, secret); refusalCode(err) != "task_credential_unavailable" {
		t.Fatalf("a removed credential answered %v, want task_credential_unavailable", err)
	}
}
