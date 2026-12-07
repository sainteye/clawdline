package http

import (
	"context"
	"encoding/json"
	"net/http"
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

// RefusalMetricsRuntime returns the live refusal recorder, if started.
func (s *Server) RefusalMetricsRuntime() *refusalmetrics.Runtime {
	return s.routeStatsTable().refusals.Load()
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

func gateAuditCaller(r *http.Request, machine, machineTokenOK bool, verdict auth.Verdict, taskSecretAllowed bool) string {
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
	if taskSecretAllowed {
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
