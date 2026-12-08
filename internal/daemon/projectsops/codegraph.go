package projectsops

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The machine switch is checked before resolving a directory or reading an index.
func (s *Service) codegraphAdmission(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, 405, "method_not_allowed", "GET or POST only")
		return false
	}
	if r.URL.RawQuery != "" {
		httptransport.WriteRefusal(w, 400, "bad_request", "CodeGraph takes no query fields.")
		return false
	}
	cg := s.codegraphBuilds()
	if cg == nil {
		httptransport.WriteRefusal(w, 503, "codegraph_unavailable", "The graph could not be checked. Try again.")
		return false
	}
	if r.Method == http.MethodPost {
		if !httptransport.MaySend(r) || httptransport.ActorOf(r) == "" {
			httptransport.WriteRefusal(w, 403, "forbidden", "Building an index needs send access to this machine.")
			return false
		}
		key := r.Header.Get("Idempotency-Key")
		if key == "" || len(key) > usagestore.AntigravityConsentIdentityBytesLimit || strings.ContainsFunc(key, func(c rune) bool { return c < 33 || c > 126 }) {
			httptransport.WriteRefusal(w, 400, "bad_request", "An index build needs a visible ASCII Idempotency-Key of at most 128 bytes.")
			return false
		}
		limit := cg.BuildBodyBytesLimit()
		body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		var input map[string]any
		if err != nil || int64(len(body)) > limit || json.Unmarshal(body, &input) != nil || input == nil || len(input) != 0 {
			httptransport.WriteRefusal(w, 400, "bad_request", "An index build accepts only an empty JSON object.")
			return false
		}
		r.Body = io.NopCloser(bytes.NewReader([]byte("{}")))
	} else if r.Body != nil {
		probe, err := io.ReadAll(io.LimitReader(r.Body, 1))
		if err != nil || len(probe) > 0 {
			httptransport.WriteRefusal(w, 400, "bad_request", "A CodeGraph read takes no body.")
			return false
		}
	}
	values, err := daemonports.SettingsFile(s.stateDir).Read()
	if err != nil {
		daemonports.WriteSettingsFailure(w, daemonports.SettingsFile(s.stateDir), err)
		return false
	}
	enabled, _ := values.Bool("codegraph_enabled")
	if !enabled {
		httptransport.WriteRefusal(w, 403, "codegraph_disabled", "Enable CodeGraph in this machine's integration settings to view a graph.")
		return false
	}
	return true
}

func (s *Service) projectCodeGraphRoute(w http.ResponseWriter, r *http.Request, place string) {
	if !s.codegraphAdmission(w, r) {
		return
	}
	project, found := s.runtime.Project(r.Context(), place)
	if !found {
		httptransport.WriteRefusal(w, 404, "project_not_found", "Choose a Project that this machine currently lists.")
		return
	}
	s.codegraphResponse(w, r, project.Path)
}

func (s *Service) sessionCodeGraphRoute(w http.ResponseWriter, r *http.Request, id string) {
	if !s.codegraphAdmission(w, r) {
		return
	}
	item, err := s.runtime.FindSessionForRead(r.Context(), id)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	if item.CWD == "" {
		httptransport.WriteRefusal(w, 404, "codegraph_directory_missing", "This Session has no local working directory.")
		return
	}
	if !s.runtime.AdmitPinnedTarget(w, r, id) {
		return
	}
	s.codegraphResponse(w, r, item.CWD)
}

func (s *Service) codegraphEnabled() bool {
	values, err := daemonports.SettingsFile(s.stateDir).Read()
	enabled, _ := values.Bool("codegraph_enabled")
	return err == nil && enabled
}

func (s *Service) codegraphBuilds() CodeGraphPort {
	s.codegraphMu.Lock()
	defer s.codegraphMu.Unlock()
	if s.codegraphPort == nil && s.codegraphFactory != nil {
		s.codegraphPort = s.codegraphFactory(s.codegraphEnabled)
	}
	return s.codegraphPort
}

func (s *Service) StopCodeGraph(ctx context.Context) error {
	cg := s.codegraphBuilds()
	if cg == nil {
		return nil
	}
	return cg.Close(ctx)
}

