package http

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// personPrincipal is the credential a person wrote with: this Mac's own
// browser, or a paired device.
func personPrincipal(r *http.Request) string {
	v := accessOf(r).verdict
	if v.Local {
		return "local"
	}
	return "device:" + v.Device
}

func writeBrokerRefusal(w http.ResponseWriter, ref orchestrator.Refusal) {
	body := map[string]any{
		"code":       ref.Code,
		"message":    ref.Message,
		"request_id": RequestID(),
	}
	if !ref.RawMessage {
		if key := productcopy.HTTPRefusalKey(ref.Message); key != "" {
			body["detail_key"] = key
			markFixedRefusalKey(w, key)
			markRefusalRule(w, key)
		}
	}
	markRefusalCode(w, ref.Code)
	for k, v := range ref.Extra {
		// The envelope's own three keys are never overwritten by an extra: a
		// refusal that could rename its own code is a refusal a caller cannot
		// branch on.
		if k == "code" || k == "message" || k == "request_id" || k == "detail_key" {
			continue
		}
		body[k] = v
	}
	if ref.RetryAfterSeconds > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(ref.RetryAfterSeconds))
		body["retry_after"] = ref.RetryAfterSeconds
	}
	status := ref.Status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"error": body})
}

// unauthorizedMessage is the 401 for machine-scoped routes: no credential, or
// one this daemon does not hold. A script on this machine reads the token file
// the CLI reads (cmd/clawdline/broker.go machineToken); another device pairs.
const unauthorizedMessage = "No valid credential came with this request: the X-Clawdline-Orchestrator token is " +
	"missing or is not this daemon's, or the device is not paired. A script on this machine sends the contents of " +
	"the orchestrator-token file in Clawdline's directory, as every clawdline command does; a token from another " +
	"directory or an older install is refused. See which directory and port the CLI uses: `clawdline doctor`."

// unauthorizedDeviceMessage is the 401 for routes that do not accept the
// orchestrator token, so callers are not directed to send orchestrator-token
// only to hit 403 gate.machine_scope.
const unauthorizedDeviceMessage = "No valid credential came with this request: this route requires a paired device " +
	"credential or this machine's local-token (Authorization: Bearer <local-token>), not X-Clawdline-Orchestrator. " +
	"See which directory and port the CLI uses: `clawdline doctor`."

// machineScopeMessage is the 403 for the orchestrator token on a route that is
// not machineScoped: the credential is good and the route is a device's.
const machineScopeMessage = "This daemon's X-Clawdline-Orchestrator token was recognised, but this route does " +
	"not accept it: only a paired device's token may call it. Every clawdline command calls only routes that " +
	"token opens."

func gateUnauthorizedMessage(p string) string {
	return gateUnauthorizedMessageWith(compiledRoutePolicies(), p)
}

func gateUnauthorizedMessageWith(policies *routePolicyTable, p string) string {
	pol, _ := policies.lookup(p)
	if !pol.allowsMachine(p) {
		return unauthorizedDeviceMessage
	}
	return unauthorizedMessage
}
