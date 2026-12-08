package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// ConnectorStdio manages one owned stdio MCP extension connector process.
type ConnectorStdio struct {
	p          ConnectorProcess
	scan       *bufio.Scanner
	gate       chan struct{}
	mu         sync.Mutex
	failed     bool
	owner      string
	limits     Limits
	check      func(context.Context) error
	quarantine func(context.Context) error
}

func mcpRequestID(raw json.RawMessage) bool {
	if _, err := domaincloud.Parse(raw); err != nil {
		return false
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	switch value.(type) {
	case string, float64:
		return true
	}
	return false
}

type connectorStartOutcome struct {
	uncertain bool
	ownerDir  string
}

// StartConnector launches one stdio extension connector under host's reservation
// and process runner.
func StartConnector(ctx context.Context, q app.OpenRequest, c app.NativeConnector, host Host) (*ConnectorStdio, error) {
	child, outcome, err := startConnector(ctx, q, c, host)
	if err == nil {
		return child, nil
	}
	cleanup, cancel := cleanupContext(context.Background(), host.Limits.CleanupTimeout)
	defer cancel()
	if outcome.uncertain {
		if c.Quarantine != nil {
			if qe := c.Quarantine(cleanup); qe != nil {
				return nil, errors.Join(err, qe)
			}
		}
		return nil, err
	}
	if c.ReleaseCredential != nil {
		if re := c.ReleaseCredential(cleanup); re != nil {
			return nil, errors.Join(err, re)
		}
	}
	if outcome.ownerDir != "" {
		_ = os.RemoveAll(outcome.ownerDir)
	}
	return nil, err
}

func startConnector(ctx context.Context, q app.OpenRequest, c app.NativeConnector, host Host) (*ConnectorStdio, connectorStartOutcome, error) {
	l := host.Limits
	guard, ok := q.Tools.(app.ExtensionGuard)
	if !ok {
		return nil, connectorStartOutcome{}, refusal(pa.Unsupported, "connector_guard")
	}
	if err := guard.CheckExtension(ctx, c.Ref); err != nil {
		return nil, connectorStartOutcome{}, err
	}
	if host.ReserveExtension == nil || host.StartConnector == nil {
		return nil, connectorStartOutcome{}, refusal(pa.Unsupported, "connector_host")
	}
	owner, err := host.ReserveExtension(q.Extensions.State, q.Binding.Fence)
	if err != nil {
		return nil, connectorStartOutcome{}, err
	}
	env := []string{}
	if c.Credential != nil {
		value, err := c.Credential(ctx)
		if err != nil {
			_ = os.RemoveAll(owner) // no connector process has started
			return nil, connectorStartOutcome{}, err
		}
		env = append(env, c.CredentialEnv+"="+string(value))
		for i := range value {
			value[i] = 0
		}
	}
	p, err := host.StartConnector(ctx, c.Executable, c.Arguments, env, q.Directory)
	if err != nil {
		if pa.Code(err) == pa.ExecutionEffectUnknown {
			// Uncertain startup keeps the reservation and requires quarantine.
			return nil, connectorStartOutcome{uncertain: true}, err
		}
		return nil, connectorStartOutcome{ownerDir: owner}, err
	}
	scan := bufio.NewScanner(p.Stdout())
	scan.Buffer(make([]byte, min(l.FrameBytes, 4096)), l.FrameBytes)
	check := func(ctx context.Context) error {
		if err := guard.CheckExtension(ctx, c.Ref); err != nil {
			return err
		}
		if c.Credential != nil {
			// The source closure validates the captured credential revision. Its
			// value cannot replace the environment of this already owned process.
			value, err := c.Credential(ctx)
			for i := range value {
				value[i] = 0
			}
			return err
		}
		return ctx.Err()
	}
	return &ConnectorStdio{p: p, scan: scan, gate: make(chan struct{}, 1), owner: owner, limits: l, check: check, quarantine: c.Quarantine}, connectorStartOutcome{}, nil
}

// Exchange preserves the native MCP initialize/initialized/list/call sequence.
// An uncertain write, timeout, EOF or invalid response poisons this execution's
// connection. A later call never launches a replacement or replays an effect.
func (c *ConnectorStdio) Exchange(ctx context.Context, body []byte) ([]byte, error) {
	select {
	case c.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, refusal(pa.Revoked, "connector_admission")
	}
	defer func() { <-c.gate }()
	c.mu.Lock()
	failed := c.failed
	c.mu.Unlock()
	if failed {
		return nil, refusal(pa.OutcomeUnknown, "connector_disconnected")
	}
	// A request waiting behind another RPC has not reached its effect yet.
	// Recheck after acquiring the serialized write slot, so queued requests
	// cannot reuse authority or a credential revision revoked while waiting.
	if c.check == nil {
		return nil, refusal(pa.Unsupported, "connector_guard")
	}
	if err := c.check(ctx); err != nil {
		return nil, err
	}
	var request frame
	if err := mcpDecode(body, &request); err != nil || request.JSONRPC != "2.0" || request.Method == "" || len(request.Result) != 0 || request.Error != nil {
		return nil, refusal(pa.Invalid, "connector_rpc")
	}
	if len(request.ID) > 0 && !mcpRequestID(request.ID) {
		return nil, refusal(pa.Invalid, "connector_rpc_id")
	}
	poison := func() ([]byte, error) {
		c.mu.Lock()
		c.failed = true
		c.mu.Unlock()
		return nil, refusal(pa.OutcomeUnknown, "connector_effect_unknown")
	}
	if err := c.p.Write(ctx, append(append([]byte{}, bytes.TrimSpace(body)...), '\n')); err != nil {
		return poison()
	}
	if len(request.ID) == 0 {
		return nil, nil
	}
	reader, ok := c.p.Stdout().(interface{ SetReadDeadline(time.Time) error })
	if !ok {
		return poison()
	}
	deadline, _ := ctx.Deadline()
	if reader.SetReadDeadline(deadline) != nil {
		return poison()
	}
	readStopDone := make(chan struct{})
	stopRead := context.AfterFunc(ctx, func() {
		defer close(readStopDone)
		_ = reader.SetReadDeadline(time.Now())
	})
	defer func() {
		if !stopRead() {
			<-readStopDone
		}
	}()
	for n := 0; n < c.limits.Notifications; n++ {
		if !c.scan.Scan() {
			return poison()
		}
		raw := append([]byte{}, c.scan.Bytes()...)
		var reply frame
		if mcpDecode(raw, &reply) != nil || reply.JSONRPC != "2.0" {
			return poison()
		}
		if len(reply.ID) == 0 && reply.Method != "" {
			continue
		}
		if !bytes.Equal(reply.ID, request.ID) || reply.Method != "" || (len(reply.Result) == 0) == (reply.Error == nil) {
			return poison()
		}
		return raw, nil
	}
	return poison()
}

func (c *ConnectorStdio) Close(ctx context.Context) error {
	if err := c.p.Close(ctx); err != nil {
		if c.quarantine != nil {
			return errors.Join(err, c.quarantine(ctx))
		}
		return err
	}
	select {
	case c.gate <- struct{}{}:
	case <-ctx.Done():
		return refusal(pa.ExecutionEffectUnknown, "connector_cleanup")
	}
	defer func() { <-c.gate }()
	c.mu.Lock()
	c.failed = true
	c.mu.Unlock()
	if err := os.RemoveAll(c.owner); err != nil {
		return refusal(pa.ExecutionEffectUnknown, "connector_reservation_cleanup")
	}
	return nil
}
