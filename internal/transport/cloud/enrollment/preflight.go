package enrollment

import (
	"fmt"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const (
	PreflightOK    = "ok"
	PreflightWarn  = "warn"
	PreflightBlock = "block"
)

type PreflightCheck struct {
	Name   string `json:"name"`
	Result string `json:"result"`
	Detail string `json:"detail"`
}

type PreflightReport struct {
	Checks []PreflightCheck `json:"checks"`
	Ready  bool             `json:"ready"`
	Next   string           `json:"next"`
}

// Preflight checks cutover readiness offline through the supplied probe.
func Preflight(probe cloudport.PreflightProbe) PreflightReport {
	var report PreflightReport
	add := func(name, result, format string, args ...any) {
		report.Checks = append(report.Checks, PreflightCheck{Name: name, Result: result, Detail: fmt.Sprintf(format, args...)})
	}

	settings, err := probe.ReadSettings()
	if err != nil {
		add("settings", PreflightBlock, "the settings file cannot be used: %v", err)
		report.Next = "fix the settings file, then run this again"
		return report
	}
	add("settings", PreflightOK, "readable")

	production := settings.APIBase == domaincloud.DefaultAPIBase &&
		settings.RelayURL == domaincloud.DefaultRelayURL &&
		settings.AppOrigin == domaincloud.DefaultAppOrigin
	switch {
	case production:
		add("endpoints", PreflightOK, "production: %s, %s, %s", settings.APIBase, settings.RelayURL, settings.AppOrigin)
	case settings.APIBase == domaincloud.DefaultAPIBase || settings.RelayURL == domaincloud.DefaultRelayURL:
		add("endpoints", PreflightBlock, "mixed environments: api %s, relay %s, console %s — remove %s, %s and %s so all three are production",
			settings.APIBase, settings.RelayURL, settings.AppOrigin, domaincloud.KeyAPIBase, domaincloud.KeyRelayURL, domaincloud.KeyAppOrigin)
	default:
		add("endpoints", PreflightBlock, "not production: api %s, relay %s — a local test setting is still in the file; remove %s, %s and %s",
			settings.APIBase, settings.RelayURL, domaincloud.KeyAPIBase, domaincloud.KeyRelayURL, domaincloud.KeyAppOrigin)
	}

	if settings.Enabled {
		add("switch", PreflightWarn, "%s is already true: the daemon connects as soon as it restarts with an identity", domaincloud.KeyEnabled)
	} else {
		add("switch", PreflightOK, "%s is off; it is turned on after sign-in (step 3)", domaincloud.KeyEnabled)
	}

	keys, foreignDir, err := probe.OpenKeys()
	if err != nil {
		if foreignDir {
			add("keys", PreflightBlock, "this state directory is the Swift app's: %v", err)
		} else {
			add("keys", PreflightBlock, "the key directory cannot be opened: %v", err)
		}
		report.Next = "fix the key directory, then run this again"
		return report
	}
	add("keys", PreflightOK, "this app's own directory, %s (the Swift app's ~/.config/clawdline is refused by construction)", keys.Dir())

	identity, found, err := probe.LoadIdentity(keys.Dir())
	signedIn := false
	switch {
	case err != nil:
		add("identity", PreflightBlock, "exists and cannot be read: %v", err)
	case !found:
		add("identity", PreflightOK, "none yet; `clawdline cloud login` creates it")
	case probe.CheckEnvironment != nil && probe.CheckEnvironment(identity, settings) != nil:
		add("identity", PreflightWarn, "machine %s is registered with %s, not %s; signing in replaces it (the old one stays in that control plane's list)",
			identity.MachineID, identity.APIBase, settings.APIBase)
	default:
		signedIn = true
		add("identity", PreflightOK, "signed in: machine %s of account %s", identity.MachineID, identity.AccountID)
	}

	key, found, err := keys.DeviceKey()
	switch {
	case err != nil:
		add("device key", PreflightBlock, "exists and cannot be read: %v", err)
	case !found:
		add("device key", PreflightOK, "none yet; sign-in creates it under this app's directory")
	default:
		add("device key", PreflightOK, "%s", key.Fingerprint())
	}

	report.Ready = true
	for _, check := range report.Checks {
		if check.Result == PreflightBlock {
			report.Ready = false
		}
	}
	switch {
	case !report.Ready:
		report.Next = "clear every block above, then run this again"
	case !signedIn:
		report.Next = "the person's step: `clawdline cloud login`, then approve the code in the browser (docs/cloud-cutover.md step 2)"
	case !settings.Enabled:
		report.Next = "`clawdline cloud on`, then restart the daemon (docs/cloud-cutover.md step 3)"
	default:
		report.Next = "restart the daemon if it has not been since sign-in, then read `clawdline cloud status` (docs/cloud-cutover.md step 3)"
	}
	return report
}
