package cuadriver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"time"
)

const summaryTextBytes = 400

var errEndpointNotReady = errors.New("driver endpoint is not ready")

// ErrNotDelivered marks an error that is proven to have happened before the
// request was written to the driver: the caller may treat the action as not
// performed. Any error without it leaves delivery unknown once a write began.
var ErrNotDelivered = errors.New("computer_driver_request_not_delivered")

func notDelivered(err error) error {
	if err == nil || errors.Is(err, ErrNotDelivered) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrNotDelivered, err)
}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations ToolAnnotations `json:"annotations"`
}

type ToolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

type ToolResult struct {
	Content []json.RawMessage `json:"content"`
	IsError bool              `json:"isError,omitempty"`
	// Structured is the driver's structuredContent, kept whole whenever it is
	// a non-empty JSON value. Listings and window states (snapshot_id,
	// elements) arrive here; Content carries the text a person reads.
	Structured json.RawMessage `json:"structuredContent,omitempty"`
}

type listedTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	ReadOnly    bool            `json:"read_only"`
	Destructive bool            `json:"destructive"`
	Idempotent  bool            `json:"idempotent"`
	OpenWorld   bool            `json:"open_world"`
}

type driverRequest struct {
	Method     string          `json:"method"`
	Name       string          `json:"name,omitempty"`
	Args       json.RawMessage `json:"args,omitempty"`
	SessionID  string          `json:"session_id,omitempty"`
	ClientKind string          `json:"client_kind"`
}

type driverReply struct {
	OK       *bool           `json:"ok"`
	Result   json.RawMessage `json:"result"`
	Error    string          `json:"error"`
	ExitCode int             `json:"exit_code"`
}

type Refusal struct {
	Message  string
	ExitCode int
}

func (r *Refusal) Error() string { return ErrDriverRefused.Error() + ": " + r.Message }
func (r *Refusal) Unwrap() error { return ErrDriverRefused }

// Catalog returns the static allowlist and schema fallback for offline displays.
func Catalog() []Tool {
	var tools []Tool
	if err := json.Unmarshal(toolCatalogJSON, &tools); err != nil {
		panic(fmt.Errorf("embedded cua-driver tool catalog: %w", err))
	}
	return tools
}

var offeredTools = func() map[string]bool {
	tools := Catalog()
	names := make(map[string]bool, len(tools))
	for _, tool := range tools {
		names[tool.Name] = true
	}
	return names
}()

