package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// ownedMCPServer implements MCP Streamable HTTP
// (2025-06-18). It exposes only host-bound functions, never a daemon credential,
// arbitrary actor or human approval operation. Source server commands use
// the Host's separate exact review and process owner, not an Agent terminal.
// One listener belongs to one already bounded runtime process slot. Accepted
// HTTP tool connections draw from the client's bounded slot pool (sized by
// RPCPending); native ACP RPC response correlation does not consume these slots.
type ownedMCPServer struct {
	stdio       []*ConnectorStdio
	extensions  []app.NativeConnector
	cleaner     *connectorCleaner
	ctx         context.Context
	cancel      context.CancelFunc
	server      *http.Server
	listener    net.Listener
	token       string
	botID       string
	tools       app.NativeTools
	limits      Limits
	onRefusal   func(botID, tool, code, field string)
	slots       chan struct{}
	done        chan struct{}
	mu          sync.Mutex
	closing     bool
	initialized bool
	ready       bool
	protocol    string
	effects     sync.WaitGroup
	// conns counts accepted connections until each returns its RPC slot, so
	// a verified close also means every slot it held is free again.
	conns        sync.WaitGroup
	shutdownOnce sync.Once
	httpDrained  chan struct{}
}

type connectorCleanupItem struct {
	connector   app.NativeConnector
	stdio       *ConnectorStdio
	stdioDone   bool
	credDone    bool
	quarantine  bool
	ownerToDrop string
}

// connectorCleaner tracks per-connector stdio and credential cleanup so partial
// startup failures and later Revoke retries only re-attempt unconfirmed items
// under a fresh bounded CleanupTimeout.
type connectorCleaner struct {
	mu      sync.Mutex
	done    atomic.Bool
	timeout time.Duration
	items   []connectorCleanupItem
}

func newConnectorCleaner(connectors []app.NativeConnector, timeout time.Duration) *connectorCleaner {
	items := make([]connectorCleanupItem, len(connectors))
	allDone := true
	for i, c := range connectors {
		credDone := c.ReleaseCredential == nil && c.Quarantine == nil
		items[i] = connectorCleanupItem{
			connector: c,
			stdioDone: true,
			credDone:  credDone,
		}
		if !credDone {
			allDone = false
		}
	}
	cleaner := &connectorCleaner{timeout: timeout, items: items}
	if allDone {
		cleaner.done.Store(true)
	}
	return cleaner
}

func (c *connectorCleaner) attachStdio(index int, child *ConnectorStdio) {
	c.mu.Lock()
	c.items[index].stdio = child
	c.items[index].stdioDone = false
	c.done.Store(false)
	c.mu.Unlock()
}

func (c *connectorCleaner) markQuarantine(index int) {
	c.mu.Lock()
	c.items[index].quarantine = true
	if c.items[index].connector.Quarantine != nil {
		c.items[index].credDone = false
		c.done.Store(false)
	}
	c.mu.Unlock()
}

func (c *connectorCleaner) setOwnerToDrop(index int, dir string) {
	if dir == "" {
		return
	}
	c.mu.Lock()
	c.items[index].ownerToDrop = dir
	c.items[index].credDone = false
	c.done.Store(false)
	c.mu.Unlock()
}

func cleanupContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(parent, timeout)
	}
	return parent, func() {}
}

