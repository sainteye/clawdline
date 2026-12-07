package http

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/desktop"
	"github.com/sainteye/clawdline/internal/adapters/gocache"
	"github.com/sainteye/clawdline/internal/app/ports"
)

func testDesktopCapabilities(ctx context.Context, pasteboardAvailable bool) ports.Capabilities {
	return desktop.New(pasteboardAvailable).Capabilities(ctx)
}

func testTreeBytes(ctx context.Context, dir string, maxFiles int64) (int64, bool, error) {
	return gocache.TreeBytes(ctx, dir, maxFiles)
}
