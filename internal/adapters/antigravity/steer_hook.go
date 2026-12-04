package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	steerHookBlockName    = "clawdline-steer"
	steerHookSocketMaxLen = 96
)

// SteerHookRequest identifies a live Antigravity PreInvocation callback after
// kernel peer verification. ConversationID comes from stdin; PeerPID comes
// strictly from the Unix domain socket's kernel credentials.
type SteerHookRequest struct {
	ConversationID string
	InvocationNum  int
	PeerPID        int
}

// SteerPullFunc claims any pending text-only soft-steer messages for the active
// turn. Returning no messages or an error leaves the hook a no-op ("{}").
type SteerPullFunc func(ctx context.Context, req SteerHookRequest) ([]string, error)

type steerWireRequest struct {
	Version        int    `json:"version"`
	ConversationID string `json:"conversationId"`
	InvocationNum  int    `json:"invocationNum"`
}

type steerWireReply struct {
	Version  int      `json:"version"`
	Messages []string `json:"messages,omitempty"`
}

// SteerHookServer serves Antigravity PreInvocation soft-steer hook callbacks
// over a private 0600 Unix domain socket owned by this process.
type SteerHookServer struct {
	pull        SteerPullFunc
	dir         string
	socketPath  string
	listener    *net.UnixListener
	socketInfo  os.FileInfo
	mu          sync.Mutex
	connections map[*net.UnixConn]struct{}
	closed      bool
	workers     sync.WaitGroup
	peer        func(context.Context, *net.UnixConn) (NativeUnixPeer, error)
}

// ListenSteerHook creates a private 0700 directory and binds a 0600 Unix socket
// for PreInvocation soft-steer callbacks. On platforms without Unix peer
// credentials it returns an unsupported error without touching disk.
func ListenSteerHook(baseDir string, pull SteerPullFunc) (*SteerHookServer, error) {
	if err := hookPlatform(); err != nil {
		return nil, err
	}
	if pull == nil {
		return nil, refuse("antigravity_hook_configuration_invalid")
	}
	parent := ""
	if baseDir != "" && filepath.IsAbs(baseDir) {
		if err := os.MkdirAll(baseDir, 0700); err == nil {
			if canonical, err := filepath.EvalSymlinks(baseDir); err == nil {
				// Reserve room for "/clw-steer-XXXXXXXXXX/s.sock" within the
				// 104-byte sun_path limit on macOS.
				if len(canonical)+30 <= steerHookSocketMaxLen {
					parent = canonical
				}
			}
		}
	}
	dir, err := os.MkdirTemp(parent, "clw-steer-")
	if err != nil {
		return nil, refuse("antigravity_hook_directory_invalid")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, refuse("antigravity_hook_directory_invalid")
	}
	if canonical, err := filepath.EvalSymlinks(dir); err == nil {
		dir = canonical
	}
	socketPath := filepath.Join(dir, "s.sock")
	if len(socketPath) > steerHookSocketMaxLen {
		_ = os.RemoveAll(dir)
		return nil, refuse("antigravity_hook_directory_invalid")
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, refuse("antigravity_hook_listen_failed")
	}
	l.SetUnlinkOnClose(false)
	if err := os.Chmod(socketPath, 0600); err != nil {
		_ = l.Close()
		_ = os.RemoveAll(dir)
		return nil, refuse("antigravity_hook_socket_invalid")
	}
	info, err := os.Lstat(socketPath)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 || !hookOwned(info) {
		_ = l.Close()
		_ = os.RemoveAll(dir)
		return nil, refuse("antigravity_hook_socket_invalid")
	}
	s := &SteerHookServer{
		pull:        pull,
		dir:         dir,
		socketPath:  socketPath,
		listener:    l,
		socketInfo:  info,
		connections: map[*net.UnixConn]struct{}{},
		peer: func(ctx context.Context, conn *net.UnixConn) (NativeUnixPeer, error) {
			return ReadNativeUnixPeer(ctx, conn)
		},
	}
	s.workers.Add(1)
	go s.acceptLoop()
	return s, nil
}

