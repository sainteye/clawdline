package daemon

import (
	"github.com/sainteye/clawdline/internal/adapters/projectassistantwebhook"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func newRoutineWebhookAdapter() httptransport.RoutineWebhookPort {
	return projectassistantwebhook.RoutinePort{}
}
