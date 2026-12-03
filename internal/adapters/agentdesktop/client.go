package agentdesktop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/cuadriver"
)

// Envelope is agent-desktop's single JSON response line.
type Envelope struct {
	Version string          `json:"version"`
	OK      bool            `json:"ok"`
	Command string          `json:"command"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   *CommandError   `json:"error,omitempty"`
}

type CommandError struct {
	Code        string          `json:"code"`
	Message     string          `json:"message"`
	Suggestion  string          `json:"suggestion,omitempty"`
	Disposition *ErrorDisp      `json:"disposition,omitempty"`
	Details     json.RawMessage `json:"details,omitempty"`
}

type ErrorDisp struct {
	Delivery string `json:"delivery,omitempty"`
	State    string `json:"state,omitempty"`
	Retry    string `json:"retry,omitempty"`
}

// DeliveryState returns agent-desktop's delivery classification ("not_delivered",
// "delivery_uncertain", "unknown", etc.), accepting both "delivery" (v1.4+) and
// legacy "state".
func (d *ErrorDisp) DeliveryState() string {
	if d == nil {
		return ""
	}
	if d.Delivery != "" {
		return d.Delivery
	}
	return d.State
}

// Client invokes the verified local agent-desktop binary one command at a time.
type Client struct {
	stateDir string

	mu      sync.Mutex
	current *exec.Cmd
}

func New(stateDir string) *Client {
	return &Client{stateDir: stateDir}
}

func (c *Client) Installed() bool {
	return Installed(c.stateDir)
}

func (c *Client) QuarantineKill(context.Context) error {
	c.mu.Lock()
	cmd := c.current
	c.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	return nil
}

// Run verifies the pinned binary and runs one agent-desktop command.
func (c *Client) Run(ctx context.Context, args []string, stdin string) (Envelope, error) {
	exe, err := Verify(c.stateDir)
	if err != nil {
		return Envelope{}, err
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr limitedBuffer
	stdout.limit = cuadriver.MaxResponseBytes
	stderr.limit = 64 << 10
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	c.mu.Lock()
	c.current = cmd
	c.mu.Unlock()
	runErr := cmd.Run()
	c.mu.Lock()
	if c.current == cmd {
		c.current = nil
	}
	c.mu.Unlock()

	if stdout.overflow {
		return Envelope{}, fmt.Errorf("%w: response exceeded %d bytes", ErrDriverProtocol, cuadriver.MaxResponseBytes)
	}

	raw := bytes.TrimSpace(stdout.buf.Bytes())
	if len(raw) > 0 {
		var env Envelope
		if json.Unmarshal(raw, &env) == nil && (env.Command != "" || env.Error != nil || env.OK) {
			return env, nil
		}
	}
	if ctx.Err() != nil {
		return Envelope{}, ctx.Err()
	}
	if runErr != nil {
		detail := strings.TrimSpace(stderr.buf.String())
		if detail != "" {
			return Envelope{}, fmt.Errorf("%w: %s", ErrDriverUnavailable, detail)
		}
		return Envelope{}, fmt.Errorf("%w: %v", ErrDriverUnavailable, runErr)
	}
	return Envelope{}, fmt.Errorf("%w: empty output", ErrDriverProtocol)
}

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		b.overflow = true
		rem := b.limit - b.buf.Len()
		if rem > 0 {
			_, _ = b.buf.Write(p[:rem])
		}
		return len(p), io.ErrShortWrite
	}
	return b.buf.Write(p)
}
