package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestClaudeProjectHistoryFindsHashedAndLegacyFolders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))

	// These suffixes are from Claude Code's UTF-16 hash of the entire cwd.
	root, driveSlug, hash := "/", "-", "e8ywdn"
	if runtime.GOOS == "windows" {
		root, driveSlug, hash = `C:\`, "C--", "809lgs"
	}
	cwd := filepath.Join(root, strings.Repeat("team", 27), strings.Repeat("project", 17)+"😀")
	legacy := driveSlug + strings.Repeat("team", 27) + "-" + strings.Repeat("project", 17) + "--"
	hashed := legacy[:200] + "-" + hash
	const currentID = "c6000001-0000-4000-8000-000000000001"
	const legacyID = "c6000002-0000-4000-8000-000000000002"
	row, err := json.Marshal(map[string]any{"type": "user", "cwd": cwd,
		"message": map[string]string{"role": "user", "content": "open the long-path project"}})
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, id string) string {
		t.Helper()
		folder := filepath.Join(home, ".claude", "projects", name)
		if err := os.MkdirAll(folder, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(folder, id+".jsonl")
		if err := os.WriteFile(path, append(row, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	currentFile := write(hashed, currentID)
	write(legacy[:200]+"-wrong", currentID)

	p := NewPlaces(nil, nil)
	if found := p.recorded(60, 240); len(found) != 1 || found[0].Path != cwd {
		t.Errorf("discovery from hashed folder = %+v, want only %q", found, cwd)
	}
	place := Place{Path: cwd}
	if !Recorded(place, AssistantClaude, currentID) {
		t.Error("the hashed conversation is unavailable to resume")
	}
	legacyFile := write(legacy, legacyID)
	duplicate := write(legacy, currentID)
	newer := time.Now().Add(time.Hour)
	if err := os.Chtimes(duplicate, newer, newer); err != nil {
		t.Fatal(err)
	}
	if !Recorded(place, AssistantClaude, legacyID) {
		t.Error("the legacy conversation is unavailable to resume")
	}
	if found := p.recorded(60, 240); len(found) != 1 || found[0].Path != cwd {
		t.Errorf("discovery with both folder names = %+v, want only %q", found, cwd)
	}

	host := &transcript.Host{Home: home}
	item := session.Session{Assistant: session.AssistantClaude, CWD: cwd, ConversationID: currentID}
	if path := host.RecordPath(item); path != currentFile {
		t.Errorf("current record path = %q, want %q", path, currentFile)
	}
	item.ConversationID = legacyID
	if path := host.RecordPath(item); path != legacyFile {
		t.Errorf("legacy record path = %q, want %q", path, legacyFile)
	}
	open, err := filepath.EvalSymlinks(currentFile)
	if err != nil {
		t.Fatal(err)
	}
	rows := ClaudePast(place, map[string]bool{open: true}, PastTitles{}, 2, 2)
	live := map[string]bool{}
	for _, past := range rows {
		live[past.ID] = past.Live
	}
	if _, foundLegacy := live[legacyID]; len(rows) != 2 || !foundLegacy || !live[currentID] || live[legacyID] {
		t.Errorf("past conversations = %+v, want both records once each with only the current record live", rows)
	}
}
