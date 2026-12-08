package projectassistantstore

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestBotScratchUpkeepKeepsNewestFilesAndPublishedSnapshots(t *testing.T) {
	state := t.TempDir()
	writer := Outputs{Dir: filepath.Join(state, "attachments"), ScratchDir: filepath.Join(state, "scratch")}
	a := pa.BotKey{MachineID: "machine", BotID: "bot-a"}
	b := pa.BotKey{MachineID: "machine", BotID: "bot-b"}
	dirA, err := writer.Scratch(a)
	if err != nil {
		t.Fatal(err)
	}
	dirB, err := writer.Scratch(b)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	write := func(dir, name string, data []byte, age time.Duration) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		at := now.Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ttl := time.Duration(capacity.BotScratchRetentionSecondsLimit) * time.Second
	expired := write(dirA, "forgotten.txt", []byte("draft"), ttl+time.Hour)
	own := write(dirA, "newest.txt", []byte("keep"), time.Minute)
	foreign := write(dirB, "older.txt", []byte("keep"), time.Hour)
	data := [][]byte{[]byte("<h1>Published</h1>"), {137, 80, 78, 71, 13, 10, 26, 10}}
	var captured []pa.Output
	var originals []string
	for i, name := range []string{"report.html", "picture.png"} {
		path := write(dirA, name, data[i], time.Duration(3-i)*time.Hour)
		out, err := writer.Snapshot(t.Context(), a, t.TempDir(), path, i == 0, func() error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		out.ID, out.Name = name, name
		if i == 0 {
			out.ArtifactID = name
		}
		captured = append(captured, out)
		originals = append(originals, path)
	}
	readings, err := writer.MaintainScratch(t.Context(), now)
	if err != nil || readings[ScratchIdentity(a)].Removed != 1 {
		t.Fatalf("expiry: %+v %v", readings, err)
	}
	if _, err := os.Stat(expired); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired source: %v", err)
	}
	for _, path := range originals {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("recent publications are still within the grace period", err)
		}
	}
	readings, err = writer.maintainScratch(t.Context(), now.Add(-ttl), int64(len(data[1])+len("keep")))
	if err != nil || readings[ScratchIdentity(a)].Removed != 1 {
		t.Fatalf("first pressure pass: %+v %v", readings, err)
	}
	if _, err := os.Stat(originals[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oldest source under pressure: %v", err)
	}
	if _, err := os.Stat(originals[1]); err != nil {
		t.Fatal("the next newest file still fits", err)
	}
	readings, err = writer.maintainScratch(t.Context(), now.Add(-ttl), int64(len("keep")))
	if err != nil || readings[ScratchIdentity(a)].Removed != 1 {
		t.Fatalf("second pressure pass: %+v %v", readings, err)
	}
	for i, out := range captured {
		if _, err := os.Stat(originals[i]); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("source remained: %v", err)
		}
		got, err := writer.ReadAll(t.Context(), a, out)
		if err != nil || !bytes.Equal(got, data[i]) {
			t.Fatalf("published %s after source removal: %q %v", out.Name, got, err)
		}
	}
	for _, path := range []string{own, foreign} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("unexpired file was evicted: %v", err)
		}
	}
}

type atEvictionContext struct {
	context.Context
	checks  int
	refresh func()
}

func (c *atEvictionContext) Err() error {
	c.checks++
	if c.checks == 4 {
		c.refresh()
	}
	return c.Context.Err()
}

func TestBotScratchRefreshKeepsNewWriteAndExpiresStableFile(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for index, name := range []string{"first", "second"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("synthetic fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		modified := now.Add(-time.Duration(10-index) * 24 * time.Hour)
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	first := filepath.Join(dir, "first")
	ctx := &atEvictionContext{Context: t.Context(), refresh: func() {
		if err := os.Chtimes(first, now, now); err != nil {
			t.Fatal(err)
		}
	}}
	reading, sweepErr := maintainBotScratch(ctx, root, now.Add(-7*24*time.Hour), 1024)
	if _, err := os.Stat(first); err != nil {
		t.Fatalf("refreshed file should survive: %v", err)
	}
	if _, err := root.Stat("second"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stable 9-day-old file remained: stat=%v, sweep=%v, reading=%+v", err, sweepErr, reading)
	}
}

func TestBotScratchClaimKeepsAReplacementAndRecoversWithNoOverwrite(t *testing.T) {
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	write := func(path, content string) {
		t.Helper()
		if err := dir.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path, want string) {
		t.Helper()
		data, err := dir.ReadFile(path)
		if string(data) != want || err != nil {
			t.Fatalf("%s = %q, %v", path, data, err)
		}
	}
	write("draft.txt", "scanned")
	before, err := dir.Stat("draft.txt")
	if err != nil {
		t.Fatal(err)
	}
	write("next.txt", "replacement")
	if err := dir.Remove("draft.txt"); err != nil {
		t.Fatal(err)
	}
	if err := dir.Rename("next.txt", "draft.txt"); err != nil {
		t.Fatal(err)
	}
	if action, err := claimScratchFile(dir, scratchFile{"draft.txt", before}); err != nil || action != scratchKept {
		t.Fatalf("replacement claim = %v, %v", action, err)
	}
	check("draft.txt", "replacement")

	claim := scratchClaimPrefix + "synthetic-claim"
	if err := dir.Mkdir(claim, 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(claim, "source"), "draft.txt")
	write(filepath.Join(claim, "file"), "claimed before interruption")
	if err := recoverScratchClaims(dir); !errors.Is(err, os.ErrExist) {
		t.Fatalf("restore should retain both versions: %v", err)
	}
	check("draft.txt", "replacement")
	check(filepath.Join(claim, "file"), "claimed before interruption")
	if err := dir.Remove("draft.txt"); err != nil {
		t.Fatal(err)
	}
	if err := recoverScratchClaims(dir); err != nil {
		t.Fatal(err)
	}
	check("draft.txt", "claimed before interruption")
	if _, err := dir.Stat(claim); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("completed claim still present: %v", err)
	}
}

func TestBotScratchCaseAliasIsNotAWorkspaceSource(t *testing.T) {
	workspace := t.TempDir()
	outs := Outputs{Dir: filepath.Join(workspace, "attachments"), ScratchDir: filepath.Join(workspace, "scratch")}
	own := pa.BotKey{MachineID: "source", BotID: "bot-a"}
	other, err := outs.Scratch(pa.BotKey{MachineID: "source", BotID: "bot-b"})
	if err != nil {
		t.Fatal(err)
	}
	workspace, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(workspace, "SCRATCH", filepath.Base(other))
	if _, err := os.Stat(alias); errors.Is(err, os.ErrNotExist) {
		t.Skip("case-sensitive filesystem")
	} else if err != nil {
		t.Fatal(err)
	}
	names := []string{"image.png", "report.html"}
	for i, name := range names {
		path := filepath.Join(alias, name)
		if err := os.WriteFile(filepath.Join(other, name), []byte("foreign"), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := outs.Snapshot(t.Context(), own, workspace, path, i == 1, func() error { return nil })
		var denied *pa.OutputSourceRefusal
		if !errors.As(err, &denied) || denied.Code != pa.ScopeDenied || strings.Contains(denied.Scratch, filepath.Base(other)) {
			t.Fatalf("case-folded %s: %v", name, err)
		}
	}
}
