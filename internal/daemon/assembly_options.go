package daemon

func setSubagentLimit(s *Server, limit int64) {
	if s.agents != nil {
		s.agents.SetLimit(limit)
	}
}
