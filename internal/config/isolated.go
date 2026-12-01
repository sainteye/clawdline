package config

import "os"

// BotNativeProcessEnv marks provider-owned shells whose lifetime is a Bot turn.
const BotNativeProcessEnv = "CLAWDLINE_BOT_NATIVE_PROCESS"

// Isolated selects a disposable environment for the test daemon.
func Isolated() bool {
	return os.Getenv("CLAWDLINE_ISOLATED") == "1"
}
