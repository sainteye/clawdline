package browserbridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bot "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestBotUploadUsesOnlyItsOwnScratch(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(root, "scratch", "bot-a")
	other := filepath.Join(root, "scratch", "bot-b")
	for _, dir := range []string{own, other} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "example.png"), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A workspace that contains state still cannot read another Bot's scratch.
	scope := uploadSource{scope: bot.BotFileScope{Workspace: root, Scratch: own}}
	raw, err := json.Marshal(uploadRequest{Label: "File", Paths: []string{filepath.Join(own, "example.png")}})
	if err != nil {
		t.Fatal(err)
	}
	if wire, err := prepareUpload(t.Context(), raw, scope, filepath.Join(root, "valid")); err != nil || !strings.Contains(string(wire), "example.png") {
		t.Fatalf("own scratch upload: %s %v", wire, err)
	}
	forbiddenPaths := []string{filepath.Join(other, "example.png"), filepath.Join("scratch", "bot-b", "example.png")}
	caseAlias := filepath.Join(root, "SCRATCH", "bot-b", "example.png")
	if _, err := os.Stat(caseAlias); err == nil {
		forbiddenPaths = append(forbiddenPaths, caseAlias)
	}
	for _, forbidden := range forbiddenPaths {
		raw, err := json.Marshal(uploadRequest{Label: "File", Paths: []string{forbidden}})
		if err != nil {
			t.Fatal(err)
		}
		wire, err := prepareUpload(t.Context(), raw, scope, filepath.Join(root, "invalid"))
		var arg *ArgError
		if wire != nil || !errors.As(err, &arg) || arg.Field != "paths[0]" || !strings.Contains(arg.Message, own) {
			t.Fatalf("outside upload: %s %v", wire, err)
		}
	}
}

func TestPrepareUploadChecksEveryPathAndKeepsContentsOffTheWire(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	regular := filepath.Join(root, "synthetic.txt")
	if err := os.WriteFile(regular, []byte("synthetic content"), 0600); err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(root, ".env")
	if err := os.WriteFile(credential, nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "alias.txt")
	linkCreated := os.Symlink(credential, link) == nil
	outside := filepath.Join(t.TempDir(), "other.txt")
	if err := os.WriteFile(outside, nil, 0600); err != nil {
		t.Fatal(err)
	}
	request := func(paths ...string) json.RawMessage {
		raw, err := json.Marshal(map[string]any{"label": "Files", "paths": paths})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	snapshot := filepath.Join(t.TempDir(), "snapshot")
	wire, err := prepareUpload(t.Context(), request(filepath.Base(regular), regular), uploadSource{scope: bot.BotFileScope{Workspace: root}}, snapshot)
	var result struct {
		Files []uploadFile `json:"files"`
	}
	if err != nil || json.Unmarshal(wire, &result) != nil || len(result.Files) != 2 ||
		result.Files[0] != (uploadFile{Path: filepath.Join(snapshot, "0", "synthetic.txt"), Name: "synthetic.txt", Bytes: 17}) ||
		result.Files[1].Path != filepath.Join(snapshot, "1", "synthetic.txt") || strings.Contains(string(wire), "synthetic content") {
		t.Fatalf("wire=%s err=%v", wire, err)
	}

	replaced := filepath.Join(root, "replaced.txt")
	if err := os.Rename(regular, replaced); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(regular, []byte("different content"), 0600); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(result.Files[0].Path); err != nil || string(data) != "synthetic content" {
		t.Fatalf("the snapshot followed a source replacement: %q %v", data, err)
	}

	for _, tc := range []struct{ name, path, directory, reason string }{
		{"directory", root, "", "regular file"},
		{"missing", filepath.Join(root, "missing.txt"), "", "unavailable"},
		{"outside", outside, root, "working directory"},
		{"credential", credential, "", "credential store"},
		{"symlink to credential", link, "", "credential store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.path == link && !linkCreated {
				t.Skip("this test process cannot create symlinks")
			}
			wire, err := prepareUpload(t.Context(), request(regular, tc.path), uploadSource{scope: bot.BotFileScope{Workspace: tc.directory}}, filepath.Join(t.TempDir(), "snapshot"))
			var arg *ArgError
			if wire != nil || !errors.As(err, &arg) || arg.Field != "paths[1]" || !strings.Contains(arg.Message, tc.reason) {
				t.Fatalf("wire=%s err=%v", wire, err)
			}
			if strings.Contains(err.Error(), tc.path) {
				t.Fatalf("path leaked in refusal: %v", err)
			}
		})
	}
	for _, arg := range []json.RawMessage{
		json.RawMessage(`{"label":"Files","name":"legacy.txt","data":"Zg=="}`),
		json.RawMessage(`{"label":"Files","files":[{"path":"synthetic.txt","bytes":1}]}`),
	} {
		if wire, err := prepareUpload(t.Context(), arg, uploadSource{scope: bot.BotFileScope{Workspace: root}}, filepath.Join(t.TempDir(), "snapshot")); wire != nil || !errors.Is(err, BadRequest) {
			t.Fatalf("untrusted file metadata was accepted: %s, %v", wire, err)
		}
	}
}

