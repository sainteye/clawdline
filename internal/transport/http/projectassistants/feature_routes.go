package projectassistants

import (
	"net/http"
	"strings"
)

// ParseBotRoute recognizes the routes served by the Bot HTTP module.
func ParseBotRoute(r *http.Request, validShellID func(string) bool) (Route, error) {
	return ParseRoute(r, nil, nil, paLibraryAction, func(r *http.Request) (Route, bool) { return paServerOrCommandRoute(r, validShellID) }, paRoutineRoute)
}

func ParseGroupRoute(r *http.Request) (Route, bool) {
	rest, ok := strings.CutPrefix(defaultRoutePath(r), "/v1/project-assistants/")
	if !ok {
		return Route{}, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) == 2 {
		bot := defaultDecodeSegment(parts[0])
		if SafeBotID(bot) {
			action := ""
			if parts[1] == "team-plans" && r.Method == http.MethodGet {
				action = "team-plans"
			}
			if parts[1] == "team-answer" && r.Method == http.MethodPost {
				action = "team-answer"
			}
			if parts[1] == "team-settings" && r.Method == http.MethodPost {
				action = "team-settings"
			}
			if action != "" {
				return Route{Bot: bot, Action: action}, true
			}
		}
	}
	if len(parts) < 2 || parts[0] != "rooms" || parts[1] != "groups" {
		return Route{}, false
	}
	parts = parts[1:]
	out := Route{}
	if len(parts) == 1 {
		if r.Method == http.MethodGet {
			out.Action = "groups"
		}
		if r.Method == http.MethodPost {
			out.Action = "group-create"
		}
	}
	if len(parts) >= 2 {
		groupID := defaultDecodeSegment(parts[1])
		if SafeBotID(groupID) {
			out.Bot = groupID
			if len(parts) == 2 {
				if r.Method == http.MethodGet {
					out.Action = "group-history"
				}
				if r.Method == http.MethodPatch {
					out.Action = "group-edit"
				}
				if r.Method == http.MethodDelete {
					out.Action = "group-delete"
				}
			}
			if len(parts) == 3 && r.Method == http.MethodPost {
				if parts[2] == "messages" {
					out.Action = "group-send"
				}
				if parts[2] == "reactions" {
					out.Action = "group-react"
				}
				if parts[2] == "stop" {
					out.Action = "group-stop"
				}
			}
		}
	}
	// Reserve all paths under groups, including invalid methods; do not fall
	// through and read a Bot named groups on an invalid group request.
	if out.Action == "" {
		out.Action = "group-invalid"
	}
	return out, true
}

func paRoutineRoute(r *http.Request) (Route, bool) {
	rest, ok := strings.CutPrefix(defaultRoutePath(r), "/v1/project-assistants/")
	if !ok {
		return Route{}, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[1] != "routines" {
		return Route{}, false
	}
	bot := defaultDecodeSegment(parts[0])
	if !SafeBotID(bot) {
		return Route{}, false
	}
	out := Route{Bot: bot}
	if len(parts) == 2 {
		if r.Method == "GET" {
			out.Action = "routines"
		}
		if r.Method == "POST" {
			out.Action = "routine-save"
		}
	}
	if len(parts) >= 3 {
		offer := defaultDecodeSegment(parts[2])
		if SafeBotID(offer) {
			out.Offer = offer
			if len(parts) == 3 && parts[2] == "preview" && r.Method == "GET" {
				out.Action = "routine-preview"
			}
			if len(parts) == 4 && parts[3] == "hook" && r.Method == "POST" {
				out.Action = "routine-hook"
			}
			if len(parts) == 3 && r.Method == "DELETE" {
				out.Action = "routine-delete"
			}
			if len(parts) == 4 && parts[3] == "enabled" && r.Method == "POST" {
				out.Action = "routine-enabled"
			}
			if len(parts) == 4 && parts[3] == "runs" {
				if r.Method == "GET" {
					out.Action = "routine-runs"
				}
				if r.Method == "POST" {
					out.Action = "routine-test"
				}
			}
		}
	}
	return out, out.Action != ""
}

func paCommandRoute(r *http.Request, validShellID func(string) bool) (Route, bool) {
	p := defaultRoutePath(r)
	rest, ok := strings.CutPrefix(p, "/v1/project-assistants/")
	if !ok {
		return Route{}, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || len(parts) > 3 {
		return Route{}, false
	}
	bot := defaultDecodeSegment(parts[0])
	if !SafeBotID(bot) || parts[1] != "commands" || r.Method != http.MethodGet {
		return Route{}, false
	}
	if len(parts) == 2 {
		return Route{Bot: bot, Action: "command-list"}, true
	}
	shellID := defaultDecodeSegment(parts[2])
	if !validShellID(shellID) {
		return Route{}, false
	}
	return Route{Bot: bot, Action: "command-output", Offer: shellID}, true
}

func paServerOrCommandRoute(r *http.Request, validShellID func(string) bool) (Route, bool) {
	if route, ok := paDevServerRoute(r); ok {
		return route, true
	}
	return paCommandRoute(r, validShellID)
}

func paDevServerRoute(r *http.Request) (Route, bool) {
	p := defaultRoutePath(r)
	rest, ok := strings.CutPrefix(p, "/v1/project-assistants/")
	if !ok {
		return Route{}, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return Route{}, false
	}
	bot := defaultDecodeSegment(parts[0])
	if !SafeBotID(bot) || parts[1] != "dev-servers" {
		return Route{}, false
	}
	if len(parts) == 2 && r.Method == http.MethodGet {
		return Route{Bot: bot, Action: "server-list"}, true
	}
	if len(parts) == 4 {
		serverID := defaultDecodeSegment(parts[2])
		if !SafeBotID(serverID) {
			return Route{}, false
		}
		if r.Method == http.MethodGet && parts[3] == "logs" {
			return Route{Bot: bot, Action: "server-logs", Offer: serverID}, true
		}
		if r.Method == http.MethodPost {
			switch parts[3] {
			case "start", "restart", "stop", "remove":
				return Route{Bot: bot, Action: "server-" + parts[3], Offer: serverID}, true
			}
		}
	}
	return Route{}, false
}

func paLibraryAction(method string, parts []string) string {
	if len(parts) != 3 || parts[1] != "library" {
		return ""
	}
	if method == http.MethodGet && parts[2] == "usage" {
		return "library-usage"
	}
	if method == http.MethodPost && parts[2] == "prune" {
		return "library-prune"
	}
	return ""
}

func IsRoutineHookDelivery(r *http.Request) bool {
	p := defaultRoutePath(r)
	id, ok := strings.CutPrefix(p, "/hooks/routines/")
	return ok && r.Method == http.MethodPost && p == r.URL.EscapedPath() && !strings.Contains(p, "%") && SafeBotID(id)
}
