package daemon

import ()

// CloudPromptChanges is a content-free invalidation signal. Only the current
// authenticated s/ row carries the suggestion, never the ss/ status feed.
func (s *Server) CloudPromptChanges() <-chan struct{} {
	screens := s.sessionScreens()
	if screens == nil {
		return nil
	}
	return screens.PromptChanges()
}
