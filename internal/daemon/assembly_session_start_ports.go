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

func (part *sessionAssembly) readForStart(ctx context.Context) startReading {
	s := part.server
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return s.freshReading(ctx)
}

func (*sessionAssembly) startReadingFrom(inv session.Inventory) startReading {
	return inv
}

func (part *sessionAssembly) starter(reading startReading) app.Starter {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		return svc.PrepareStarter(reading)("")
	}
	return app.Starter{}
}

func (part *sessionAssembly) warmShells() *terminal.WarmShells {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		return svc.WarmShells()
	}
	return terminal.NewWarmShells()
}

func (part *sessionAssembly) placeRoute(w http.ResponseWriter, r *http.Request) {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		svc.ServePlace(w, r)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}
