package daemon

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type startReading = session.Inventory

func (a *sessionAssembly) readForStart(ctx context.Context) startReading {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return a.host.sessionProviders().FreshReading(ctx)
}

func (a *sessionAssembly) starter(reading startReading) app.Starter {
	if svc := a.service(); svc != nil {
		return svc.PrepareStarter(reading)("")
	}
	return app.Starter{}
}

func (a *sessionAssembly) warmShells() *terminal.WarmShells {
	if svc := a.service(); svc != nil {
		return svc.WarmShells()
	}
	return terminal.NewWarmShells()
}

func (a *sessionAssembly) placeRoute(w http.ResponseWriter, r *http.Request) {
	if svc := a.service(); svc != nil {
		svc.ServePlace(w, r)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}
