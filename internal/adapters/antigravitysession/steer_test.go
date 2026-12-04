//go:build darwin || linux

package antigravitysession

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
)

func TestSoftSteerClaimsQueuedTextAndSkipsPictures(t *testing.T) {
	t.Setenv("CLW_IMAGE_PEER", "yes")
	h, row, dir := fixture(t)
	h.softSteer = &softSteerState{peer: func(_ context.Context, peerPID, ownerPID int) bool {
		return peerPID == ownerPID && ownerPID > 0
	}}
	if err := h.Send(context.Background(), row, "first"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return readFile(t, filepath.Join(dir, "prompts")) != "" })

	picPath := filepath.Join(t.TempDir(), "sample.png")
	// Minimal valid PNG header+bytes accepted by readPictures (signature checked only on MIME/size).
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R', 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde}
	if err := os.WriteFile(picPath, pngBytes, 0600); err != nil {
		t.Fatal(err)
	}

	if err := h.SendProtocol(context.Background(), row, "mid-steer-1", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SendProtocol(context.Background(), row, "mid-steer-2", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SendProtocolPictures(context.Background(), row, "with-pic", []string{picPath}, nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SendProtocol(context.Background(), row, "after-pic", nil); err != nil {
		t.Fatal(err)
	}

	c, err := h.lookup(row)
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	convID := c.row.ConversationID
	ownerPID := c.client.PID()
	c.mu.Unlock()

	// Wrong peer PID must not claim anything.
	if got, err := h.pullSoftSteer(context.Background(), antigravity.SteerHookRequest{
		ConversationID: convID, InvocationNum: 1, PeerPID: ownerPID + 99999,
	}); err != nil || len(got) != 0 {
		t.Fatalf("wrong peer claimed %v, err=%v", got, err)
	}

	// Valid peer claims consecutive text messages before the picture message.
	claimed, err := h.pullSoftSteer(context.Background(), antigravity.SteerHookRequest{
		ConversationID: convID, InvocationNum: 1, PeerPID: ownerPID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(claimed, ",") != "mid-steer-1,mid-steer-2" {
		t.Fatalf("claimed = %q, want mid-steer-1,mid-steer-2", strings.Join(claimed, ","))
	}

	// Transcript now includes the steered text turns immediately.
	if got := userTurns(t, h, row); strings.Join(got, ",") != "first,mid-steer-1,mid-steer-2" {
		t.Fatalf("user turns after steer = %q", strings.Join(got, ","))
	}

	// Second pull hits the picture message at the head of the queue and skips it
	// (preserving FIFO order for after-pic as well).
	second, err := h.pullSoftSteer(context.Background(), antigravity.SteerHookRequest{
		ConversationID: convID, InvocationNum: 2, PeerPID: ownerPID,
	})
	if err != nil || len(second) != 0 {
		t.Fatalf("picture-headed queue should not be claimed, got %v err=%v", second, err)
	}

	// Releasing the first turn drains the remaining picture + after-pic prompts normally.
	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return readFile(t, filepath.Join(dir, "prompts")) == "prompt\nprompt\nprompt\n" })
	idleHost(t, h, row)
	if got := userTurns(t, h, row); strings.Join(got, ",") != "first,mid-steer-1,mid-steer-2,with-pic,after-pic" {
		t.Fatalf("final user turns = %q", strings.Join(got, ","))
	}
}

func TestSoftSteerInitializesAddDirAndCleansUp(t *testing.T) {
	stateDir := t.TempDir()
	accountDir := t.TempDir()
	helper := filepath.Join(t.TempDir(), "clawdline")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	h, err := New(context.Background(), Options{
		Executable:  helper,
		AccountDir:  accountDir,
		StateDir:    stateDir,
		Args:        []string{"acp", "--app-data-dir", "antigravity-acp"},
		SteerHelper: helper,
	})
	if err != nil {
		t.Fatal(err)
	}
	if h.softSteer == nil || h.softSteer.server == nil || h.steerHookDirectory() == "" {
		t.Fatal("expected soft steer server and hook dir to be initialized")
	}
	hookDir := h.steerHookDirectory()
	args := h.processArgs(LaunchContext{})
	if len(args) < 2 || args[len(args)-2] != "--add-dir" || args[len(args)-1] != hookDir {
		t.Fatalf("processArgs = %v, want trailing --add-dir %s", args, hookDir)
	}
	hooksPath := filepath.Join(hookDir, ".agents", "hooks.json")
	raw, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatalf("hooks.json missing: %v", err)
	}
	if !bytes.Contains(raw, []byte("provider steer-hook --socket")) {
		t.Fatalf("unexpected hooks.json: %s", string(raw))
	}
	sockPath := h.softSteer.server.SocketPath()
	if err := h.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("socket still exists after Shutdown: %v", err)
	}
	if _, err := os.Stat(hooksPath); !os.IsNotExist(err) {
		t.Fatalf("hooks.json still exists after Shutdown: %v", err)
	}
}
