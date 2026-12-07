package brokerstate

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

type Refusal = model.Refusal

var (
	Refuse           = model.Refuse
	RefuseWith       = model.RefuseWith
	RefuseRaw        = model.RefuseRaw
	RefuseRawWith    = model.RefuseRawWith
	notFoundTask     = model.NotFoundTask
	IsNotFound       = model.IsNotFound
	badSecret        = model.BadSecret
	StoreError       = model.StoreError
	storeUnavailable = model.StoreUnavailable
)
