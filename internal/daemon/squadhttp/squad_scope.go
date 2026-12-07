package squadhttp

import (
	"net/http"

	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func squadScopeRefusal(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	switch err.Error() {
	case "scope_mismatch":
		httptransport.WriteRefusal(w, http.StatusBadRequest, "scope_mismatch", "Name either place_id or scope_id.")
	case "unknown_project":
		httptransport.WriteRefusal(w, http.StatusNotFound, "unknown_project", "That Project is not known to this machine.")
	default:
		daemonports.WriteSquadFailure(w, err, true)
	}
}
