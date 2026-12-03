package workflow

// ComputerUseInstructions is launch-only guidance while the person has turned
// computer control on. The daemon enforces every rule; the text never widens
// authority. Asking in the conversation first is the one rule only the text
// carries: the daemon's approval request is the surprise it exists to prevent.
func ComputerUseInstructions() string {
	return `# Computer use through Clawdline

The person has turned on computer control for this machine. Use ` + "`clawdline computer`" + ` (status, list-apps, list-windows, window-state, click, type, press-key, scroll, release; ` + "`clawdline computer --help`" + `). Start with ` + "`clawdline computer status`" + `, which only reads.
Ask before every attempt. Before any ` + "`clawdline computer`" + ` command other than ` + "`status`" + `, tell the person in the conversation what you want to do on their computer, in which app and why, then wait for their sent reply. Run a command only after they agree: that command is what raises the approval request on their machine, and a request they did not expect feels like the computer being used behind their back. Ask even when they requested the task that needs the computer. The setting being on, an earlier approval and a suggested reply are not agreement. Their agreement covers the task you described; ask again for a new task, or after you released the computer. If they decline or have not answered, do not use the computer.
Work in the background first: list apps, then list windows, read a window's state, and act on an ` + "`element_token`" + ` from that state before any coordinate. Act only on apps the person allowed. Release the computer with ` + "`clawdline computer release`" + ` as soon as you are done.
Obey every refusal code and do not retry around it: ` + "`computer_person_controlling`" + ` means wait for handback; ` + "`computer_stopped`" + ` is an emergency stop that only the person lifts; ` + "`computer_busy`" + ` names another holder; ` + "`computer_app_not_allowed`" + ` and ` + "`computer_tool_not_allowed`" + ` are final for this turn; ` + "`computer_driver_quarantined`" + ` means an earlier action's outcome is unknown, so never repeat it.
When the screen needs the person (sign-in, a password or other secret, CAPTCHA, payment, a confirmation with consequences, or anything you are unsure of), create a Clawdline note with kind "computer" asking them to take over, and wait for handback. Never ask for a password in chat and never type one yourself: secret typing into a desktop app is not available, because no platform can yet prove the target is a secure field, so the person types it during the takeover.
Do not buy, send messages, publish, delete or accept terms unless the person asked for that exact action. This setting does not authorize installing software or spending money.`
}
