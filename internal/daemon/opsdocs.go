package daemon

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/opsdocs"
	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// OpsDocsAdapter adapts internal/adapters/opsdocs to httptransport.OpsDocsPort.
type OpsDocsAdapter struct {
	prober *opsdocs.Prober
}

func NewOpsDocsFactory() func(token func(context.Context) string) httptransport.OpsDocsPort {
	return func(token func(context.Context) string) httptransport.OpsDocsPort {
		return &OpsDocsAdapter{
			prober: &opsdocs.Prober{
				Client: &http.Client{Timeout: opsdocs.GitHubProbeMillisecondsLimit * time.Millisecond},
				Token:  token,
			},
		}
	}
}

func (a *OpsDocsAdapter) Setup(ctx context.Context, key string) contract.OpsSetup {
	return opsdocs.Setup(ctx, key)
}

func (a *OpsDocsAdapter) Probe(ctx context.Context, key string, setup *contract.OpsSetup) {
	a.prober.Probe(ctx, key, setup)
}

func (a *OpsDocsAdapter) SetExcluded(ctx context.Context, key string, exclude bool) error {
	return opsdocs.SetExcluded(ctx, key, exclude)
}

func (a *OpsDocsAdapter) IsNoRepository(err error) bool {
	return err == opsdocs.ErrNoRepository
}

func (a *OpsDocsAdapter) Cached() int {
	return a.prober.Cached()
}
