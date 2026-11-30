package ports

import (
	"context"
	"time"
)

// BotShellEnvironment supplies the account tool path for an installed Bot
// launch and a separate content-free observation for diagnostics.
type BotShellEnvironment interface {
	Path(context.Context) string
	Observe() BotShellObservation
}

type BotShellState string

const (
	BotShellReady       BotShellState = "ready"
	BotShellTimeout     BotShellState = "timeout"
	BotShellMissing     BotShellState = "shell_missing"
	BotShellExitFailed  BotShellState = "exit_failed"
	BotShellInvalid     BotShellState = "invalid_output"
	BotShellUnsupported BotShellState = "unsupported"
)

type BotShellObservation struct {
	State        BotShellState
	Milliseconds int64
	Bytes        int64
	Samples      int64
	Age          time.Duration
}
