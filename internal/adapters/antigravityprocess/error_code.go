package antigravityprocess

// ProcessErrorCode returns the stable machine-readable error code so callers
// in upper layers can classify failures without importing this adapter package.
func (e *Error) ProcessErrorCode() string { return e.Code }