func (c *connectorCleaner) revoke(ctx context.Context) error {
	if c.done.Load() {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done.Load() {
		return nil
	}
	cleanupCtx, cancel := cleanupContext(ctx, c.timeout)
	defer cancel()
	err := c.cleanupLocked(cleanupCtx)
	if err == nil {
		c.done.Store(true)
	}
	return err
}

func (c *connectorCleaner) cleanupLocked(ctx context.Context) error {
	var result error
	for i := range c.items {
		item := &c.items[i]
		if item.stdio != nil && !item.stdioDone {
			if err := item.stdio.Close(ctx); err != nil {
				result = errors.Join(result, err)
				continue
			}
			item.stdioDone = true
		}
		if item.credDone {
			continue
		}
		if item.quarantine {
			if item.connector.Quarantine != nil {
				if err := item.connector.Quarantine(ctx); err != nil {
					result = errors.Join(result, err)
					continue
				}
			}
			item.credDone = true
			continue
		}
		if item.connector.ReleaseCredential != nil {
			if err := item.connector.ReleaseCredential(ctx); err != nil {
				result = errors.Join(result, err)
				continue
			}
		}
		if item.ownerToDrop != "" {
			if os.RemoveAll(item.ownerToDrop) != nil {
				result = errors.Join(result, refusal(pa.ExecutionEffectUnknown, "connector_reservation_cleanup"))
				continue
			}
			item.ownerToDrop = ""
		}
		item.credDone = true
	}
	return result
}

type mcpConnContext struct{}

var _ http.Handler = (*ownedMCPServer)(nil)

// Open starts an owned loopback MCP Streamable HTTP server bound to q's fence
// and native tools, launching any configured stdio extension connectors.
func Open(parent context.Context, q app.OpenRequest, host Host) (Owned, error) {
	cleaner := newConnectorCleaner(q.Extensions.Connectors, host.Limits.CleanupTimeout)
	abortOpen := func(cause error) (Owned, error) {
		if cleanupErr := cleaner.revoke(context.Background()); cleanupErr != nil {
			return Owned{Revoke: cleaner.revoke}, errors.Join(cause, cleanupErr)
		}
		return Owned{}, cause
	}
	if q.Tools == nil || parent.Err() != nil {
		return abortOpen(refusal(pa.Revoked, "native_tools"))
	}
	// Existing host IDs are random SHA-256 capabilities. A new random digest
	// makes this bearer independent of those signing/daemon credentials.
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return abortOpen(refusal(pa.ExecutionEffectUnknown, "mcp_random"))
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return abortOpen(refusal(pa.Offline, "mcp_listener"))
	}
	ctx, cancel := context.WithCancel(parent)
	s := &ownedMCPServer{
		ctx: ctx, cancel: cancel, listener: listener, cleaner: cleaner,
		token: hex.EncodeToString(secret[:]), botID: q.Bot.Key.BotID,
		tools: q.Tools, extensions: q.Extensions.Connectors,
		limits: host.Limits, onRefusal: host.OnToolRefusal, slots: host.Slots,
		done: make(chan struct{}), httpDrained: make(chan struct{}),
	}
	s.stdio = make([]*ConnectorStdio, len(q.Extensions.Connectors))
	for index, connector := range q.Extensions.Connectors {
		if connector.Executable == "" {
			continue
		}
		child, outcome, e := startConnector(ctx, q, connector, host)
		if child != nil {
			s.stdio[index] = child
			cleaner.attachStdio(index, child)
		}
		if e != nil {
			cancel()
			_ = listener.Close()
			if outcome.uncertain {
				cleaner.markQuarantine(index)
			} else if outcome.ownerDir != "" {
				cleaner.setOwnerToDrop(index, outcome.ownerDir)
			}
			return abortOpen(e)
		}
	}
	s.server = &http.Server{
		Handler: s, ReadHeaderTimeout: host.Limits.WriteTimeout, ReadTimeout: host.Limits.RPCTimeout,
		WriteTimeout: host.Limits.RPCTimeout, IdleTimeout: host.Limits.WriteTimeout, MaxHeaderBytes: host.Limits.FrameBytes,
		BaseContext: func(net.Listener) context.Context { return ctx },
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			return context.WithValue(ctx, mcpConnContext{}, conn.(*mcpConn))
		},
		// Native request bodies, bearer values and panic diagnostics cannot
		// escape into the shared daemon log.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	s.server.SetKeepAlivesEnabled(false)
	go func() { defer close(s.done); _ = s.server.Serve(&mcpListener{Listener: listener, owner: s}) }()
	return Owned{
		Fence: q.Binding.Fence, URL: "http://" + listener.Addr().String() + "/mcp",
		BearerToken: s.token, Revoke: s.close, Extensions: q.Extensions.Connectors,
	}, nil
}

