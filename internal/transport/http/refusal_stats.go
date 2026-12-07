package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
	"github.com/sainteye/clawdline/internal/transport/cloud"
)

// StartRefusalMetrics starts owner-local SQLite recording of permission denials
// and error codes without blocking startup. Nothing here is uploaded to Cloud.
func (s *Server) StartRefusalMetrics(ctx context.Context) func() {
	rt := refusalmetrics.New(refusalmetrics.Options{
		Dir:       s.cfg.Dir,
		Build:     s.version,
		Limit:     func(name string) int64 { return CapacityLimit("diagnostics.refusal_" + name) },
		OpenStore: s.refusalMetricsStore,
	})
	s.routeStatsTable().refusals.Store(rt)
	unregisterMCP := func() {}
	if s.projectAssistants.acpPort != nil {
		unregisterMCP = s.projectAssistants.acpPort.RegisterToolRefusalObserver(func(botID, tool, code, field string) {
			rt.Record(refusalmetrics.Event{
				Source:  refusalmetrics.SourceBotTool,
				Code:    code,
				Target:  tool,
				Caller:  "bot",
				Rule:    field,
				Subject: botID,
			})
		})
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			unregisterMCP()
			deadline, cancel := context.WithTimeout(context.Background(), refusalmetrics.MaxQuerySeconds*time.Second)
			defer cancel()
			_ = rt.Close(deadline)
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			stop()
		case <-rt.Done():
		}
	}()
	return stop
}

// RecordCloudRefusal records a Cloud-layer refusal that did not come from a
// local HTTP handler (avoiding double counting with countRoutes).
func (s *Server) RecordCloudRefusal(status int, code, operation, layer, field string) {
	rt := s.routeStatsTable().refusals.Load()
	if rt == nil {
		return
	}
	target := "cloud:" + operation
	if operation == "" {
		target = "cloud:unknown"
	}
	rule := field
	if rule == "" {
		rule = layer
	}
	rt.Record(refusalmetrics.Event{
		Source: refusalmetrics.SourceCloud,
		Status: status,
		Code:   code,
		Target: target,
		Caller: "cloud",
		Rule:   rule,
	})
}

func (s *Server) refusalStatsRefusal(w http.ResponseWriter, status int, code, en, zh string) {
	if s.productLanguage() == "zh-Hant" {
		en = zh
	}
	writeRawRefusal(w, status, code, en)
}

func (s *Server) refusalStatsRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if cloud.ViaCloud(r.Context()) && cloud.CloudViewerOf(r.Context()) == "" {
		s.refusalStatsRefusal(w, 403, "refusal_stats_owner_local",
			"Refusal statistics require a paired reader of this machine.",
			"權限與錯誤統計僅供這台機器已配對且可讀取的裝置查看。")
		return
	}
	a := accessOf(r)
	if !a.verdict.Allowed || !a.verdict.Caps.Has(auth.Read) {
		s.refusalStatsRefusal(w, 403, "forbidden",
			"A paired device with read permission is required.",
			"需要具有讀取權限的配對裝置。")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		s.refusalStatsRefusal(w, 405, "bad_request",
			"Refusal statistics are read with GET.",
			"請使用 GET 讀取權限與錯誤統計。")
		return
	}
	rt := s.routeStatsTable().refusals.Load()
	if rt == nil {
		s.refusalStatsRefusal(w, 503, "refusal_stats_unavailable",
			"Refusal statistics are unavailable in this daemon.",
			"這個 daemon 目前未啟用權限與錯誤統計。")
		return
	}
	if len(r.URL.RawQuery) > refusalmetrics.MaxTargetBytes {
		s.badRefusalStatsQuery(w)
		return
	}
	filter, err := parseRefusalStatsQuery(r, int(rt.Limit("query_rows")))
	if err != nil {
		s.badRefusalStatsQuery(w)
		return
	}
	deadline := time.Now().Add(time.Duration(rt.Limit("query_seconds")) * time.Second)
	if at, ok := r.Context().Deadline(); ok && at.Before(deadline) {
		deadline = at
	}
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(deadline)
	defer controller.SetWriteDeadline(time.Time{})

	summary, err := rt.Query(r.Context(), filter)
	if err != nil {
		if errors.Is(err, refusalmetrics.ErrQuery) {
			s.badRefusalStatsQuery(w)
			return
		}
		s.refusalStatsRefusal(w, 503, "refusal_stats_unavailable",
			"Refusal statistics are temporarily unavailable; retry later.",
			"權限與錯誤統計暫時無法讀取，請稍後再試。")
		return
	}
	payload, err := json.Marshal(summary)
	if err != nil || int64(len(payload)) > rt.Limit("query_bytes") || r.Context().Err() != nil {
		s.refusalStatsRefusal(w, 503, "refusal_stats_unavailable",
			"Refusal statistics are temporarily unavailable; retry later.",
			"權限與錯誤統計暫時無法讀取，請稍後再試。")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(200)
	if r.Method == http.MethodGet {
		_, _ = w.Write(payload)
	}
}

