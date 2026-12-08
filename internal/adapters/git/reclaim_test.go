package git

import (
	"context"
	"testing"
)

// PRE-03 regression: DeleteRefCAS verifies targetRef == expectedTargetCommit in
// the same atomic git ref transaction as deleting the task branch ref. If the
// target ref moves or rewinds after ancestry verification, the task branch must
// be preserved untouched.
func TestDeleteRefCASVerifiesTargetOIDAtomically(t *testing.T) {
	ctx := context.Background()
	repo, run := mergedRepository(t)
	g := New()

	taskID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	taskRef := "refs/heads/clawdline/task/" + taskID
	targetRef := "refs/heads/main"

	baseOID := run("rev-parse", targetRef)
	run("checkout", "-q", "-b", "clawdline/task/"+taskID)
	run("commit", "-q", "--allow-empty", "-m", "task work")
	taskOID := run("rev-parse", taskRef)
	run("checkout", "-q", "main")
	run("merge", "-q", "--no-ff", "clawdline/task/"+taskID, "-m", "merge task")
	mergedMainOID := run("rev-parse", targetRef)

	// Rewind main back to baseOID AFTER ancestry was checked against mergedMainOID.
	run("reset", "--hard", baseOID)
	if err := g.DeleteRefCAS(ctx, repo, taskRef, taskOID, targetRef, mergedMainOID); err == nil {
		t.Fatal("DeleteRefCAS succeeded even though target ref rewound after ancestry check")
	}
	if got, err := g.RefCommit(ctx, repo, taskRef); err != nil || got != taskOID {
		t.Fatalf("task branch was not preserved after target rewind: got=%q err=%v", got, err)
	}

	// Reject malformed target refs and target OIDs.
	for _, tc := range []struct {
		name, target, targetOID string
	}{
		{"unqualified target", "main", baseOID},
		{"whitespace injection", "refs/heads/main\ndelete refs/heads/main", baseOID},
		{"same ref as target", taskRef, taskOID},
		{"non-hex target oid", targetRef, "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"},
	} {
		if err := g.DeleteRefCAS(ctx, repo, taskRef, taskOID, tc.target, tc.targetOID); err == nil {
			t.Fatalf("%s: expected DeleteRefCAS error", tc.name)
		}
	}

	// Re-merge so main is back at mergedMainOID; matching target OID deletes atomically.
	run("reset", "--hard", mergedMainOID)
	if err := g.DeleteRefCAS(ctx, repo, taskRef, taskOID, targetRef, mergedMainOID); err != nil {
		t.Fatalf("DeleteRefCAS with matching target OID failed: %v", err)
	}
	if _, err := g.RefCommit(ctx, repo, taskRef); err == nil {
		t.Fatal("task branch should have been deleted when both OIDs matched")
	}
}
