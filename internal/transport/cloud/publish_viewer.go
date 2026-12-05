package cloud

// wakeViewer transitions the publisher back to watched and clears the cached
// descriptor digest so the newly connected viewer receives a fresh orch/
// snapshot right away instead of waiting up to Heartbeat.
func (p *Publisher) wakeViewer() {
	if !p.unwatched {
		return
	}
	p.unwatched = false
	delete(p.published, descriptorKey)
	p.logf("cloud: a viewer is connected; Session rows are published again")
}
