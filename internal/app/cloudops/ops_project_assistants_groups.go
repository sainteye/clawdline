package cloudops

func projectAssistantGroupGuard(p plan) *Refusal {
	if refusal := projectAssistantGuard(p); refusal != nil {
		return refusal
	}
	b, err := decodeBody(p.local.Body)
	if err != nil {
		return projectAssistantMalformed()
	}
	key := b.genAt("command.key").(map[string]any)
	if members, ok := b.genAt("settings.members").([]any); ok {
		for _, member := range members {
			if member.(map[string]any)["machine_id"] != key["machine_id"] {
				return projectAssistantMalformed()
			}
		}
	}
	if reply, ok := b.genAt("reply_to_author").(map[string]any); ok && reply["machine_id"] != key["machine_id"] {
		return projectAssistantMalformed()
	}
	return nil
}
