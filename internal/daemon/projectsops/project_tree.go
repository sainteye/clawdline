package projectsops

import (
	"net/http"
	"net/url"

	"github.com/sainteye/clawdline/internal/adapters/projectfiles"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// projectTreeRoute reads one directory or UTF-8 file beneath a registered Project.
func (s *Service) projectTreeRoute(w http.ResponseWriter, r *http.Request, placeID string, file bool) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, 405, "method_not_allowed", "The Project tree is read-only.")
		return
	}
	if r.ContentLength > 0 {
		httptransport.WriteRefusal(w, 400, "bad_request", "A Project tree read takes no body.")
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	field := "directory"
	if file {
		field = "path"
	}
	if err != nil || len(query) > 1 || len(query[field]) > 1 ||
		(len(query) == 1 && query[field] == nil) || file && len(query[field]) != 1 {
		httptransport.WriteRefusal(w, 400, "bad_request", "Supply one Project-relative directory or file path.")
		return
	}
	value := query.Get(field)
	if _, err := projectfiles.TreePath(value, file); err != nil {
		httptransport.WriteRefusal(w, 400, "bad_tree_path", "Choose a file or folder within this Project.")
		return
	}
	project, found := s.runtime.Project(r.Context(), placeID)
	if !found {
		httptransport.WriteRefusal(w, 404, "project_not_found", "Choose a Project that this machine currently lists.")
		return
	}
	if file {
		content, err := projectfiles.ReadTree(project.Path, value)
		if err != nil {
			writeProjectFileRefusal(w, err)
			return
		}
		httptransport.WriteJSON(w, content)
		return
	}
	listing, err := projectfiles.ListTree(project.Path, value)
	if err != nil {
		writeProjectFileRefusal(w, err)
		return
	}
	httptransport.WriteJSON(w, listing)
}
