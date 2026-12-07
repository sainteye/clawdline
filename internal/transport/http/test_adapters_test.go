package http

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/desktop"
	"github.com/sainteye/clawdline/internal/app/ports"
)

func testDesktopCapabilities(ctx context.Context, pasteboardAvailable bool) ports.Capabilities {
	return desktop.New(pasteboardAvailable).Capabilities(ctx)
}
