package projectassistanthost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	store "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestOutputToolsUseCurrentTurnAndDurableIdempotency(t *testing.T) {
	n := startNative(t, func(f *hostFixture) { f.o.Outputs = store.Outputs{Dir: t.TempDir()} })
	path := filepath.Join(n.f.repo, "report.html")
	if err := os.WriteFile(path, []byte("<h1>First</h1>"), 0600); err != nil {
		t.Fatal(err)
	}
	notify := false
	q := app.OutputRequest{Path: path, HTML: true, Title: "Report", Notify: &notify}
	ctx := context.Background()
	one, err := n.tools.PublishOutput(ctx, "first", q)
	if err != nil || one.Quiet {
		t.Fatal("new artifacts always produce a chat card", one, err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	retry, err := n.tools.PublishOutput(ctx, "first", q)
	if err != nil || retry != one {
		t.Fatal("retry depended on source", retry, err)
	}
	changed := q
	changed.Title = "Changed"
	if _, err = n.tools.PublishOutput(ctx, "first", changed); pa.Code(err) != pa.IdempotencyConflict {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("<h1>Latest</h1>"), 0600); err != nil {
		t.Fatal(err)
	}
	q.Artifact = one.ArtifactID
	q.Title = "Latest"
	two, err := n.tools.PublishOutput(ctx, "second", q)
	if err != nil || two.ArtifactID != one.ArtifactID || two.SHA256 == one.SHA256 || !two.Quiet {
		t.Fatal(two, err)
	}
	items, err := n.tools.ListArtifacts(ctx)
	// The library adds the initial display-title revision to the immutable
	// publication; every other field must still match the latest output.
	displayed := two
	displayed.TitleVersion = 1
	if err != nil || len(items) != 1 || items[0].Output != displayed || items[0].Path == "" {
		t.Fatal(items, err)
	}
	stored, err := os.ReadFile(items[0].Path)
	if err != nil || string(stored) != "<h1>Latest</h1>" {
		t.Fatal("native latest path", err)
	}
	x, err := n.f.h.store.Export(ctx, n.bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	versions, cards := 0, 0
	for _, m := range x.Messages {
		if m.Output != nil {
			versions++
			if !m.Output.Quiet {
				cards++
			}
		}
	}
	if versions != 2 || cards != 1 {
		t.Fatal("quiet update changed the number of artifact cards", versions, cards)
	}
	replaceNativeTurn(t, n, false)
	if _, err = n.tools.PublishOutput(ctx, "stale", q); pa.Code(err) != pa.StaleGeneration {
		t.Fatal("stale execution published", err)
	}
	x, err = n.f.h.store.Export(ctx, n.bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range x.Messages {
		if m.Output != nil && m.Output.ID == "stale" {
			t.Fatal("stale card")
		}
	}
}

func TestOutputToolsPublishFromBotScratch(t *testing.T) {
	state, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := startNative(t, func(f *hostFixture) {
		f.o.Outputs = store.Outputs{Dir: filepath.Join(state, "attachments"), ScratchDir: filepath.Join(state, "scratch")}
	})
	botScratch := func(botID string) string {
		id := sha256.Sum256([]byte(n.bot.Key.MachineID + "\x00" + botID))
		return filepath.Join(state, "scratch", hex.EncodeToString(id[:]))
	}
	own, other := botScratch(n.bot.Key.BotID), botScratch("another-bot")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	opened := fixtureReceive(t, n.f.p.sessions)
	if opened.q.ScratchDir != own {
		t.Fatalf("advertised scratch = %q, want %q", opened.q.ScratchDir, own)
	}
	info, err := os.Stat(opened.q.ScratchDir)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0700) {
		t.Fatalf("private scratch directory: %v %v", info, err)
	}
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		data []byte
		html bool
	}{
		{"report.html", []byte("<h1>Scratch delivery</h1>"), true},
		{"result.png", pngBytes.Bytes(), false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			for _, dir := range []string{own, other, t.TempDir()} {
				path := filepath.Join(dir, test.name)
				if err := os.WriteFile(path, test.data, 0600); err != nil {
					t.Fatal(err)
				}
				request := app.OutputRequest{Path: path, HTML: test.html}
				if test.html {
					request.Title = "Scratch delivery"
				}
				out, err := n.tools.PublishOutput(t.Context(), test.name+"-"+filepath.Base(dir), request)
				if dir != own {
					var refusal *pa.OutputSourceRefusal
					if pa.Code(err) != pa.ScopeDenied || !errors.As(err, &refusal) ||
						refusal.Field != "output_path" || refusal.Scratch != own {
						t.Errorf("outside source = %#v, %v", refusal, err)
					}
					continue
				}
				if err != nil {
					t.Errorf("Bot scratch source: %v", err)
					continue
				}
				got, err := n.f.h.o.Outputs.ReadAll(t.Context(), n.bot.Key, out)
				if err != nil || !bytes.Equal(got, test.data) {
					t.Fatalf("published bytes = %q, %v", got, err)
				}
			}
		})
	}
}

