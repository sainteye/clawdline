package workv2

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
)

// Routes binds the /v1/work/v2/ HTTP surface to host-supplied endpoint handlers
// and refusal writers so this subpackage stays free of adapter imports.
type Routes struct {
	RoutePath        func(*http.Request) string
	WriteRefusal     func(w http.ResponseWriter, status int, code, detail string)
	WriteRawRefusal  func(w http.ResponseWriter, status int, code, detail string)
	WriteNoSuchRoute func(w http.ResponseWriter, r *http.Request)
	MarkRefusalCode  func(w http.ResponseWriter, code string)
	FixedRefusalKey  func(detail string) string

	List               func(w http.ResponseWriter, r *http.Request)
	Create             func(w http.ResponseWriter, r *http.Request)
	ReferenceImage     func(w http.ResponseWriter, r *http.Request, id string)
	Item               func(w http.ResponseWriter, r *http.Request, id string)
	Edit               func(w http.ResponseWriter, r *http.Request, id string, person bool)
	GateExport         func(w http.ResponseWriter, r *http.Request, id string)
	GatePurge          func(w http.ResponseWriter, r *http.Request, id string)
	GateDecision       func(w http.ResponseWriter, r *http.Request, id string, person bool)
	AddImage           func(w http.ResponseWriter, r *http.Request, id string)
	DeleteImage        func(w http.ResponseWriter, r *http.Request, itemID, imageID string)
	Seen               func(w http.ResponseWriter, r *http.Request, id string)
	PersonaSuggestion  func(w http.ResponseWriter, r *http.Request, id string)
	PersonAction       func(w http.ResponseWriter, r *http.Request, id, action string)
	SessionTodos       func(w http.ResponseWriter, r *http.Request, parts []string)
	HumanInterventions func(w http.ResponseWriter, r *http.Request, parts []string)
	Agent              func(w http.ResponseWriter, r *http.Request, parts []string)
	Proposals          func(w http.ResponseWriter, r *http.Request)
	ResolveProposal    func(w http.ResponseWriter, r *http.Request, id, decision string)
	Reset              func(w http.ResponseWriter, r *http.Request)
}

// Handler serves /v1/work/v2/ behind the host's existing auth gate.
type Handler struct {
	routes Routes
}

// New constructs a Work v2 HTTP handler.
func New(routes Routes) *Handler {
	return &Handler{routes: routes}
}

// IsWorkID reports whether s matches the lowercase UUID grammar for work ids.
func IsWorkID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
	}
	return true
}

func (h *Handler) routePath(r *http.Request) string {
	if h.routes.RoutePath != nil {
		return h.routes.RoutePath(r)
	}
	cleaned := path.Clean("/" + r.URL.EscapedPath())
	if strings.HasSuffix(r.URL.EscapedPath(), "/") && cleaned != "/" {
		cleaned += "/"
	}
	return cleaned
}

func (h *Handler) writeRefusal(w http.ResponseWriter, status int, code, detail string) {
	if h.routes.WriteRefusal != nil {
		h.routes.WriteRefusal(w, status, code, detail)
		return
	}
	writeFallbackRefusal(w, status, code, detail)
}

func (h *Handler) writeRawRefusal(w http.ResponseWriter, status int, code, detail string) {
	if h.routes.WriteRawRefusal != nil {
		h.routes.WriteRawRefusal(w, status, code, detail)
		return
	}
	writeFallbackRefusal(w, status, code, detail)
}

func (h *Handler) writeNoSuchRoute(w http.ResponseWriter, r *http.Request) {
	if h.routes.WriteNoSuchRoute != nil {
		h.routes.WriteNoSuchRoute(w, r)
		return
	}
	writeFallbackRefusal(w, http.StatusNotImplemented, "not_implemented", "No such route.")
}

func (h *Handler) invokeOrNotImplemented(w http.ResponseWriter, r *http.Request, fn func(http.ResponseWriter, *http.Request)) {
	if fn == nil {
		h.writeNoSuchRoute(w, r)
		return
	}
	fn(w, r)
}

func writeFallbackRefusal(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(contract.Refusal{Error: code, Detail: detail})
}

