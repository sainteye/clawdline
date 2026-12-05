package daemon

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/adapters/codegraph"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// CodeGraphAdapter adapts *codegraph.Builder to httptransport.CodeGraphPort.
type CodeGraphAdapter struct {
	builder *codegraph.Builder
}

// NewCodeGraphFactory returns a lazy CodeGraphPort constructor scoped to stateDir.
func NewCodeGraphFactory(stateDir string) func(enabled func() bool) httptransport.CodeGraphPort {
	return func(enabled func() bool) httptransport.CodeGraphPort {
		return &CodeGraphAdapter{
			builder: codegraph.NewBuilder(filepath.Join(stateDir, "integrations", "codegraph"), enabled, nil),
		}
	}
}

func (a *CodeGraphAdapter) BuildBodyBytesLimit() int64 { return codegraph.BuildBodyBytesLimit }
func (a *CodeGraphAdapter) QueryBodyBytesLimit() int64 { return codegraph.QueryBodyBytesLimit }
func (a *CodeGraphAdapter) QueryBytesLimit() int       { return codegraph.QueryBytesLimit }

func (a *CodeGraphAdapter) Start(root, key string) (any, error) { return a.builder.Start(root, key) }

func (a *CodeGraphAdapter) View(ctx context.Context, root string) (any, error) {
	return a.builder.View(ctx, root)
}

func (a *CodeGraphAdapter) Query(ctx context.Context, dir, query string) (any, error) {
	return a.builder.Query(ctx, dir, query)
}

func (a *CodeGraphAdapter) ServiceCount() int64 { return a.builder.ServiceCount() }

func (a *CodeGraphAdapter) Counts() (int64, int64) { return a.builder.Counts() }

func (a *CodeGraphAdapter) Close(ctx context.Context) error { return a.builder.Close(ctx) }

func (a *CodeGraphAdapter) ErrorCode(err error) (string, bool) {
	var typed codegraph.BuildError
	if errors.As(err, &typed) {
		return string(typed), true
	}
	return "", false
}
