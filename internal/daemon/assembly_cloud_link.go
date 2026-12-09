package daemon

// noteTaskListChanged is the broker's Broker.TaskListChanged: it tells the
// wired Cloud publisher that a task row was written, so the publisher reads
// the list again on its next pass instead of reading it on every pass.
//
// It must return at once — the broker calls it on the goroutine that has just
// committed — so it sets an atomic flag.
func (a *configCloudAssembly) noteTaskListChanged() {
	a.sessions.lists().tasks.invalidate()
	a.work.viewerChanged()
	if a.ext != nil && a.ext.cloudPublish != nil {
		a.ext.cloudPublish.TaskListChanged()
	}
}
