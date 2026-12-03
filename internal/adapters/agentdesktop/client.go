package agentdesktop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func New(stateDir string) *Client {
	return &Client{stateDir: stateDir}
}

func (c *Client) Installed() bool {
	return Installed(c.stateDir)
}

// QuarantineKill cancels any active agent-desktop subprocess and waits until
// it exits or ctx expires, returning an error if termination could not be proved.
func (c *Client) QuarantineKill(ctx context.Context) error {
	c.mu.Lock()
	cancel := c.cancel
	done := c.done
	c.mu.Unlock()
	if cancel == nil || done == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("agent-desktop process did not stop before deadline: %w", ctx.Err())
	}
}

// Run verifies the pinned binary and runs one agent-desktop command.
func (c *Client) Run(ctx context.Context, args []string, stdin string) (Envelope, error) {
	exe, err := Verify(c.stateDir)
	if err != nil {
		return Envelope{}, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	defer func() {
		cancel()
		c.mu.Lock()
		if c.done == done {
			c.cancel = nil
			c.done = nil
		}
		c.mu.Unlock()
		close(done)
	}()

	cmd := exec.CommandContext(runCtx, exe, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	stdout := limitedBuffer{limit: cuadriver.MaxResponseBytes}
	stderr := limitedBuffer{limit: MaxStderrBytes}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	c.mu.Lock()
	if c.done != nil {
		c.mu.Unlock()
		return Envelope{}, ErrDriverBusy
	}
	c.cancel = cancel
	c.done = done
	c.mu.Unlock()

	if err := cmd.Start(); err != nil {
		return Envelope{}, fmt.Errorf("%w: %v", ErrNotDelivered, err)
	}
	runErr := cmd.Wait()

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

// Write retains up to limit bytes and discards any excess without returning
// io.ErrShortWrite, so the child process pipe always drains cleanly.
func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() < b.limit {
		keep := b.limit - b.buf.Len()
		if keep >= len(p) {
			_, _ = b.buf.Write(p)
			return len(p), nil
		}
		_, _ = b.buf.Write(p[:keep])
	}
	b.overflow = true
	return len(p), nil
}
