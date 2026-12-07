package cloudhttp

import (
	"context"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"net/http"
	"time"
)

func (s *Service) cloudViewerRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	path := httptransport.RoutePath(r)
	if path == "/v1/cloud/viewer/actions" && r.Method != http.MethodPost ||
		path != "/v1/cloud/viewer/actions" && r.Method != http.MethodGet {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "bad_request")
		return
	}
	result, err := s.viewerRequest(ctx, w, r, path)
	if err != nil {
		writeViewerError(w, err)
		return
	}
	httptransport.WriteJSON(w, result)
}