// No handler may acquire a new effect owner after close seals admission.
// A callback that ignores cancellation retains its existing process/RPC slot;
// close reports unknown instead of detaching it or allowing replacement work.
// HTTP shutdown and sealing new requests are one-shot; connector stdio and
// credential cleanups run under a fresh CleanupTimeout after active HTTP
// effects and connections drain, and later Revoke calls retry only still
// unconfirmed items.
func (s *ownedMCPServer) close(ctx context.Context) error {
	s.shutdownOnce.Do(func() {
		s.mu.Lock()
		s.closing = true
		s.cancel()
		s.mu.Unlock()
		_ = s.server.Close()
		go func() {
			<-s.done
			s.effects.Wait()
			s.conns.Wait()
			close(s.httpDrained)
		}()
	})
	if !waitOwnedDone(ctx, s.httpDrained) {
		return refusal(pa.ExecutionEffectUnknown, "mcp_cleanup")
	}
	return s.cleaner.revoke(ctx)
}

type mcpListener struct {
	net.Listener
	owner *ownedMCPServer
}

func (l *mcpListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.owner.slots <- struct{}{}:
			l.owner.mu.Lock()
			if l.owner.closing {
				l.owner.mu.Unlock()
				<-l.owner.slots
				_ = conn.Close()
				continue
			}
			l.owner.conns.Add(1)
			l.owner.mu.Unlock()
			return &mcpConn{Conn: conn, slots: l.owner.slots, done: l.owner.conns.Done}, nil
		default:
			// Read a bounded HTTP header before sending a response. An early
			// unsolicited 503 can race the client's first request write.
			// There is one synchronous refusal reader, no handler or effect.
			_ = conn.SetDeadline(time.Now().Add(l.owner.limits.WriteTimeout))
			reader := bufio.NewReader(io.LimitReader(conn, int64(l.owner.limits.FrameBytes)))
			if _, err := http.ReadRequest(reader); err == nil {
				body := `{"code":"pa_capacity_full","field":"pending_rpc"}`
				_, _ = fmt.Fprintf(conn, "HTTP/1.1 503 Service Unavailable\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
			}
			_ = conn.Close()
		}
	}
}

type mcpConn struct {
	net.Conn
	slots                    chan struct{}
	done                     func()
	mu                       sync.Mutex
	closed, active, released bool
}

func (c *mcpConn) begin() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.active = true
	return true
}

func (c *mcpConn) finish() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active = false
	c.release()
}

func (c *mcpConn) release() {
	if c.closed && !c.active && !c.released {
		c.released = true
		<-c.slots
		c.done()
	}
}

func (c *mcpConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.release()
	c.mu.Unlock()
	return c.Conn.Close()
}

