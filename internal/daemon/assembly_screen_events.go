package daemon

// CloudPromptChanges is a content-free invalidation signal. Only the current
// authenticated s/ row carries the suggestion, never the ss/ status feed.
func (part *sessionAssembly) CloudPromptChanges() <-chan struct{} {
	s := part.server
	screens := s.sessionScreens()
	if screens == nil {
		return nil
	}
	return screens.PromptChanges()
}
