package dispatchsvc

import (
	"github.com/sainteye/clawdline/internal/domain/work"
)

type coordinationMaintenance interface {
	OwnerLiveness(conversation string, assistant string) work.Liveness
}
