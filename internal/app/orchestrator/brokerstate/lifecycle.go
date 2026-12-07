package brokerstate

// LandingRequest is the body of the landing route.
type LandingRequest struct {
	State       string
	Target      string
	Delivery    string
	Commit      string
	CarrierTask string
	Note        string
	// Machine is whether the orchestrator token was presented.
	Machine bool
	// Secret is the task secret, header only on this route.
	Secret string
	// equivalent is the broker's own detector asking for incorporated with
	// no carrier task, on patch equivalence and per-path presence alone
	// (proveEquivalent). Unexported, so no route can ask for it.
	Equivalent bool `json:"-"`
}
