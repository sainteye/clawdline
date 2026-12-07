package brokerstate

// BranchHead is a delivery branch's head as git answered it. asked says the
// question was put; commit is empty when the branch is gone or could not be
// read, and known separates those two.
type BranchHead struct {
	Branch string
	Commit string
	Asked  bool
	Known  bool
}

// SettlementNote is the sentence a pending landing opens with: what the
// branch held, rather than the one thing every pending landing already says.
func SettlementNote(s LandingSettlement) string {
	switch s {
	case SettlementEmpty:
		return "nothing was committed on its delivery branch when it ended"
	case SettlementCarried:
		return "delivered on its branch, not yet on its target"
	case SettlementUnreadable:
		return "its delivery branch could not be read when it ended"
	}
	return "not yet on its target"
}
