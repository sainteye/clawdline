package projectassistants

import (
	"io"
	"net/http"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
)

const (
	// RoutineWebhookBodyField is the pa.Failure.Field returned by RoutineWebhookPort.ReadBody
	// when the raw request body exceeds the registered byte limit (maps to HTTP 413 webhook_too_large).
	RoutineWebhookBodyField = "routine_webhook_body"
	// RoutineWebhookLimitsField is the pa.Failure.Field returned when webhook limits are invalid
	// (maps to HTTP 500 webhook_limits_invalid).
	RoutineWebhookLimitsField = "routine_webhook_limits"
	// RoutineWebhookUnwiredField is the pa.Failure.Field used when the server has no
	// RoutineWebhookPort configured (maps to HTTP 500 webhook_unavailable).
	RoutineWebhookUnwiredField = "routine_webhook_unwired"
)

// RoutineWebhookPort verifies and reads incoming routine webhook deliveries.
// ReadBody must preserve the raw request bytes intact for HMAC verification and
// enforce the registered body-size bound, returning a *pa.Failure with
// RoutineWebhookBodyField on overflow or RoutineWebhookLimitsField on invalid limits.
type RoutineWebhookPort interface {
	ReadBody(r io.Reader) ([]byte, error)
	Receive(secret string, headers http.Header, body []byte) (app.RoutineDelivery, error)
}
