package mcp

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/acprpc"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type frame = acprpc.Frame
type rpcError = acprpc.RPCError
type response = acprpc.Response

// Limits carries the bounded timeouts and frame/notification caps shared by
// the owned MCP Streamable HTTP server and stdio connectors.
type Limits struct {
	RPCPending     int
	Notifications  int
	FrameBytes     int
	WriteTimeout   time.Duration
	CleanupTimeout time.Duration
	RPCTimeout     time.Duration
}

// Owned describes one running loopback MCP server bound to a single execution
// fence, together with its bearer token and revocation close function.
type Owned struct {
	Extensions  []app.NativeConnector
	Fence       pa.Fence
	URL         string
	BearerToken string
	Revoke      func(context.Context) error
}

// ConnectorProcess is the narrow stdio process contract consumed by stdio
// extension connectors.
type ConnectorProcess interface {
	Stdout() io.Reader
	Write(ctx context.Context, line []byte) error
	Close(ctx context.Context) error
}

// Host supplies the process launcher, extension reservation, RPC slot budget,
// and refusal observer callbacks needed by Open without importing the parent
// ACP client package.
type Host struct {
	Limits           Limits
	Slots            chan struct{}
	StartConnector   func(ctx context.Context, executable string, args, env []string, dir string) (ConnectorProcess, error)
	ReserveExtension func(state string, fence pa.Fence) (string, error)
	OnToolRefusal    func(botID, tool, code, field string)
}

func raw(v any) json.RawMessage {
	return acprpc.MarshalRaw(v)
}

func refusal(code pa.ErrorCode, field string) error {
	return &pa.Failure{Code: code, Field: field}
}

// A completed receipt wins over a simultaneously expired deadline.
func waitOwnedDone(ctx context.Context, done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
	}
	select {
	case <-done:
		return true
	case <-ctx.Done():
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
}