func parseRefusalStatsQuery(r *http.Request, maxRecent int) (refusalmetrics.Filter, error) {
	out := refusalmetrics.Filter{Hours: 24, RecentLimit: 50}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return out, err
	}
	for k, v := range values {
		if (k != "hours" && k != "source" && k != "kind" && k != "recent_limit") || len(v) != 1 {
			return out, refusalmetrics.ErrQuery
		}
	}
	if v := values.Get("hours"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || !refusalmetrics.ValidHours(n) {
			return out, refusalmetrics.ErrQuery
		}
		out.Hours = n
	}
	if v := values.Get("source"); v != "" {
		switch v {
		case refusalmetrics.SourceHTTP, refusalmetrics.SourceBotTool, refusalmetrics.SourceCloud:
			out.Source = v
		default:
			return out, refusalmetrics.ErrQuery
		}
	}
	if v := values.Get("kind"); v != "" {
		switch v {
		case refusalmetrics.KindPermissionDenied, refusalmetrics.KindError:
			out.Kind = v
		default:
			return out, refusalmetrics.ErrQuery
		}
	}
	if v := values.Get("recent_limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxRecent {
			return out, refusalmetrics.ErrQuery
		}
		out.RecentLimit = n
	}
	return out, nil
}

func (s *Server) badRefusalStatsQuery(w http.ResponseWriter) {
	s.refusalStatsRefusal(w, 400, "refusal_stats_bad_query",
		"Use hours=1, 6, 24, 168 or 720, optional source/kind, and recent_limit 1..200.",
		"請使用 hours=1、6、24、168 或 720，選填 source／kind 與 recent_limit（1～200）。")
}

// extractRefusalCode pulls a machine-readable refusal/error code out of a
// stored JSON error payload (such as a replayed idempotency receipt).
func extractRefusalCode(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var env struct {
		Error json.RawMessage `json:"error"`
		Code  string          `json:"code"`
	}
	if json.Unmarshal(body, &env) != nil {
		return ""
	}
	if env.Code != "" {
		return env.Code
	}
	if len(env.Error) == 0 {
		return ""
	}
	var str string
	if json.Unmarshal(env.Error, &str) == nil && str != "" {
		return str
	}
	var obj struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(env.Error, &obj) == nil && obj.Code != "" {
		return obj.Code
	}
	return ""
}

func gateAuditCaller(r *http.Request, machine, machineTokenOK bool, verdict auth.Verdict, p string) string {
	if cloud.ViaCloud(r.Context()) {
		return callerCloud
	}
	if machine || machineTokenOK {
		return "orchestrator"
	}
	if verdict.Allowed {
		if verdict.Local {
			return callerLocal
		}
		if !verdict.Caps.Has(auth.Send) {
			return "device_readonly"
		}
		return callerDevice
	}
	if taskSecretRoute(r.Method, p) {
		return callerTask
	}
	return callerAnonymous
}

func writePolicyRule(msg string) string {
	switch {
	case strings.Contains(msg, "orchestrator token"):
		return "gate.orchestrator_only"
	case strings.Contains(msg, "Only this machine"):
		return "gate.local_only"
	case strings.Contains(msg, "read, and not") || strings.Contains(msg, "only read"):
		return "gate.write_readonly"
	default:
		return "gate.write_policy"
	}
}

func refuseGate(w http.ResponseWriter, r *http.Request, rule string, status int, code, msg string) {
	setGateRule(r, rule)
	writeAuthRefusal(w, status, code, msg)
}

func markRefusal(w http.ResponseWriter, code, rule string) {
	markRefusalCode(w, code)
	markRefusalRule(w, rule)
}
