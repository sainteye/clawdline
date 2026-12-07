package orchestrator

import "github.com/sainteye/clawdline/internal/app/orchestrator/model"

type Refusal = model.Refusal

var (
	refuse           = model.Refuse
	refuseWith       = model.RefuseWith
	refuseRaw        = model.RefuseRaw
	refuseRawWith    = model.RefuseRawWith
	notFoundTask     = model.NotFoundTask
	isNotFound       = model.IsNotFound
	badSecret        = model.BadSecret
	storeError       = model.StoreError
	storeUnavailable = model.StoreUnavailable
)
