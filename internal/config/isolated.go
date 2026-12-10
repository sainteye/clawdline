package config

import "os"

// BotNativeProcessEnv marks provider-owned shells whose lifetime is a Bot turn.
const BotNativeProcessEnv = "CLAWDLINE_BOT_NATIVE_PROCESS"

// BotCallbackBindingEnv identifies the current provider execution to the callback CLI.
const BotCallbackBindingEnv = "CLAWDLINE_BOT_CALLBACK_BINDING_ID"

// Isolated selects a disposable environment for the test daemon.
func Isolated() bool {
	return os.Getenv("CLAWDLINE_ISOLATED") == "1"
}