// ListTools queries the live driver and keeps only names in the embedded
// catalog. Catalog is available separately when the platform is offline.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	raw, err := c.request(ctx, driverRequest{Method: "list"})
	if err != nil {
		return nil, err
	}
	var result struct {
		Tools []listedTool `json:"tools"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Tools == nil {
		return nil, fmt.Errorf("%w: expected a tool list", ErrDriverProtocol)
	}
	tools := make([]Tool, 0, len(offeredTools))
	seen := make(map[string]bool, len(offeredTools))
	for _, tool := range result.Tools {
		if !offeredTools[tool.Name] || seen[tool.Name] {
			continue
		}
		seen[tool.Name] = true
		tools = append(tools, Tool{tool.Name, tool.Description, tool.InputSchema, ToolAnnotations{
			ReadOnlyHint: tool.ReadOnly, DestructiveHint: tool.Destructive,
			IdempotentHint: tool.Idempotent, OpenWorldHint: tool.OpenWorld,
		}})
	}
	return tools, nil
}

// Call sends one allowlisted request after the caller's policy check. A
// timeout after sending leaves the outcome unknown. The adapter never replays it.
func (c *Client) Call(ctx context.Context, sessionID, name string, args json.RawMessage) (ToolResult, error) {
	if !offeredTools[name] {
		return ToolResult{}, notDelivered(ErrToolNotOffered)
	}
	if sessionID == "" {
		return ToolResult{}, notDelivered(fmt.Errorf("%w: session_id is required", ErrDriverProtocol))
	}
	if len(args) > MaxResponseBytes || len(sessionID) > MaxResponseBytes {
		return ToolResult{}, notDelivered(fmt.Errorf("%w: request exceeds 4 MiB", ErrDriverProtocol))
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	args = bytes.TrimSpace(args)
	if len(args) == 0 || args[0] != '{' || !json.Valid(args) {
		return ToolResult{}, notDelivered(fmt.Errorf("%w: expected tool arguments to be a JSON object", ErrDriverProtocol))
	}
	raw, err := c.request(ctx, driverRequest{Method: "call", Name: name, Args: args, SessionID: sessionID})
	if err != nil {
		return ToolResult{}, err
	}
	return shapeResult(raw)
}

func shapeResult(raw json.RawMessage) (ToolResult, error) {
	var result ToolResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return ToolResult{}, fmt.Errorf("%w: expected an MCP tool result", ErrDriverProtocol)
	}
	if result.Content == nil {
		result.Content = []json.RawMessage{}
	}
	if trimmed := bytes.TrimSpace(result.Structured); len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		result.Structured = nil
	}
	var structured map[string]json.RawMessage
	if json.Unmarshal(result.Structured, &structured) != nil || len(structured) == 0 {
		return result, nil
	}
	var id string
	if json.Unmarshal(structured["snapshot_id"], &id) == nil && id != "" {
		result.Content = append(result.Content, textItem("element_token for element [N] in this snapshot: "+id+":N"))
	} else if contentTextBytes(result.Content) < summaryTextBytes {
		var compact bytes.Buffer
		_ = json.Compact(&compact, result.Structured) // Already parsed as an object.
		result.Content = append(result.Content, textItem(compact.String()))
	}
	return result, nil
}

func contentTextBytes(content []json.RawMessage) int {
	total := 0
	for _, item := range content {
		var text struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(item, &text) == nil {
			total += len(text.Text)
		}
	}
	return total
}

func textItem(text string) json.RawMessage {
	data, _ := json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{"text", text})
	return data
}

type deadlineStream interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

func (c *Client) request(ctx context.Context, req driverRequest) (json.RawMessage, error) {
	select {
	case <-ctx.Done():
		return nil, notDelivered(ctx.Err())
	case c.callSlot <- struct{}{}:
		defer func() { <-c.callSlot }()
	default:
		return nil, notDelivered(ErrDriverBusy)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req.ClientKind = "cli"
	body, err := json.Marshal(req)
	if err != nil {
		return nil, notDelivered(fmt.Errorf("%w: encode request: %v", ErrDriverProtocol, err))
	}
	if len(body) > MaxResponseBytes {
		return nil, notDelivered(fmt.Errorf("%w: request exceeds 4 MiB", ErrDriverProtocol))
	}
	startup, stopStartup := context.WithTimeout(ctx, startupTimeout)
	defer stopStartup()
	// Spawning, integrity checks and connecting all happen before a byte of
	// the request is written, so their failures are never delivered.
	p, err := c.process(startup)
	if err != nil {
		return nil, notDelivered(err)
	}
	conn, err := p.connect(startup)
	if err != nil {
		return nil, notDelivered(err)
	}
	defer conn.Close()
	return exchange(ctx, conn, body)
}

func (p *driverProcess) connect(ctx context.Context) (deadlineStream, error) {
	tick := time.NewTicker(startupPoll)
	defer tick.Stop()
	for {
		select {
		case <-p.done:
			return nil, p.exitError()
		default:
		}
		conn, err := dialEndpoint(ctx, p.endpoint, p.cmd.Process.Pid)
		if err == nil {
			return conn, nil
		}
		if !errors.Is(err, errEndpointNotReady) {
			return nil, fmt.Errorf("%w: connect: %w", ErrDriverUnavailable, err)
		}
		select {
		case <-p.done:
			return nil, p.exitError()
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func exchange(ctx context.Context, conn deadlineStream, body []byte) (json.RawMessage, error) {
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, notDelivered(fmt.Errorf("%w: set transport deadline: %v", ErrDriverUnavailable, err))
	}
	cancelIO := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer cancelIO()
	if err := ctx.Err(); err != nil {
		return nil, notDelivered(err)
	}
	if _, err := conn.Write(append(body, '\n')); err != nil {
		return nil, exchangeError(ctx, err)
	}
	line, err := bufio.NewReader(io.LimitReader(conn, MaxResponseBytes+1)).ReadBytes('\n')
	if len(line) > MaxResponseBytes {
		return nil, fmt.Errorf("%w: response exceeds 12 MiB", ErrDriverProtocol)
	}
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: response missing line terminator", ErrDriverProtocol)
		}
		return nil, exchangeError(ctx, err)
	}
	var reply driverReply
	if err := json.Unmarshal(line, &reply); err != nil || reply.OK == nil {
		return nil, fmt.Errorf("%w: invalid response envelope", ErrDriverProtocol)
	}
	if !*reply.OK {
		if reply.Error == "" {
			reply.Error = "driver rejected the request"
		}
		return nil, &Refusal{Message: reply.Error, ExitCode: reply.ExitCode}
	}
	if len(reply.Result) == 0 || bytes.Equal(reply.Result, []byte("null")) {
		return nil, fmt.Errorf("%w: successful response has no result", ErrDriverProtocol)
	}
	return reply.Result, nil
}

func exchangeError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return fmt.Errorf("%w: %v", ErrDriverUnavailable, err)
}
