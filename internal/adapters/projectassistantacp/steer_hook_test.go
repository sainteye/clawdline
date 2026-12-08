//go:build darwin || linux

package projectassistantacp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestGeminiClientHookSoftSteerEndToEnd(t *testing.T) {
	hooksPath := filepath.Join(t.TempDir(), "config", "hooks.json")
	helper := filepath.Join(t.TempDir(), "clawdline")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var cl *Client
	srv, err := antigravity.ListenSteerHook(t.TempDir(), func(ctx context.Context, req antigravity.SteerHookRequest) ([]string, error) {
		return cl.handleHookSteer(ctx, req)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := antigravity.WriteSteerHooksFile(hooksPath, helper, srv.SocketPath()); err != nil {
		srv.Close()
		t.Fatal(err)
	}

	cl = &Client{
		agent:   pa.Gemini,
		session: clientSessionState{id: "gem-sess-1"},
		turn:    clientTurnState{id: "turn-1", promptID: "1"},
		steer: clientSteerState{
			server:    srv,
			hooksPath: hooksPath,
			peer: func(_ context.Context, peerPID, ownerPID int) bool {
				return peerPID == os.Getpid() && ownerPID == os.Getpid()
			},
		},
	}
	// Attach a fake process handle whose PID matches this test process.
	cl.p = &Process{}
	// Without a live exec.Cmd PID, test handleHookSteer with direct peer check via real PID.
	// Use our own PID by setting a stubbed Process via StartProcess? Simpler: check capabilities + direct RunSteerHook.
	cl.enableHookSteering()
	if !cl.UsesHookSteering() || !cl.SupportsSteering(false) || cl.SupportsSteering(true) {
		t.Fatalf("unexpected steering caps: hook=%t text=%t img=%t", cl.UsesHookSteering(), cl.SupportsSteering(false), cl.SupportsSteering(true))
	}

	// Verify native steering takes precedence when declared.
	nativeClient := &Client{agent: pa.Gemini, steer: clientSteerState{server: srv}}
	nativeClient.setInputCapabilities(AdapterBuild{Agent: pa.Gemini, Name: "Antigravity ACP Server", Version: "2.0.0"}, true, true)
	nativeClient.enableHookSteering()
	if nativeClient.UsesHookSteering() || !nativeClient.SupportsSteering(false) {
		t.Fatalf("native steering should take precedence over hook steering")
	}

	// Verify formatHookSteerText includes quote prefix when present.
	formatted, err := formatHookSteerText(app.PromptRequest{
		Text:  "use table driven tests",
		Quote: &app.PromptQuote{MessageID: "msg-9", Text: "earlier message"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(formatted, "Referenced message (msg-9):\nearlier message") || !strings.Contains(formatted, "use table driven tests") {
		t.Fatalf("unexpected formatted text: %q", formatted)
	}

	// Clean up verifies socket & hooks file removal.
	sockPath := srv.SocketPath()
	cl.closeSteerHook()
	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("socket still exists after closeSteerHook: %v", err)
	}
	if _, err := os.Stat(hooksPath); !os.IsNotExist(err) {
		t.Fatalf("hooks file still exists after closeSteerHook: %v", err)
	}

	// Verify RunSteerHook round-trips over a live server when wired to a real Process.
	dir := t.TempDir()
	sleepCmd := filepath.Join(dir, "sleep.sh")
	if err := os.WriteFile(sleepCmd, []byte("#!/bin/sh\nsleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	proc, err := StartProcess(context.Background(), ProcessOptions{
		Configuration: Configuration{Executable: sleepCmd},
		Directory:     dir,
		Limits:        testLimits(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = proc.Close(context.Background()) }()

	var live *Client
	srv2, err := antigravity.ListenSteerHook(t.TempDir(), func(ctx context.Context, req antigravity.SteerHookRequest) ([]string, error) {
		return live.handleHookSteer(ctx, req)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv2.Close()

	live = &Client{
		p:       proc,
		agent:   pa.Gemini,
		session: clientSessionState{id: "gem-live-1"},
		turn:    clientTurnState{id: "turn-live-1", promptID: "1"},
		steer: clientSteerState{
			server: srv2,
			peer: func(_ context.Context, peerPID, ownerPID int) bool {
				return peerPID == os.Getpid() && ownerPID == proc.PID()
			},
		},
	}
	live.enableHookSteering()
	live.SetSteerPuller(func(context.Context) ([]app.PromptRequest, error) {
		return []app.PromptRequest{{Text: "keep API compatible"}}, nil
	})

	var out bytes.Buffer
	antigravity.RunSteerHook(context.Background(), srv2.SocketPath(), strings.NewReader(`{"hookEventName":"PreInvocation","conversationId":"gem-live-1","rootConversationId":"gem-live-1","invocationNum":1}`), &out)
	var decoded struct {
		InjectSteps []struct {
			UserMessage string `json:"userMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal hook output %q: %v", out.String(), err)
	}
	if len(decoded.InjectSteps) != 1 || decoded.InjectSteps[0].UserMessage != "keep API compatible" {
		t.Fatalf("unexpected hook output: %+v", decoded)
	}
}

func TestHandleHookSteerSegmentClosedSemantics(t *testing.T) {
	dir := t.TempDir()
	sleepCmd := filepath.Join(dir, "sleep.sh")
	if err := os.WriteFile(sleepCmd, []byte("#!/bin/sh\nsleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	proc, err := StartProcess(context.Background(), ProcessOptions{
		Configuration: Configuration{Executable: sleepCmd},
		Directory:     dir,
		Limits:        testLimits(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = proc.Close(context.Background()) }()

	var pulled []app.PromptRequest
	var onPull func()
	cl := &Client{
		p:       proc,
		agent:   pa.Gemini,
		sink:    func(context.Context, app.ProtocolEvent) error { return nil },
		session: clientSessionState{id: "gem-seg-1"},
		turn:    clientTurnState{id: "turn-seg-1", promptID: "1"},
		caps:    clientCapabilities{steering: true, hookSteering: true},
		steer: clientSteerState{
			peer: func(_ context.Context, peerPID, ownerPID int) bool {
				return peerPID == os.Getpid() && ownerPID == proc.PID()
			},
			puller: func(context.Context) ([]app.PromptRequest, error) {
				if onPull != nil {
					onPull()
				}
				return pulled, nil
			},
		},
	}

	req := antigravity.SteerHookRequest{ConversationID: "gem-seg-1", PeerPID: os.Getpid()}
	pushChunk := func(text string) {
		t.Helper()
		params, _ := json.Marshal(map[string]any{
			"sessionId": "gem-seg-1",
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": text},
			},
		})
		if err := cl.handleSessionUpdate(params); err != nil {
			t.Fatalf("handleSessionUpdate(%q): %v", text, err)
		}
	}

	pushChunk("Part one.")

	// 1. Empty pull must NOT mark segmentClosed.
	pulled = nil
	out, err := cl.handleHookSteer(context.Background(), req)
	if err != nil || len(out) != 0 {
		t.Fatalf("empty pull returned out=%v err=%v", out, err)
	}
	if cl.turn.segmentClosed {
		t.Fatal("empty hook steer pull erroneously set segmentClosed=true")
	}

	// 2. Filtered-out pull (image-only) must also NOT mark segmentClosed.
	pulled = []app.PromptRequest{{Images: []app.PromptImage{{MediaType: "image/png", Data: []byte("png")}}}}
	out, err = cl.handleHookSteer(context.Background(), req)
	if err != nil || len(out) != 0 {
		t.Fatalf("image-only pull returned out=%v err=%v", out, err)
	}
	if cl.turn.segmentClosed {
		t.Fatal("filtered-out hook steer pull erroneously set segmentClosed=true")
	}

	// Next chunk appends directly without paragraph break.
	pushChunk(" Still part one.")
	if cl.turn.partial != "Part one. Still part one." {
		t.Fatalf("unexpected partial after empty pulls: %q", cl.turn.partial)
	}

	// 3. Non-empty steer pull marks segmentClosed=true and keeps it set for the next chunk.
	pulled = []app.PromptRequest{{Text: "switch direction"}}
	out, err = cl.handleHookSteer(context.Background(), req)
	if err != nil || len(out) != 1 || out[0] != "switch direction" {
		t.Fatalf("non-empty pull returned out=%v err=%v", out, err)
	}
	if !cl.turn.segmentClosed {
		t.Fatal("non-empty hook steer pull did not leave segmentClosed=true")
	}

	// Post-steer chunk must insert a paragraph break.
	pushChunk("Part two.")
	if cl.turn.partial != "Part one. Still part one.\n\nPart two." {
		t.Fatalf("post-steer chunk did not split segment: %q", cl.turn.partial)
	}
	if cl.turn.segmentClosed {
		t.Fatal("segmentClosed should clear after post-steer chunk consumed it")
	}

	// 4. If the active turn changes during pull, the new turn's segmentClosed must remain false.
	onPull = func() {
		cl.mu.Lock()
		cl.turn.id = "turn-seg-2"
		cl.turn.segmentClosed = false
		cl.mu.Unlock()
	}
	out, err = cl.handleHookSteer(context.Background(), req)
	if err != nil || len(out) != 1 {
		t.Fatalf("turn-change pull returned out=%v err=%v", out, err)
	}
	if cl.turn.segmentClosed {
		t.Fatal("stale hook steer pull mutated new turn's segmentClosed")
	}
}
