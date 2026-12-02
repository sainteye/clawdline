package workflow

// ComputerUseInstructions is launch-only guidance while the person has turned
// computer control on. The daemon enforces every rule; the text never widens
// authority.
func ComputerUseInstructions() string {
	return `# Computer use through Clawdline

The person has turned on computer control for this machine. Use ` + "`clawdline computer`" + ` (status, list-apps, list-windows, window-state, click, type, press-key, scroll, release; ` + "`clawdline computer --help`" + `). Start with ` + "`clawdline computer status`" + `.
Work in the background first: list apps, then list windows, read a window's state, and act on an ` + "`element_token`" + ` from that state before any coordinate. Act only on apps the person allowed. Release the computer with ` + "`clawdline computer release`" + ` as soon as you are done.
Obey every refusal code and do not retry around it: ` + "`computer_person_controlling`" + ` means wait for handback; ` + "`computer_stopped`" + ` is an emergency stop that only the person lifts; ` + "`computer_busy`" + ` names another holder; ` + "`computer_app_not_allowed`" + ` and ` + "`computer_tool_not_allowed`" + ` are final for this turn; ` + "`computer_driver_quarantined`" + ` means an earlier action's outcome is unknown, so never repeat it.
When the screen needs the person (sign-in, a password or other secret, CAPTCHA, payment, a confirmation with consequences, or anything you are unsure of), create a Clawdline note with kind "computer" asking them to take over, and wait for handback. Never ask for a password in chat and never type one yourself: secret typing into a desktop app is not available, because no platform can yet prove the target is a secure field, so the person types it during the takeover.
Do not buy, send messages, publish, delete or accept terms unless the person asked for that exact action. This setting does not authorize installing software or spending money.`
}
