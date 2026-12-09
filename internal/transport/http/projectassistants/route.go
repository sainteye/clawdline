// Package projectassistants owns the HTTP route parsing, strict JSON codec,
// failure mapping, and publication-fenced HTTP handler shell for
// /v1/project-assistants/ without importing any internal/adapters packages.
package projectassistants

import (
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Route identifies one parsed /v1/project-assistants/ request.
type Route struct {
	Bot    string
	Action string
	Offer  string
}

// RouteMatcher matches an extension route (such as dev servers, commands, or routines).
type RouteMatcher func(*http.Request) (Route, bool)

// SafeBotID reports whether id is safe to occupy one URL path segment.
func SafeBotID(id string) bool {
	// IDs occupy exactly one URL path segment. The display name is separate.
	// Reserve the fixed status and roster-events endpoints and reject path normalization syntax.
	if id == "" || id == "status" || id == "roster-events" || id == "." || id == ".." || !utf8.ValidString(id) || strings.ContainsAny(id, `/\`) {
		return false
	}
	return !strings.ContainsFunc(id, unicode.IsControl)
}

func defaultRoutePath(r *http.Request) string {
	cleaned := path.Clean("/" + r.URL.EscapedPath())
	if strings.HasSuffix(r.URL.EscapedPath(), "/") && cleaned != "/" {
		cleaned += "/"
	}
	return cleaned
}

func defaultDecodeSegment(s string) string {
	v, err := url.PathUnescape(s)
	if err != nil {
		return s
	}
	return v
}

// ParseRoute parses a /v1/project-assistants/ request into a Route.
func ParseRoute(
	r *http.Request,
	routePath func(*http.Request) string,
	decodeSegment func(string) string,
	libraryAction func(method string, parts []string) string,
	extra ...RouteMatcher,
) (Route, error) {
	for _, matcher := range extra {
		if matcher == nil {
			continue
		}
		if route, ok := matcher(r); ok {
			return route, nil
		}
	}
	if routePath == nil {
		routePath = defaultRoutePath
	}
	if decodeSegment == nil {
		decodeSegment = defaultDecodeSegment
	}
	const base = "/v1/project-assistants"
	p := routePath(r)
	if p == base {
		switch r.Method {
		case http.MethodGet:
			return Route{Action: "list"}, nil
		case http.MethodPost:
			return Route{Action: "create"}, nil
		}
	}
	if rest, ok := strings.CutPrefix(p, base+"/"); ok {
		parts := strings.Split(rest, "/")
		bot := decodeSegment(parts[0])
		if bot != "" {
			if parts[0] == "status" && len(parts) == 1 && r.Method == http.MethodGet {
				return Route{Action: "status"}, nil
			}
			if !SafeBotID(bot) {
				return Route{}, Failure(pa.Invalid, "bot_id")
			}
			if len(parts) == 1 {
				if r.Method == http.MethodGet {
					return Route{Bot: bot, Action: "get"}, nil
				}
				if r.Method == http.MethodPatch {
					return Route{Bot: bot, Action: "edit"}, nil
				}
			}
			if r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "artifacts" && parts[3] == "rename" {
				artifactID := decodeSegment(parts[2])
				if SafeBotID(artifactID) {
					return Route{Bot: bot, Action: "rename-artifact", Offer: artifactID}, nil
				}
			}
			if len(parts) == 2 {
				if r.Method == http.MethodGet {
					switch parts[1] {
					case "messages":
						return Route{Bot: bot, Action: "history"}, nil
					case "events", "export", "send-receipt", "view", "view-follow", "rules", "output", "output-raw", "output-thumb", "artifact-view", "artifact-asset", "input", "memory-view", "configuration", "login-profiles", "extensions", "network-settings", "handoff-card":
						return Route{Bot: bot, Action: parts[1]}, nil
					}
				}
				if r.Method == http.MethodPost {
					switch parts[1] {
					case "messages":
						return Route{Bot: bot, Action: "send"}, nil
					case "stop", "read", "observed", "viewing", "memory", "send-now", "queue-edit", "visibility", "delete", "upload", "login-profile", "login-secret", "secret-handoff", "connector-credential", "connector-secret", "network-settings", "react", "handoff-card":
						return Route{Bot: bot, Action: parts[1]}, nil
					}
				}
			}
			if libraryAction != nil {
				if action := libraryAction(r.Method, parts); action != "" {
					return Route{Bot: bot, Action: action}, nil
				}
			}
			if r.Method == http.MethodGet && len(parts) == 3 && parts[1] == "attachments" && parts[2] != "" {
				return Route{Bot: bot, Action: "attachment", Offer: decodeSegment(parts[2])}, nil
			}
			if r.Method == http.MethodPost && len(parts) == 3 && parts[1] == "rules" && parts[2] == "remove" {
				return Route{Bot: bot, Action: "rule-remove"}, nil
			}
			if r.Method == http.MethodPost && len(parts) == 3 && parts[1] == "memory" && parts[2] == "forget" {
				return Route{Bot: bot, Action: "forget"}, nil
			}
			if r.Method == http.MethodPost && len(parts) == 3 && parts[1] == "memory" && parts[2] == "dream-undo" {
				return Route{Bot: bot, Action: "dream-undo"}, nil
			}
			if r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "permissions" && parts[2] != "" && parts[3] == "answer" {
				return Route{Bot: bot, Action: "answer", Offer: decodeSegment(parts[2])}, nil
			}
		}
	}
	return Route{}, Failure(pa.Invalid, "route")
}

// Query validates that the request query contains exactly the named single-valued fields.
func Query(r *http.Request, fields ...string) (url.Values, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) != len(fields) {
		return nil, Failure(pa.Invalid, "query")
	}
	for _, field := range fields {
		if len(query[field]) != 1 {
			return nil, Failure(pa.Invalid, field)
		}
	}
	return query, nil
}

// Number parses a non-negative ASCII base-10 integer query field.
func Number(q url.Values, field string) (int64, error) {
	text := q.Get(field)
	for _, digit := range text {
		if digit < '0' || digit > '9' {
			return 0, Failure(pa.Invalid, field)
		}
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, Failure(pa.Invalid, field)
	}
	return n, nil
}