func (s *ownedMCPServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	conn, ok := r.Context().Value(mcpConnContext{}).(*mcpConn)
	if !ok || !conn.begin() {
		http.Error(w, string(pa.Revoked), http.StatusForbidden)
		return
	}
	defer conn.finish()
	s.mu.Lock()
	if s.closing || s.ctx.Err() != nil {
		s.mu.Unlock()
		http.Error(w, string(pa.Revoked), http.StatusForbidden)
		return
	}
	s.effects.Add(1)
	s.mu.Unlock()
	defer s.effects.Done()
	if r.Host != s.listener.Addr().String() || r.Header.Get("Origin") != "" || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.token)) != 1 {
		http.Error(w, string(pa.ScopeDenied), http.StatusForbidden)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/mcp/extensions/") {
		s.extension(w, r)
		return
	}
	f, ok := s.decodeHTTPFrame(w, r)
	if !ok {
		return
	}
	if len(f.ID) == 0 {
		s.handleMCPNotification(w, f)
		return
	}
	if !validMCPFrameID(f.ID) {
		http.Error(w, string(pa.Invalid), http.StatusBadRequest)
		return
	}
	timeout, stream := s.callBudget(w, f)
	if stream {
		// A JSON response would send its first byte after the human answers.
		// Claude's HTTP MCP client has a shorter first-byte budget than that.
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := io.WriteString(w, ": waiting for the tool result\n\n"); err != nil {
			return
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	s.writeMCPResult(ctx, w, f, stream)
}

func (s *ownedMCPServer) decodeHTTPFrame(w http.ResponseWriter, r *http.Request) (frame, bool) {
	if r.URL.Path != "/mcp" || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return frame{}, false
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return frame{}, false
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		http.Error(w, string(pa.Invalid), http.StatusUnsupportedMediaType)
		return frame{}, false
	}
	if !mcpAccepts(r.Header.Get("Accept"), "application/json") || !mcpAccepts(r.Header.Get("Accept"), "text/event-stream") {
		http.Error(w, string(pa.Unsupported), http.StatusNotAcceptable)
		return frame{}, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(s.limits.FrameBytes)))
	if err != nil {
		http.Error(w, string(pa.CapacityFull), http.StatusRequestEntityTooLarge)
		return frame{}, false
	}
	// Reuse the existing duplicate-key/Unicode/depth/safe-integer boundary.
	// This MCP profile accepts integer/string request IDs, not fractional IDs.
	if _, err = domaincloud.Parse(body); err != nil {
		http.Error(w, string(pa.Invalid), http.StatusBadRequest)
		return frame{}, false
	}
	var f frame
	if err = mcpDecode(body, &f); err != nil || f.JSONRPC != "2.0" || f.Method == "" || len(f.Result) != 0 || f.Error != nil {
		http.Error(w, string(pa.Invalid), http.StatusBadRequest)
		return frame{}, false
	}
	if f.Method != "initialize" {
		s.mu.Lock()
		version := s.protocol
		initialized := s.initialized
		s.mu.Unlock()
		provided := r.Header.Get("MCP-Protocol-Version")
		if provided == "" {
			provided = "2025-03-26"
		}
		if !initialized {
			http.Error(w, string(pa.Invalid), http.StatusBadRequest)
			return frame{}, false
		}
		if provided != version || len(r.Header.Values("MCP-Protocol-Version")) > 1 {
			http.Error(w, string(pa.Unsupported), http.StatusBadRequest)
			return frame{}, false
		}
	}
	return f, true
}

