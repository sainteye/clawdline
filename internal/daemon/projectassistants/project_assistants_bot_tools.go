package projectassistants

// paDomainOptionalTools keeps an absent list as "unchanged" and an empty one
// as "turn every tool off".
func paDomainOptionalTools(tools []string) *[]string {
	if tools == nil {
		return nil
	}
	out := append([]string{}, tools...)
	return &out
}