// SocketPath returns the bound Unix socket pathname.
func (s *SteerHookServer) SocketPath() string {
	if s == nil {
		return ""
	}
	return s.socketPath
}

// Close stops accepting new hook callbacks, waits for in-flight callbacks to
// finish, and removes the owned socket directory.
func (s *SteerHookServer) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	_ = s.listener.Close()
	for conn := range s.connections {
		_ = conn.Close()
	}
	s.mu.Unlock()
	s.workers.Wait()
	if info, err := os.Lstat(s.socketPath); err == nil && os.SameFile(s.socketInfo, info) {
		_ = os.Remove(s.socketPath)
	}
	_ = os.RemoveAll(s.dir)
}

func (s *SteerHookServer) acceptLoop() {
	defer s.workers.Done()
	for {
		conn, err := s.listener.AcceptUnix()
		if err != nil {
			return
		}
		deadline := time.Now().Add(MaxHookRequestTime)
		_ = conn.SetDeadline(deadline)
		s.mu.Lock()
		if s.closed || len(s.connections) >= MaxHookConnections {
			s.mu.Unlock()
			_ = writeHookFrame(conn, steerWireReply{Version: 1})
			_ = conn.Close()
			continue
		}
		s.connections[conn] = struct{}{}
		s.workers.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.workers.Done()
			defer func() {
				_ = conn.Close()
				s.mu.Lock()
				delete(s.connections, conn)
				s.mu.Unlock()
			}()
			ctx, cancel := context.WithDeadline(context.Background(), deadline)
			defer cancel()
			reply := s.handle(ctx, conn)
			_ = writeHookFrame(conn, reply)
		}()
	}
}

func (s *SteerHookServer) handle(ctx context.Context, conn *net.UnixConn) steerWireReply {
	peer, err := s.peer(ctx, conn)
	if err != nil || !peer.UIDKnown || peer.UID != uint32(os.Geteuid()) || peer.PID <= 0 {
		return steerWireReply{Version: 1}
	}
	data, err := readHookFrame(conn)
	if err != nil {
		return steerWireReply{Version: 1}
	}
	var req steerWireRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || req.Version != 1 || strings.TrimSpace(req.ConversationID) == "" || req.InvocationNum < 0 {
		return steerWireReply{Version: 1}
	}
	msgs, err := s.pull(ctx, SteerHookRequest{
		ConversationID: req.ConversationID,
		InvocationNum:  req.InvocationNum,
		PeerPID:        peer.PID,
	})
	if err != nil || len(msgs) == 0 {
		return steerWireReply{Version: 1}
	}
	return steerWireReply{Version: 1, Messages: msgs}
}

// PeerBelongsToProcess checks whether peerPID is ownerPID or descends from it
// within MaxAncestry steps using the local kernel process reader.
func PeerBelongsToProcess(ctx context.Context, peerPID, ownerPID int) bool {
	if peerPID <= 0 || ownerPID <= 0 {
		return false
	}
	if peerPID == ownerPID {
		return true
	}
	reader := NewNativeProcessReader(nil)
	seen := map[int]bool{}
	pid := peerPID
	for step := 0; step < MaxAncestry && pid > 0; step++ {
		if seen[pid] {
			return false
		}
		seen[pid] = true
		p, err := reader.ReadAntigravityProcess(ctx, pid)
		if err != nil || p.PID != pid {
			return false
		}
		if p.ParentPID == ownerPID {
			return true
		}
		if p.ParentPID <= 1 || p.ParentPID == pid {
			return false
		}
		pid = p.ParentPID
	}
	return false
}