// ServeHTTP dispatches /v1/work/v2/ requests to the matching handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(h.routePath(r), "/v1/work/v2/"), "/")
	parts := strings.Split(rest, "/")
	switch {
	case rest == "items":
		if r.Method == http.MethodGet {
			h.invokeOrNotImplemented(w, r, h.routes.List)
		} else if r.Method == http.MethodPost {
			h.invokeOrNotImplemented(w, r, h.routes.Create)
		} else {
			h.writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Items are read with GET and created with POST.")
		}
	case len(parts) == 2 && parts[0] == "images" && IsWorkID(parts[1]):
		if h.routes.ReferenceImage == nil {
			h.writeNoSuchRoute(w, r)
		} else {
			h.routes.ReferenceImage(w, r, parts[1])
		}
	case len(parts) == 2 && parts[0] == "items" && IsWorkID(parts[1]):
		if r.Method == http.MethodGet {
			if h.routes.Item == nil {
				h.writeNoSuchRoute(w, r)
			} else {
				h.routes.Item(w, r, parts[1])
			}
		} else if r.Method == http.MethodPatch {
			if h.routes.Edit == nil {
				h.writeNoSuchRoute(w, r)
			} else {
				h.routes.Edit(w, r, parts[1], true)
			}
		} else {
			h.writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "An item is read with GET and edited with PATCH.")
		}
	case len(parts) == 3 && parts[0] == "items" && IsWorkID(parts[1]):
		switch parts[2] {
		case "gate-export":
			if h.routes.GateExport == nil {
				h.writeNoSuchRoute(w, r)
			} else {
				h.routes.GateExport(w, r, parts[1])
			}
		case "gate-purge":
			if h.routes.GatePurge == nil {
				h.writeNoSuchRoute(w, r)
			} else {
				h.routes.GatePurge(w, r, parts[1])
			}
		case "gate-decision":
			if h.routes.GateDecision == nil {
				h.writeNoSuchRoute(w, r)
			} else {
				h.routes.GateDecision(w, r, parts[1], true)
			}
		case "images":
			if h.routes.AddImage == nil {
				h.writeNoSuchRoute(w, r)
			} else {
				h.routes.AddImage(w, r, parts[1])
			}
		case "seen":
			if h.routes.Seen == nil {
				h.writeNoSuchRoute(w, r)
			} else {
				h.routes.Seen(w, r, parts[1])
			}
		case "persona-suggestion":
			if h.routes.PersonaSuggestion == nil {
				h.writeNoSuchRoute(w, r)
			} else {
				h.routes.PersonaSuggestion(w, r, parts[1])
			}
		default:
			if h.routes.PersonAction == nil {
				h.writeNoSuchRoute(w, r)
			} else {
				h.routes.PersonAction(w, r, parts[1], parts[2])
			}
		}
	case len(parts) == 4 && parts[0] == "items" && IsWorkID(parts[1]) && parts[2] == "images" && IsWorkID(parts[3]):
		if h.routes.DeleteImage == nil {
			h.writeNoSuchRoute(w, r)
		} else {
			h.routes.DeleteImage(w, r, parts[1], parts[3])
		}
	case len(parts) >= 2 && parts[0] == "session-todos":
		if h.routes.SessionTodos == nil {
			h.writeNoSuchRoute(w, r)
		} else {
			h.routes.SessionTodos(w, r, parts[1:])
		}
	case len(parts) >= 2 && parts[0] == "human-interventions":
		if h.routes.HumanInterventions == nil {
			h.writeNoSuchRoute(w, r)
		} else {
			h.routes.HumanInterventions(w, r, parts[1:])
		}
	case len(parts) >= 2 && parts[0] == "agent":
		if h.routes.Agent == nil {
			h.writeNoSuchRoute(w, r)
		} else {
			h.routes.Agent(w, r, parts[1:])
		}
	case rest == "proposals":
		h.invokeOrNotImplemented(w, r, h.routes.Proposals)
	case len(parts) == 3 && parts[0] == "proposals":
		if h.routes.ResolveProposal == nil {
			h.writeNoSuchRoute(w, r)
		} else {
			h.routes.ResolveProposal(w, r, parts[1], parts[2])
		}
	case rest == "reset":
		h.invokeOrNotImplemented(w, r, h.routes.Reset)
	default:
		h.writeNoSuchRoute(w, r)
	}
}

// WriteError maps an *app.WorkError or storage failure to the standard HTTP refusal.
func (h *Handler) WriteError(w http.ResponseWriter, err error) {
	var we *app.WorkError
	if errors.As(err, &we) {
		if len(we.Fields) > 0 {
			if h.routes.MarkRefusalCode != nil {
				h.routes.MarkRefusalCode(w, we.Code)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(we.Status)
			_ = json.NewEncoder(w).Encode(struct {
				contract.Refusal
				Fields []string `json:"fields"`
			}{contract.Refusal{Error: we.Code, Detail: we.Message}, we.Fields})
			return
		}
		if we.RawMessage {
			h.writeRawRefusal(w, we.Status, we.Code, we.Message)
		} else {
			h.writeRefusal(w, we.Status, we.Code, we.Message)
		}
		return
	}
	h.writeRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The work system could not complete that operation.")
}

// AssignmentErrorWire formats an assignment error for wire payloads.
func (h *Handler) AssignmentErrorWire(err error) map[string]string {
	code, message := "assignment_failed", err.Error()
	key := ""
	var workErr *app.WorkError
	if errors.As(err, &workErr) {
		code, message = workErr.Code, workErr.Message
		if !workErr.RawMessage && h.routes.FixedRefusalKey != nil {
			key = h.routes.FixedRefusalKey(message)
		}
	}
	result := map[string]string{"code": code, "message": message}
	if key != "" {
		result["detail_key"] = key
	}
	return result
}

// ReadBodyAtMost enforces the body size limit, rejects unknown fields, and
// refuses negative expected_version values.
func (h *Handler) ReadBodyAtMost(w http.ResponseWriter, r *http.Request, into any, limit int64, message string) ([]byte, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		h.writeRefusal(w, http.StatusRequestEntityTooLarge, "body_too_large", message)
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		msg := "The body is not a valid work-system request."
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			msg = "The body is not a valid work-system request: this route does not take the field " + field + "."
			h.writeRawRefusal(w, http.StatusBadRequest, "invalid_request", msg)
			return nil, false
		}
		h.writeRefusal(w, http.StatusBadRequest, "invalid_request", msg)
		return nil, false
	}
	var version struct {
		ExpectedVersion *int64 `json:"expected_version"`
	}
	if json.Unmarshal(raw, &version) == nil && version.ExpectedVersion != nil && *version.ExpectedVersion < 0 {
		h.writeRefusal(w, http.StatusBadRequest, "invalid_request",
			"The body is not a valid work-system request: expected_version is a positive version, or omitted on an Agent route.")
		return nil, false
	}
	return raw, true
}
