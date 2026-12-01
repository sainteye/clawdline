package antigravitysession

import "context"

// WithAbsentTerminal keeps the visibility and restore state stable while a
// caller records the terminal's absence. A missing in-memory row may belong
// to a different stored profile.
func (h *Host) WithAbsentTerminal(ctx context.Context, id string, record func() error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.ctx.Err() != nil {
		return nil
	}
	if c := h.rows[id]; c != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.hidden || c.busy || c.stopping {
			return nil
		}
	} else if h.store != nil {
		var exists bool
		err := h.store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE id=?)`, id).Scan(&exists)
		if err != nil || exists {
			return err
		}
	}
	return record()
}