func (s *Service) codegraphResponse(w http.ResponseWriter, r *http.Request, root string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		s.writeCodeGraphView(w, r, root)
		return
	}
	cg := s.codegraphBuilds()
	if cg == nil {
		httptransport.WriteRefusal(w, 503, "codegraph_unavailable", "The graph could not be checked. Try again.")
		return
	}
	// Durable HTTP acceptance receipts prevent a lost answer or daemon restart
	// from running the same command again. Current progress is always a GET.
	key := httptransport.RequestDigest([]byte(httptransport.RoutePath(r)), []byte(r.Header.Get("Idempotency-Key")))
	daemonports.WriteReceipted(s.runtime.Store.Tasks.Receipts, w, r, receipt.Key{Scope: httptransport.ScopePlaces, Actor: httptransport.ActorOf(r), Key: key}, httptransport.RequestDigest([]byte(r.Method), []byte(httptransport.RoutePath(r)), []byte("{}")),
		func(status int) bool { return status != 429 && status != 503 }, func(w http.ResponseWriter) {
			out, err := cg.Start(root, key)
			if err != nil {
				code := "failed"
				if c, ok := cg.ErrorCode(err); ok {
					code = c
				}
				status := 409
				if code == "busy" || code == "history_full" {
					status = 429
				}
				if code == "disabled" {
					status = 403
				}
				if code == "unavailable" {
					status = 503
				}
				httptransport.WriteRefusal(w, status, "codegraph_"+code, "The local index build was not started. Read its status before retrying.")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(out)
		})
}

func (s *Service) writeCodeGraphView(w http.ResponseWriter, r *http.Request, root string) {
	cg := s.codegraphBuilds()
	if cg == nil {
		httptransport.WriteRefusal(w, 503, "codegraph_unavailable", "The graph could not be checked. Try again.")
		return
	}
	view, err := cg.View(r.Context(), root)
	if err != nil {
		httptransport.WriteRefusal(w, 503, "codegraph_unavailable", "The graph could not be checked. Try again.")
		return
	}
	// Recheck after scanning, so an off switch during the read does not publish data.
	values, err := daemonports.SettingsFile(s.stateDir).Read()
	enabled, _ := values.Bool("codegraph_enabled")
	if err != nil || !enabled {
		httptransport.WriteRefusal(w, 403, "codegraph_disabled", "CodeGraph is disabled or its setting is unavailable.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, view)
}

// This route is deliberately local-orchestrator-only. Cloud and device tokens
// cannot supply filesystem roots or invoke the native query service.
func (s *Service) codegraphQueryRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, 403, "forbidden", "Only this machine may query a local code index.")
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, 405, "method_not_allowed", "POST only")
		return
	}
	if !s.codegraphEnabled() {
		httptransport.WriteRefusal(w, 403, "codegraph_disabled", "CodeGraph is disabled or its setting is unavailable.")
		return
	}
	if r.URL.RawQuery != "" {
		httptransport.WriteRefusal(w, 400, "bad_request", "A local code query takes no URL query fields.")
		return
	}
	cg := s.codegraphBuilds()
	if cg == nil {
		httptransport.WriteRefusal(w, 503, "codegraph_unavailable", "The graph could not be checked. Try again.")
		return
	}
	var in struct {
		Directory string `json:"directory"`
		Query     string `json:"query"`
	}
	bodyLimit := cg.QueryBodyBytesLimit()
	raw, readErr := io.ReadAll(io.LimitReader(r.Body, bodyLimit+1))
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if readErr != nil || int64(len(raw)) > bodyLimit || decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || !filepath.IsAbs(in.Directory) || len(in.Query) == 0 || len(in.Query) > cg.QueryBytesLimit() {
		httptransport.WriteRefusal(w, 400, "bad_request", "A local code query needs an absolute directory and a bounded question.")
		return
	}
	answer, err := cg.Query(r.Context(), in.Directory, in.Query)
	if err != nil {
		code := "unavailable"
		if c, ok := cg.ErrorCode(err); ok {
			code = c
		}
		httptransport.WriteRefusal(w, 409, "codegraph_"+code, "The local code query was refused. Use current source search or refresh the index.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, answer)
}
