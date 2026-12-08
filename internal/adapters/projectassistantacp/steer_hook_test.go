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
