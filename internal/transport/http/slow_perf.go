package http

import (
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
)

type writeStageTiming struct {
	body    time.Duration
	receipt time.Duration
}

// SessionWriteTiming is shared with the Sessions module while receipts and
// slow-request attribution are written by the transport.
type SessionWriteTiming = writeStageTiming

func (t *writeStageTiming) AddBody(d time.Duration) { t.body += d }
func (t *writeStageTiming) Body() time.Duration     { return t.body }
func (t *writeStageTiming) Receipt() time.Duration  { return t.receipt }

func WriteGuidanceSendRefusal(w http.ResponseWriter, err error, suffix string) {
	if suffix == "" {
		writeActionRefusal(w, err)
		return
	}
	ref, ok := err.(app.Refusal)
	if !ok {
		writeRefusalAboutWithSource(w, 500, "internal", err.Error(), contract.Refusal{CodegraphSuffix: suffix}, false)
		return
	}
	writeRefusalAboutWithSource(w, actionStatus(ref.Code), ref.Code, ref.Detail, contract.Refusal{CodegraphSuffix: suffix}, refusalDetailFixed(ref))
}
