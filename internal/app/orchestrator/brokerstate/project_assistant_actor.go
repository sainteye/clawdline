package brokerstate

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type AssistantOwner = model.AssistantOwner

type AssistantAdmission struct {
	Record             Record
	Actor              pa.AssistantExecutionActor
	Request            pa.WorkRequest
	ReturnOnAcceptance bool
}

func SameAssistantOwner(a, b *AssistantOwner) bool {
	// The display name and appearance are recorded at first admission and
	// play no part in deciding whether a retry belongs to the same owner.
	return a != nil && b != nil && a.Fence == b.Fence && a.TurnID == b.TurnID &&
		a.Command == b.Command && a.RequestHash == b.RequestHash && a.TargetProject == b.TargetProject
}
