package projectsops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/memory"
)

func TestADueProjectDreamAsksTheModelAndAppliesWhatTheRulesAllow(t *testing.T) {
	svc := newTestService(t, Options{StateDir: t.TempDir()})
	store := svc.ProjectMemoryStore()
	const key = "repo-0123abcd"
	for i := range 5 {
		e := memory.Entry{Name: fmt.Sprintf("ship-%d", i), Description: "d", Type: memory.TypeProject, Body: fmt.Sprintf("stage %d\n", i)}
		if _, err := store.Add(key, e); err != nil {
			t.Fatal(err)
		}
	}
	dir, _ := store.Dir(key)
	files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	old := time.Now().Add(-time.Hour)
	for _, f := range files {
		_ = os.Chtimes(f, old, old)
	}
	model := projectMemoryDream
	t.Cleanup(func() { projectMemoryDream = model })
	var asked []string
	projectMemoryDream = func(_ context.Context, assistant, system, material, schema string) ([]byte, error) {
		asked = append(asked, assistant)
		if !strings.Contains(material, "### ship-0") || system != memory.MindPrompt || schema != memory.MindSchema {
			t.Errorf("material or prompt not sent")
		}
		return []byte(`{"archive":[{"name":"ship-0","successor":"ship-4","why":"later"}],"merge":[]}`), nil
	}
	near := true
	svc.runtime.ObserveQuota = func(string, time.Time) limits.Quota {
		return limits.Quota{Windows: []limits.Window{{Hit: near}}}
	}
	if err := svc.dreamOneProject(context.Background(), store, key, time.Now()); err != nil || len(asked) != 0 {
		t.Fatalf("usage past 75%%: err=%v asked=%v", err, asked)
	}
	near = false
	if err := svc.dreamOneProject(context.Background(), store, key, time.Now()); err != nil || strings.Join(asked, ",") != "claude" {
		t.Fatalf("err=%v asked=%v", err, asked)
	}
	if got, _ := store.Get(key, "ship-0"); got.Replacement != "ship-4" {
		t.Fatalf("ship-0 = %+v, want archived into ship-4", got)
	}
	if err := svc.dreamOneProject(context.Background(), store, key, time.Now()); err != nil || len(asked) != 1 {
		t.Fatalf("a second pass the same day asked again: err=%v asked=%v", err, asked)
	}
}