// WriteSteerHooksFile writes or updates the "clawdline-steer" PreInvocation
// hook block in an isolated hooks.json path while preserving unrelated blocks.
func WriteSteerHooksFile(path, helper, socketPath string) error {
	if !filepath.IsAbs(path) || !filepath.IsAbs(helper) || !filepath.IsAbs(socketPath) ||
		strings.ContainsAny(helper, "\x00\r\n") || strings.ContainsAny(socketPath, "\x00\r\n") {
		return refuse("antigravity_hook_configuration_invalid")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return refuse("antigravity_hook_directory_invalid")
	}
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return refuse("antigravity_config_unreadable")
	}
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return refuse("antigravity_config_symlink")
	}
	root := map[string]json.RawMessage{}
	if err == nil {
		data, exists, readErr := readHookConfig(path)
		if readErr != nil {
			return readErr
		}
		if exists && len(bytes.TrimSpace(data)) > 0 {
			root, err = rawObject(data)
			if err != nil {
				return err
			}
		}
	}
	cmd := shellWord(helper) + " provider steer-hook --socket " + shellWord(socketPath)
	block, err := json.Marshal(map[string]any{
		"PreInvocation": []any{
			map[string]any{
				"type":    "command",
				"command": cmd,
				"timeout": MaxHookTimeoutSeconds,
			},
		},
	})
	if err != nil {
		return refuse("antigravity_hook_configuration_invalid")
	}
	root[steerHookBlockName] = block
	out := writeRawObject(root)
	tmp, err := os.CreateTemp(dir, "hooks-*.json")
	if err != nil {
		return refuse("antigravity_config_unreadable")
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return refuse("antigravity_config_unreadable")
	}
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		return refuse("antigravity_config_unreadable")
	}
	if err := tmp.Close(); err != nil {
		return refuse("antigravity_config_unreadable")
	}
	if err := os.Rename(tmpName, path); err != nil {
		return refuse("antigravity_config_unreadable")
	}
	return nil
}

// RunSteerHook executes the Antigravity PreInvocation hook helper. It is
// strictly fail-open: any transport, timeout or malformed input writes "{}\n"
// so it never blocks or breaks a running Antigravity turn.
func RunSteerHook(ctx context.Context, socketPath string, stdin io.Reader, stdout io.Writer) {
	noop := func() {
		_, _ = io.WriteString(stdout, "{}\n")
	}
	if hookPlatform() != nil || !filepath.IsAbs(socketPath) || stdin == nil || stdout == nil {
		noop()
		return
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, MaxHookPayloadBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > MaxHookPayloadBytes {
		noop()
		return
	}
	var payload struct {
		HookEventName      string `json:"hookEventName"`
		ConversationID     string `json:"conversationId"`
		RootConversationID string `json:"rootConversationId"`
		InvocationNum      int    `json:"invocationNum"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		noop()
		return
	}
	// Only inject into the root conversation's PreInvocation boundary.
	// Subagents report a different conversationId than rootConversationId.
	if payload.HookEventName != "PreInvocation" || strings.TrimSpace(payload.ConversationID) == "" || payload.InvocationNum < 0 {
		noop()
		return
	}
	if payload.RootConversationID != "" && payload.RootConversationID != payload.ConversationID {
		noop()
		return
	}
	info, err := os.Lstat(socketPath)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 || !hookOwned(info) {
		noop()
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, MaxHookRequestTime)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(callCtx, "unix", socketPath)
	if err != nil {
		noop()
		return
	}
	defer conn.Close()
	if deadline, ok := callCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if err := writeHookFrame(conn, steerWireRequest{
		Version:        1,
		ConversationID: payload.ConversationID,
		InvocationNum:  payload.InvocationNum,
	}); err != nil {
		noop()
		return
	}
	replyBytes, err := readHookFrame(conn)
	if err != nil {
		noop()
		return
	}
	var reply steerWireReply
	if json.Unmarshal(replyBytes, &reply) != nil || reply.Version != 1 || len(reply.Messages) == 0 {
		noop()
		return
	}
	type userStep struct {
		UserMessage string `json:"userMessage"`
	}
	steps := make([]userStep, 0, len(reply.Messages))
	for _, m := range reply.Messages {
		if m != "" {
			steps = append(steps, userStep{UserMessage: m})
		}
	}
	if len(steps) == 0 {
		noop()
		return
	}
	out, err := json.Marshal(struct {
		InjectSteps []userStep `json:"injectSteps"`
	}{InjectSteps: steps})
	if err != nil {
		noop()
		return
	}
	_, _ = stdout.Write(append(out, '\n'))
}
