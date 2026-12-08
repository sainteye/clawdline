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

func readForStart(s *Server, ctx context.Context) startReading {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return s.freshReading(ctx)
}

func starter(s *Server, reading startReading) app.Starter {
	if svc := s.sessionService(); svc != nil {
		return svc.PrepareStarter(reading)("")
	}
	return app.Starter{}
}

func warmShells(s *Server) *terminal.WarmShells {
	if svc := s.sessionService(); svc != nil {
		return svc.WarmShells()
	}
	return terminal.NewWarmShells()
}

func placeRoute(s *Server, w http.ResponseWriter, r *http.Request) {
	if svc := s.sessionService(); svc != nil {
		svc.ServePlace(w, r)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}
