package antigravitysession

// TerminalAbsent follows Inventory's visibility rule, including offline rows.
func (h *Host) TerminalAbsent(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.ctx.Err() != nil {
		return false
	}
	c := h.rows[id]
	if c == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hidden
}
