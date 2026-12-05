package daemon

import (
	"github.com/sainteye/clawdline/internal/adapters/turnreport"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type turnReportAdapter struct{}

func NewTurnReportAdapter() httptransport.TurnReportPort { return turnReportAdapter{} }

func (turnReportAdapter) ReadStored(dir, id string) ([]byte, error) {
	return turnreport.ReadStored(dir, id)
}

func (turnReportAdapter) PruneStored(dir string) (int, int64, error) {
	return turnreport.PruneStored(dir, turnreport.ReportsTotalBytesLimit)
}
