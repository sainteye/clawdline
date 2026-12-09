package orchestratorhttp

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// This adapter is machine-authenticated only. A future Bot adapter must
// construct a project-limited Inspect/Reclaim scope from its own live grant;
// it must not receive this token or accept a scope from a request body.
func (s *Service) taskResourcesRoute(w http.ResponseWriter, r *http.Request) {
	if !machineOnly(w, r) {
		return
	}
	broker := s.broker()
	service := broker.Ledger.Resources.Managed
	if service == nil {
		httptransport.WriteRefusal(w, 503, "resource_service_unavailable", "Managed resource service is unavailable.")
		return
	}
	scope := taskresources.Scope{Actor: "machine", AllProjects: true, Inspect: true, Reclaim: true, Publish: true, Unpin: true}
	path := strings.TrimSuffix(httptransport.RoutePath(r), "/")
	caller := "resources.inspect"
	switch strings.TrimPrefix(path, "/v1/orchestrator/resources/") {
	case "admit":
		caller = "resources.admit"
	case "allocate":
		caller = "resources.allocate"
	case "publish":
		caller = "resources.publish"
	}
	r = r.WithContext(taskresources.WithCaller(r.Context(), caller, ""))
	respond := func(v any, err error) { writeResourceResult(w, r, v, err) }
	if path == "/v1/orchestrator/resources" && r.Method == http.MethodGet {
		limit := taskresource.PageRowsLimit
		if n := r.URL.Query().Get("limit"); n != "" {
			v, err := strconv.Atoi(n)
			if err != nil {
				httptransport.WriteRefusal(w, 400, "resource_page_size_invalid", "Invalid resource page size.")
				return
			}
			limit = v
		}
		out, err := service.Inventory(r.Context(), scope, r.URL.Query().Get("after"), limit)
		respond(out, err)
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	switch strings.TrimPrefix(path, "/v1/orchestrator/resources/") {
	case "use-go":
		var body struct {
			Callback string `json:"callback_task_id"`
		}
		if !daemonports.DecodeClosed(w, r, &body, "callback_task_id") {
			return
		}
		out, err := broker.UseCallbackGoCache(r.Context(), body.Callback)
		if _, ok := err.(model.Refusal); ok {
			daemonports.WriteBrokerError(w, err)
			return
		}
		respond(out, err)
	case "allocate":
		var body struct {
			Kind  string             `json:"owner_kind"`
			Owner string             `json:"owner_id"`
			Class taskresource.Class `json:"class"`
		}
		if !daemonports.DecodeClosed(w, r, &body, "owner_kind", "owner_id", "class") {
			return
		}
		if err := broker.ResourceService().AdmitHeavy(r.Context()); err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		out, err := service.Allocate(r.Context(), scope, body.Kind, body.Owner, body.Class)
		respond(out, err)
	case "plan":
		var body struct {
			IDs []string `json:"resources"`
		}
		if !daemonports.DecodeClosed(w, r, &body, "resources") {
			return
		}
		out, err := service.Plan(r.Context(), scope, body.IDs)
		respond(out, err)
	case "apply":
		var body struct {
			Plan      taskresources.Plan `json:"plan"`
			Execution string             `json:"execution"`
		}
		if !daemonports.DecodeClosed(w, r, &body, "plan", "execution") {
			return
		}
		out, err := service.Apply(r.Context(), scope, body.Plan, body.Execution)
		respond(out, err)
	case "publish":
		var body struct {
			ID string `json:"resource"`
		}
		if !daemonports.DecodeClosed(w, r, &body, "resource") {
			return
		}
		out, err := service.Seal(r.Context(), scope, body.ID)
		respond(out, err)
	case "pin":
		var body struct {
			ID     string `json:"resource"`
			Pinned *bool  `json:"pinned"`
		}
		if !daemonports.DecodeClosed(w, r, &body, "resource", "pinned") {
			return
		}
		if body.Pinned == nil {
			httptransport.WriteRefusal(w, 400, "resource_protection_invalid", "Specify pinned explicitly.")
			return
		}
		out, err := service.Pin(r.Context(), scope, body.ID, *body.Pinned)
		respond(out, err)
	case "measure":
		var body struct{}
		if !daemonports.DecodeClosed(w, r, &body) {
			return
		}
		out, err := service.Measure(r.Context())
		respond(out, err)
	case "admit":
		var body struct{}
		if !daemonports.DecodeClosed(w, r, &body) {
			return
		}
		err := broker.ResourceService().AdmitHeavy(r.Context())
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.TaskResourceAdmission{Admitted: true})
	default:
		httptransport.WriteNoSuchRoute(w, r)
	}
}

func writeResourceResult(w http.ResponseWriter, r *http.Request, v any, err error) {
	if err != nil {
		var failure taskresources.Failure
		if errors.As(err, &failure) {
			diagnostic := failure.WithContext(r.Context(), "resource.operation", "").Diagnostic()
			httptransport.WriteBrokerRefusal(w, model.Refusal{Status: 409, Code: failure.Code, Message: "Resource operation refused; inspect the reason and preserved data before retrying.", Extra: diagnostic.Fields()})
			return
		}
		httptransport.WriteRefusal(w, 409, err.Error(), "Resource operation refused; inspect the reason and preserved data before retrying.")
		return
	}
	switch v.(type) {
	case taskresources.Page:
		var out contract.TaskResourcePage
		recast(v, &out)
		httptransport.WriteJSON(w, out)
	case taskresources.Allocation:
		var out contract.TaskResourceAllocation
		recast(v, &out)
		httptransport.WriteJSON(w, out)
	case taskresources.Plan:
		var out contract.TaskResourcePlan
		recast(v, &out)
		httptransport.WriteJSON(w, out)
	case taskresources.Result:
		var out contract.TaskResourceResult
		recast(v, &out)
		httptransport.WriteJSON(w, out)
	case taskresource.Resource:
		var out contract.TaskResourceResource
		recast(v, &out)
		httptransport.WriteJSON(w, out)
	case taskresource.Usage:
		var out contract.TaskResourceUsage
		recast(v, &out)
		httptransport.WriteJSON(w, out)
	default:
		httptransport.WriteRefusal(w, 500, "resource_contract_unknown", "Resource response contract is unavailable.")
	}
}