func TestPeerRequestPublishesPictureInItsThreadAndReferencesItInTheReply(t *testing.T) {
	ctx := t.Context()
	f := newHostFixture(t)
	f.o.Outputs = store.Outputs{Dir: t.TempDir()}
	f.o.Reader = f.st.ProjectAssistantReader()
	f.o.ReadViewByteLimit = cloudops.ReadPlaintextBytesLimit
	f.start(t)
	f.enable(t)
	requester, recipient := f.create(t, "requester"), f.create(t, "recipient")
	useBackgroundPeerWorker(t, f, recipient.Key)
	if _, err := f.send(t, requester, "Ask for a picture."); err != nil {
		t.Fatal(err)
	}
	sender := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	x, err := sender.q.Tools.(askingTools).MessageBot(ctx, pa.BotMessageRequest{
		TargetBotID: recipient.Key.BotID, Text: "Show the result.", IdempotencyKey: "picture",
	})
	if err != nil || x.RequestWorkerID == "" {
		t.Fatalf("exchange = %+v, %v", x, err)
	}
	sender.reply <- app.PromptResult{FinalText: "I asked for the picture."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, requester.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	tools := worker.q.Tools.(app.OutputTools)
	var picture bytes.Buffer
	if err = png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(worker.q.Directory, "result.png")
	if err = os.WriteFile(path, picture.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	q := app.OutputRequest{Path: path}
	out, err := tools.PublishOutput(ctx, "picture", q)
	if err != nil || out.ID == "" {
		t.Fatalf("peer picture was not published: %+v, %v", out, err)
	}
	if retry, err := tools.PublishOutput(ctx, "picture", q); err != nil || retry != out {
		t.Fatalf("retry = %+v, %v", retry, err)
	}
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err = os.WriteFile(outside, picture.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	disguised := filepath.Join(worker.q.Directory, "disguised.png")
	if err = os.WriteFile(disguised, []byte("<html>not a picture</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		label, field string
		q            app.OutputRequest
	}{
		{"html", "bot_request_output", app.OutputRequest{Path: disguised, HTML: true, Title: "Report"}},
		{"other-file", "bot_request_output", app.OutputRequest{Path: disguised, Name: "report.txt"}},
		{"disguised", "bot_request_picture_type", app.OutputRequest{Path: disguised}},
		{"outside", "output_path", app.OutputRequest{Path: outside}},
	} {
		if _, err := tools.PublishOutput(ctx, tc.label, tc.q); err == nil || !strings.HasSuffix(err.Error(), ": "+tc.field) {
			t.Errorf("%s = %v, want %s", tc.label, err, tc.field)
		}
	}
	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(worker.q.Directory, "link.png")
		if err := os.Symlink(outside, link); err != nil {
			t.Skip("symlink not available", err)
		}
		if _, err := tools.PublishOutput(ctx, "symlink", app.OutputRequest{Path: link}); pa.Code(err) != pa.ScopeDenied {
			t.Fatalf("peer turn followed a symlink: %v", err)
		}
	})
	worker.reply <- app.PromptResult{FinalText: "See result.png, output ID " + out.ID + ", in the request thread."}
	follow := fixtureReceive(t, f.p.sessions)
	inbound := fixtureReceive(t, f.p.sent)
	if !strings.Contains(inbound.Text, out.ID) {
		t.Fatalf("requester did not receive the reference: %q", inbound.Text)
	}
	follow.reply <- app.PromptResult{FinalText: "The picture is in the request thread."}

	key := x.Recipient().Key
	var published []pa.Message
	for _, m := range chatTexts(t, f, key) {
		if m.Output != nil {
			published = append(published, m)
		}
	}
	if len(published) != 1 {
		t.Fatalf("request-thread publications: %+v", published)
	}
	m := published[0]
	if m.Kind != pa.AssistantMessage || pa.CountsAsUnread(m, key) || m.TurnID != prompt.Turn.ID ||
		m.Fence != prompt.Turn.Fence || *m.Output != out {
		t.Fatalf("picture lost request ownership: %+v", m)
	}
	s, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	view, err := s.View(ctx, pa.ReadViewRequest{Key: key, ConversationID: m.Fence.ConversationID, Mode: pa.ReadViewSnapshot, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range view.View.Items {
		found = found || row.Message != nil && row.Message.ID == m.ID && row.Message.Output != nil && row.Message.Output.ID == out.ID
	}
	if !found {
		t.Fatal("the work thread snapshot did not render a row for the published picture")
	}
	read, err := s.Output(ctx, key, m.Fence.ConversationID, m.ID, out.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.o.Outputs.Chunk(ctx, key, read.Output, 0)
	if err != nil || !bytes.Equal(got, picture.Bytes()) {
		t.Fatalf("request picture bytes: %d, %v", len(got), err)
	}
	if _, err = s.Output(ctx, requester.Key, requester.ConversationID, m.ID, out.ID, ""); pa.Code(err) != pa.NotFound {
		t.Fatalf("the requester could resolve another chat's file by ID: %v", err)
	}
	denied := s.WithAuthority(func(_ context.Context, k pa.BotKey, _ bool) (app.Authority, error) {
		if k != recipient.Key {
			t.Fatalf("output read did not check the thread owner's authority: %v", k)
		}
		return app.Authority{}, failure(pa.Revoked, "reader")
	})
	if _, err = denied.Output(ctx, key, m.Fence.ConversationID, m.ID, out.ID, ""); pa.Code(err) != pa.Revoked {
		t.Fatalf("unauthorized reader reached the work thread picture: %v", err)
	}
	f.revoked.Store(true)
	if err = read.Check(ctx); err == nil {
		t.Fatal("an output read could publish after the thread owner's authority was revoked")
	}
}

func TestOutputStopCancelsCopyWithoutHoldingActorOrPublishingPartialCard(t *testing.T) {
	type copying struct{}
	started, release := make(chan struct{}), make(chan struct{})
	var paused atomic.Bool
	n := startNative(t, func(f *hostFixture) {
		f.o.Outputs = store.Outputs{Dir: t.TempDir()}
		source := f.o.Source
		f.o.Source = func(ctx context.Context, key pa.BotKey, write bool) (pa.SourceStatus, error) {
			if ctx.Value(copying{}) == true && !paused.Load() {
				// Pause only once the snapshot has created its own temporary file.
				// Authorization and the pre-effect journal must remain unblocked.
				copyStarted := false
				if err := filepath.WalkDir(f.o.Outputs.Dir, func(_ string, d os.DirEntry, err error) error {
					if err != nil {
						return err
					}
					copyStarted = copyStarted || !d.IsDir()
					return nil
				}); err != nil {
					return pa.SourceStatus{}, err
				}
				if copyStarted && paused.CompareAndSwap(false, true) {
					close(started)
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
			}
			return source(ctx, key, write)
		}
	})
	path := filepath.Join(n.f.repo, "large.bin")
	if err := os.WriteFile(path, bytes.Repeat([]byte{1}, pa.MaxOutputChunkBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := n.tools.PublishOutput(context.WithValue(context.Background(), copying{}, true), "copy", app.OutputRequest{Path: path})
		done <- err
	}()
	fixtureReceive(t, started)
	s, err := n.f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Stop(context.Background(), app.StopRequest{Command: pa.Command{Key: n.bot.Key, Operation: pa.StopOperation, IdempotencyKey: "stop-copy"}, Fence: n.prompt.Turn.Fence, TurnID: n.prompt.Turn.ID})
	close(release)
	if err != nil {
		t.Fatal("copy held the actor", err)
	}
	if err = fixtureReceive(t, done); err == nil {
		t.Fatal("stopped copy succeeded")
	}
	x, err := n.f.h.store.Export(context.Background(), n.bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range x.Messages {
		if m.Output != nil {
			t.Fatal("partial card published")
		}
	}
	var residue []string
	_ = filepath.WalkDir(n.f.o.Outputs.Dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			residue = append(residue, path)
		}
		return err
	})
	if len(residue) != 0 {
		t.Fatal("unpublished copy retained", residue)
	}
}

func TestOutputToolsRefuseRevokedSourceAndReconfiguredExecution(t *testing.T) {
	for _, mode := range []string{"source", "project", "generation"} {
		t.Run(mode, func(t *testing.T) {
			n := startNative(t, func(f *hostFixture) { f.o.Outputs = store.Outputs{Dir: t.TempDir()} })
			path := filepath.Join(n.f.repo, "file")
			if err := os.WriteFile(path, []byte("private fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "source":
				n.f.revoked.Store(true)
			case "project":
				n.f.projectChanged.Store(true)
			case "generation":
				replaceNativeTurn(t, n, true)
			}
			if _, err := n.tools.PublishOutput(context.Background(), "late", app.OutputRequest{Path: path}); err == nil {
				t.Fatal("revoked execution published")
			}
			x, err := n.f.h.store.Export(context.Background(), n.bot.Key)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range x.Messages {
				if m.Output != nil {
					t.Fatal("revoked card")
				}
			}
		})
	}
}