func (s *ownedMCPServer) handleMCPNotification(w http.ResponseWriter, f frame) {
	if f.Method != "notifications/initialized" {
		// A client notification this server does not act on, such as
		// Antigravity's notifications/roots/list_changed, is accepted and
		// ignored as MCP requires. Answering 400 made Antigravity close
		// the connection, so a Gemini Bot lost every Clawdline tool.
		if !strings.HasPrefix(f.Method, "notifications/") {
			http.Error(w, string(pa.Unsupported), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	s.mu.Lock()
	s.ready = s.initialized
	ready := s.ready
	s.mu.Unlock()
	if !ready {
		http.Error(w, string(pa.Invalid), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func validMCPFrameID(rawID json.RawMessage) bool {
	var id any
	if json.Unmarshal(rawID, &id) != nil || id == nil {
		return false
	}
	switch id.(type) {
	case string, float64:
		return true
	default:
		return false
	}
}

func (s *ownedMCPServer) callBudget(w http.ResponseWriter, f frame) (time.Duration, bool) {
	timeout := s.limits.RPCTimeout
	stream := false
	if f.Method == "tools/call" {
		var tool struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(f.Params, &tool) == nil && tool.Name == "start_dev_server" {
			// Source cards remain answerable until this actual native execution ends.
			// The parent deadline is already supplied by the Host, not by arguments.
			if deadline, ok := s.ctx.Deadline(); ok {
				timeout = time.Until(deadline) + s.limits.WriteTimeout
				_ = http.NewResponseController(w).SetWriteDeadline(deadline.Add(s.limits.WriteTimeout))
			}
		}
		if tool.Name == "create_bot" || tool.Name == "update_bot" {
			stream = true
			// These calls wait for an explicit human decision for up to the
			// upstream 270 seconds; the ordinary RPC deadline is shorter.
			timeout = time.Duration(capacity.MaximumBotManagerApprovalSeconds)*time.Second + s.limits.WriteTimeout
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout))
		}
	}
	return timeout, stream
}

func (s *ownedMCPServer) writeMCPResult(ctx context.Context, w http.ResponseWriter, f frame, stream bool) {
	result, err := s.request(ctx, f)
	fenced, hasFence := result.(serverMCPReply)
	if hasFence {
		result = fenced.value
	}
	var reply frame
	reply.JSONRPC, reply.ID = "2.0", f.ID
	if err != nil {
		reply.Error = &rpcError{Code: -32602, Message: string(pa.Code(err))}
	} else {
		reply.Result = raw(result)
	}
	encoded, encodeErr := json.Marshal(reply)
	if encodeErr != nil || len(encoded) > s.limits.FrameBytes {
		reply.Result = nil
		reply.Error = &rpcError{Code: -32603, Message: string(pa.OutcomeUnknown)}
		encoded, _ = json.Marshal(reply)
	}
	if stream {
		_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", encoded)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if hasFence {
		s.writeServerReply(ctx, w, f, encoded, fenced)
		return
	}
	_, _ = w.Write(encoded)
}

func mcpAccepts(header, want string) bool {
	for _, item := range strings.Split(header, ",") {
		kind, params, err := mime.ParseMediaType(strings.TrimSpace(item))
		if err == nil && kind == want && params["q"] != "0" {
			return true
		}
	}
	return false
}

func mcpDecode(body []byte, value any) error {
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	return d.Decode(value)
}

// mcpEmpty lets a tool without arguments be called with none at all.
func mcpEmpty(arguments json.RawMessage) json.RawMessage {
	if len(strings.TrimSpace(string(arguments))) == 0 || string(arguments) == "null" {
		return json.RawMessage("{}")
	}
	return arguments
}

func (s *ownedMCPServer) request(ctx context.Context, f frame) (any, error) {
	if f.Method == "initialize" {
		var q struct {
			ProtocolVersion string          `json:"protocolVersion"`
			Capabilities    json.RawMessage `json:"capabilities"`
			ClientInfo      json.RawMessage `json:"clientInfo"`
			Meta            json.RawMessage `json:"_meta"`
		}
		if mcpDecode(f.Params, &q) != nil || q.ProtocolVersion == "" {
			return nil, refusal(pa.Invalid, "mcp_initialize")
		}
		version := q.ProtocolVersion
		if version != "2025-03-26" && version != "2025-06-18" && version != "2025-11-25" {
			version = "2025-06-18"
		}
		s.mu.Lock()
		if s.initialized {
			s.mu.Unlock()
			return nil, refusal(pa.Invalid, "mcp_initialized")
		}
		s.initialized, s.protocol = true, version
		s.mu.Unlock()
		return map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "clawdline", "version": pa.ContractVersion}}, nil
	}
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if !ready {
		return nil, refusal(pa.Invalid, "mcp_not_initialized")
	}
	switch f.Method {
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.listMCPTools(ctx)}, nil
	case "tools/call":
		return s.handleToolsCall(ctx, f.Params)
	default:
		return nil, refusal(pa.Unsupported, "mcp_method")
	}
}

func mcpToolResult(value any, failed bool) any {
	text, err := json.Marshal(value)
	if err != nil {
		text, failed = []byte(`{"code":"pa_outcome_unknown"}`), true
	}
	return map[string]any{"isError": failed, "content": []any{map[string]string{"type": "text", "text": string(text)}}}
}

func (s *ownedMCPServer) notifyToolRefusal(tool, code, field string) {
	if s.onRefusal != nil {
		s.onRefusal(s.botID, tool, code, field)
	}
}

func sanitizeMCPToolName(tool, field string) string {
	if field == "mcp_tool" {
		return "(unknown_tool)"
	}
	if _, known := mcpToolIndex[tool]; !known && !hostBound(tool) {
		return "(unknown_tool)"
	}
	return tool
}

// logToolRefusal writes one daemon log line for every refused Bot tool call,
// so a permission rule that stops a Bot can be checked afterwards instead of
// being visible only inside that Bot's conversation.
func (s *ownedMCPServer) logToolRefusal(tool string, err error) {
	field := ""
	var failure *pa.Failure
	if errors.As(err, &failure) {
		field = failure.Field
	}
	code := pa.Code(err)
	recordedTool := sanitizeMCPToolName(tool, field)
	log.Printf("refusal: bot tool %s %s field=%s", recordedTool, code, field)
	s.notifyToolRefusal(recordedTool, string(code), field)
}
