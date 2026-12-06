package projectassistantwebhook

import (
	"io"
	"net/http"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const (
	// FailureFieldBodyTooLarge names the pa.Failure.Field emitted when a raw
	// webhook body exceeds the registered byte limit.
	FailureFieldBodyTooLarge = "routine_webhook_body"
	// FailureFieldLimitsInvalid names the pa.Failure.Field emitted when webhook
	// validation limits are misconfigured.
	FailureFieldLimitsInvalid = "routine_webhook_limits"
)

// DefaultLimits returns the production webhook body, header, and secret limits.
func DefaultLimits() Limits {
	return Limits{
		BodyBytes:            pa.MaxRoutineWebhookBodyBytes,
		DeliveryIDBytes:      pa.MaxRoutineDeliveryIDBytes,
		GitHubEventNameBytes: pa.MaxRoutineGitHubEventNameBytes,
		SecretMinBytes:       pa.MaxRoutineWebhookSecretBytes,
	}
}

// RoutinePort adapts projectassistantwebhook.ReadBody and Receive to the HTTP
// transport's RoutineWebhookPort contract, preserving raw bytes and mapping
// adapter failures into domain pa.Failure values.
type RoutinePort struct{}

func (RoutinePort) ReadBody(r io.Reader) ([]byte, error) {
	body, err := ReadBody(r, DefaultLimits())
	if err != nil {
		return nil, mapPortError(err)
	}
	return body, nil
}

func (RoutinePort) Receive(secret string, headers http.Header, body []byte) (app.RoutineDelivery, error) {
	in, err := Receive(secret, headers, body, DefaultLimits())
	return app.RoutineDelivery{DeliveryID: in.DeliveryID, Event: in.Event, Ignored: in.Ignored}, mapPortError(err)
}

func mapPortError(err error) error {
	if f := FailureOf(err); f != nil {
		switch f.Code {
		case Unauthorized:
			return &pa.Failure{Code: pa.ScopeDenied, Field: "routine_webhook_unauthorized"}
		case Invalid:
			return &pa.Failure{Code: pa.Invalid, Field: "routine_webhook_invalid"}
		case TooLarge:
			return &pa.Failure{Code: pa.CapacityFull, Field: FailureFieldBodyTooLarge}
		case LimitsInvalid:
			return &pa.Failure{Code: pa.Unsupported, Field: FailureFieldLimitsInvalid}
		}
	}
	return err
}
