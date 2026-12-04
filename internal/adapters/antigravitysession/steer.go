package antigravitysession

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/adapters/antigravityprocess"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type softSteerState struct {
	server      *antigravity.SteerHookServer
	hookDir     string
	hookDirTemp bool
	peer        func(ctx context.Context, peerPID, ownerPID int) bool
}

func (h *Host) steerHookDirectory() string {
	if h.softSteer == nil {
		return ""
	}
	return h.softSteer.hookDir
}

func (h *Host) initSoftSteer() {
	if h.opts.SteerHelper == "" || h.assistant() != session.AssistantAntigravity || !antigravityprocess.PublicCLI(h.opts.Args) {
		return
	}
	srv, err := antigravity.ListenSteerHook(h.opts.StateDir, h.pullSoftSteer)
	if err != nil {
		return
	}
	var hookDir string
	var ownedDir bool
	if h.opts.StateDir != "" {
		hookDir = filepath.Join(h.opts.StateDir, "steer-hook")
		if err := os.MkdirAll(hookDir, 0700); err != nil {
			srv.Close()
			return
		}
	} else {
		dir, err := os.MkdirTemp("", "clw-session-hook-")
		if err != nil {
			srv.Close()
			return
		}
		hookDir, ownedDir = dir, true
	}
	hooksPath := filepath.Join(hookDir, ".agents", "hooks.json")
	if err := antigravity.WriteSteerHooksFile(hooksPath, h.opts.SteerHelper, srv.SocketPath()); err != nil {
		srv.Close()
		if ownedDir {
			_ = os.RemoveAll(hookDir)
		}
		return
	}
	h.softSteer = &softSteerState{server: srv, hookDir: hookDir, hookDirTemp: ownedDir}
}

func (h *Host) closeSoftSteer() {
	if h.softSteer == nil {
		return
	}
	st := h.softSteer
	h.softSteer = nil
	if st.server != nil {
		st.server.Close()
	}
	if st.hookDir != "" {
		if st.hookDirTemp {
			_ = os.RemoveAll(st.hookDir)
		} else {
			_ = os.Remove(filepath.Join(st.hookDir, ".agents", "hooks.json"))
		}
	}
}

func isSteerableSessionPrompt(text string, pictures []string) bool {
	if len(pictures) > 0 || strings.TrimSpace(text) == "" {
		return false
	}
	cmd := strings.TrimSpace(text)
	if configCommand(cmd) || cmd == "/usage" || cmd == "/quota" || strings.HasPrefix(cmd, "/usage ") || strings.HasPrefix(cmd, "/quota ") {
		return false
	}
	return true
}

func (h *Host) pullSoftSteer(ctx context.Context, req antigravity.SteerHookRequest) ([]string, error) {
	if h.closed || h.ctx.Err() != nil {
		return nil, nil
	}
	c := h.findByConversationID(req.ConversationID)
	if c == nil {
		return nil, nil
	}
	c.mu.Lock()
	if c.hidden || c.stopping || !c.busy || c.row.State != session.StateWorking || c.client == nil || c.storeErr != nil {
		c.mu.Unlock()
		return nil, nil
	}
	if c.permission != nil && c.permission.Active() {
		c.mu.Unlock()
		return nil, nil
	}
	if len(c.queued) == 0 {
		c.mu.Unlock()
		return nil, nil
	}
	ownerPID := c.client.PID()
	c.mu.Unlock()

	var verify func(context.Context, int, int) bool
	if h.softSteer != nil {
		verify = h.softSteer.peer
	}
	if verify == nil {
		verify = antigravity.PeerBelongsToProcess
	}
	if !verify(ctx, req.PeerPID, ownerPID) {
		return nil, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hidden || c.stopping || !c.busy || c.row.State != session.StateWorking || c.client == nil || c.client.PID() != ownerPID || c.storeErr != nil {
		return nil, nil
	}
	if c.permission != nil && c.permission.Active() || len(c.queued) == 0 {
		return nil, nil
	}
	pics := alignedPictures(c.queuedPictures, len(c.queued))
	take := 0
	for take < len(c.queued) && isSteerableSessionPrompt(c.queued[take], pics[take]) {
		take++
	}
	if take == 0 {
		// Head of queue carries images or a control command: preserve FIFO order
		// and leave it queued so images stay on the queue / Esc-interrupt path.
		return nil, nil
	}
	claimed := append([]string(nil), c.queued[:take]...)
	prevQueued, prevPics := c.queued, c.queuedPictures
	c.queued = append([]string(nil), c.queued[take:]...)
	if len(c.queued) == 0 {
		c.queued, c.queuedPictures = nil, nil
	} else {
		c.queuedPictures = append([][]string(nil), pics[take:]...)
	}
	if err := c.saveState(); err != nil {
		c.queued, c.queuedPictures = prevQueued, prevPics
		return nil, err
	}
	now := time.Now().Unix()
	for _, text := range claimed {
		c.append(contract.TranscriptEntry{Role: "user", Text: text, At: now})
	}
	// Start a fresh assistant bubble for the reply that follows the steered input.
	c.textOrdinal, c.textIndex, c.textRole = 0, -1, ""
	c.endMarked, c.replyEnded = false, false
	c.touchActivity()
	return claimed, nil
}

func (h *Host) findByConversationID(conversationID string) *conversation {
	if conversationID == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.rows {
		c.mu.Lock()
		match := !c.hidden && c.row.ConversationID == conversationID
		c.mu.Unlock()
		if match {
			return c
		}
	}
	return nil
}
