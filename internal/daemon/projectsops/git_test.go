package projectsops

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestSessionGitReadsStatusAndDiffThroughTheSharedPrefix(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	f := newProjectFixture(t, Options{})
	if out, err := exec.Command("git", "-C", f.root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(f.root, "notes.txt"), []byte("unfinished\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.bindSessions(session.Session{ID: "%19", CWD: f.root, Assistant: session.AssistantCodex})
	base := "/v1/sessions/%2519/git"

	if denied := f.request(http.MethodGet, base, "", "", ""); denied.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d %s", denied.Code, denied.Body)
	}
	status := f.request(http.MethodGet, base, "", "", f.reader)
	var reply contract.GitReply
	if err := json.Unmarshal(status.Body.Bytes(), &reply); err != nil || status.Code != http.StatusOK ||
		len(reply.Git.Files) != 1 || reply.Git.Files[0].Path != "notes.txt" {
		t.Fatalf("status = %d %s (%v)", status.Code, status.Body, err)
	}
	diff := f.request(http.MethodGet, base+"/diff?path=notes.txt", "", "", f.reader)
	var patch contract.GitDiffReply
	if err := json.Unmarshal(diff.Body.Bytes(), &patch); err != nil || diff.Code != http.StatusOK ||
		len(patch.Diff.Patches) != 1 || !strings.Contains(patch.Diff.Patches[0].UnifiedDiff, "+unfinished") {
		t.Fatalf("diff = %d %s (%v)", diff.Code, diff.Body, err)
	}
}