func TestUploadPreparationReleasesTheStopFence(t *testing.T) {
	b, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := OpenProfiles("", nil, b)
	if err != nil {
		t.Fatal(err)
	}
	b.owner[1] = "session"
	b.current["session"] = 1
	b.host = HostInfo{Mode: "isolated", LastPoll: time.Now().Unix(), Editing: "1", UploadPaths: "1"}
	started := make(chan struct{})
	b.stageUpload = func(ctx context.Context, raw json.RawMessage, files uploadSource, snapshot string) (json.RawMessage, error) {
		close(started)
		<-ctx.Done()
		return nil, Cancelled
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := profiles.DoSession(ctx, "session", "upload", json.RawMessage(`{"label":"Files","paths":["fixture"]}`), profilesPolicy(), "isolated", true)
		finished <- err
	}()
	select {
	case <-ctx.Done():
		t.Fatal("the upload did not start")
	case <-started:
	}
	if err := profiles.SetStopped(true); err != nil {
		t.Fatal(err)
	}
	if err := <-finished; err != Stopped || b.Status().Pending != 0 {
		t.Fatalf("a stopped upload reached the queue or lost the refusal: %v", err)
	}
}

func TestOldWorkerCannotTakeAQueuedUpload(t *testing.T) {
	b, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b.owner[1] = "session"
	b.current["session"] = 1
	b.host = HostInfo{Mode: "isolated", LastPoll: time.Now().Unix(), Editing: "1", UploadPaths: "1"}
	b.stageUpload = func(ctx context.Context, raw json.RawMessage, files uploadSource, snapshot string) (json.RawMessage, error) {
		return json.RawMessage(`{"files":[{"path":"synthetic"}]}`), nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := b.Do(ctx, "session", "upload", json.RawMessage(`{"label":"Files","paths":["fixture"]}`))
		finished <- err
	}()
	for b.Status().Pending == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if commands := b.Poll(ctx, HostInfo{Mode: "isolated", Editing: "1"}); len(commands) != 0 {
		t.Fatal("an older worker received an upload")
	}
	if err := <-finished; err != ExtensionReloadRequired {
		t.Fatalf("upload refusal: %v", err)
	}
}

func TestTakeoverWaitsForTheDispatchedUploadReceipt(t *testing.T) {
	dir := t.TempDir()
	b, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.owner[1] = "session"
	b.current["session"] = 1
	info := HostInfo{Mode: "isolated", LastPoll: time.Now().Unix(), Editing: "1", UploadPaths: "1"}
	b.host = info
	b.stageUpload = func(context.Context, json.RawMessage, uploadSource, string) (json.RawMessage, error) {
		return json.RawMessage(`{"files":[{"path":"synthetic"}]}`), nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := b.Do(ctx, "session", "upload", json.RawMessage(`{"label":"Files","paths":["fixture"]}`))
		finished <- err
	}()
	commands := b.Poll(ctx, info)
	if len(commands) != 1 || commands[0].Op != "upload" {
		t.Fatalf("the worker should receive one upload: %v", commands)
	}
	if err := b.SetPersonControl(1, true); err != SessionBusy {
		t.Fatalf("takeover must wait for the accepted action: %v", err)
	}
	restarted, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	restarted.now = func() time.Time { return time.UnixMilli(commands[0].ExpiresAtMillis).Add(time.Minute) }
	if err := restarted.SetPersonControl(1, true); err != SessionBusy {
		t.Fatalf("restart and a passed deadline must keep the unsettled handoff: %v", err)
	}
	if err := b.Deliver([]Result{{ID: commands[0].ID, Tab: 1, OK: true}}); err != nil {
		t.Fatal(err)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if err := b.SetPersonControl(1, true); err != nil {
		t.Fatalf("takeover after the receipt: %v", err)
	}
}
