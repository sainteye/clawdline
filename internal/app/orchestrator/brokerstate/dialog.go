package brokerstate

// LeftAtDialog is whether r is a child left at a dialog.
func (r Record) LeftAtDialog() bool {
	return r.ChildBackend != "owned" && r.State == StateSpawning && !r.AwaitingDialogSince.IsZero()
}
