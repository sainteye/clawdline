package daemon

func (part *machineAssembly) setSubagentLimit(limit int64) {
	s := part.server
	if s.agents != nil {
		s.agents.SetLimit(limit)
	}
}
