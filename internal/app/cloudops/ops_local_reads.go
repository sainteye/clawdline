package cloudops

var localReadHooks = map[string]opHooks{
	"transcript": {divergence: "`priority` is accepted and dropped: this daemon reads a transcript on " +
		"one lane, so a foreground read is not overtaken by a background one"},
	"info": {divergence: "`parts` travels as a query; full and summary share metadata here, " +
		"while remote-permission explicitly inspects the live RC worker"},
	"image":     {shape: shapeImage},
	"documents": {shape: shapeDocuments},
	"document": {shape: shapeDocument,
		decode: func(b body) (plan, bool) {
			if !b.hasOneOf([]string{"type", "session", "request", "scope", "task", "path"},
				[]string{"type", "session", "request", "scope", "task", "path", "expected_generation"}) {
				return plan{}, false
			}
			id, ok := b.nonEmpty("session")
			if !ok {
				return plan{}, false
			}
			request, ok := requestName(b["request"])
			if !ok {
				return plan{}, false
			}
			scope, _ := b.str("scope")
			task, taskOK := b.str("task")
			path, pathOK := documentPath(b["path"])
			if !taskOK || !pathOK {
				return plan{}, false
			}
			switch {
			case scope == "project" && task == "":
			case scope == "task" && isTaskID(task):
			default:
				return plan{}, false
			}
			p, valid := pinnedSessionPlan(b, "read:"+request)
			if !valid || p.session != id {
				return plan{}, false
			}
			p.request, p.scope, p.task, p.path = request, scope, task, path
			return p, true
		},
		route: func(p plan) LocalRequest {
			route := "/v1/sessions/" + segment(p.target) + "/documents/" + p.scope
			if p.scope == "task" {
				route += "/" + segment(p.task)
			}
			return LocalRequest{Method: "GET", Path: route + "/" + escapedDocumentPath(p.path)}
		}},
	"board": {divergence: "the envelope and cards are the Swift app's; the report, collection, " +
		"catalog-search and session selectors are refused by name " +
		"(board_selector_not_implemented), and item writes are refused pending " +
		"docs/board-design.md"},
}
