package daemon

import (
	"io"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantwebhook"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type routineWebhookAdapter struct{}

// NewRoutineWebhookAdapter returns the production routine webhook reader and verifier
// so internal/transport/http does not import internal/adapters/projectassistantwebhook.
func NewRoutineWebhookAdapter() httptransport.RoutineWebhookPort { return routineWebhookAdapter{} }

func routineWebhookLimits() projectassistantwebhook.Limits {
	return projectassistantwebhook.Limits{
		BodyBytes:            pa.MaxRoutineWebhookBodyBytes,
		DeliveryIDBytes:      pa.MaxRoutineDeliveryIDBytes,
		GitHubEventNameBytes: pa.MaxRoutineGitHubEventNameBytes,
		SecretMinBytes:       pa.MaxRoutineWebhookSecretBytes,
	}
}

func (routineWebhookAdapter) ReadBody(r io.Reader) ([]byte, error) {
	body, err := projectassistantwebhook.ReadBody(r, routineWebhookLimits())
	if err != nil {
		return nil, mapRoutineWebhookError(err)
	}
	return body, nil
}

func (routineWebhookAdapter) Receive(secret string, headers http.Header, body []byte) (app.RoutineDelivery, error) {
	in, err := projectassistantwebhook.Receive(secret, headers, body, routineWebhookLimits())
	return app.RoutineDelivery{DeliveryID: in.DeliveryID, Event: in.Event, Ignored: in.Ignored}, mapRoutineWebhookError(err)
}

func mapRoutineWebhookError(err error) error {
	if f := projectassistantwebhook.FailureOf(err); f != nil {
		switch f.Code {
		case projectassistantwebhook.Unauthorized:
			return &pa.Failure{Code: pa.ScopeDenied, Field: "routine_webhook_unauthorized"}
		case projectassistantwebhook.Invalid:
			return &pa.Failure{Code: pa.Invalid, Field: "routine_webhook_invalid"}
		case projectassistantwebhook.TooLarge:
			return &pa.Failure{Code: pa.CapacityFull, Field: "routine_webhook_body"}
		case projectassistantwebhook.LimitsInvalid:
			return &pa.Failure{Code: pa.Unsupported, Field: "routine_webhook_limits"}
		}
	}
	return err
}
