package cloud

// Ready returns a signal channel notified whenever a row becomes sendable,
// burns, or frees an outbound in-flight slot.
func (s *Spool) Ready() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.wake
}

func (s *Spool) signalWake() {
	if s == nil || s.wake == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
