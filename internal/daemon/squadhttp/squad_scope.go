package http

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/projects"
)


func squadScopeRefusal(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	switch err.Error() {
	case "scope_mismatch":
		writeRefusal(w, http.StatusBadRequest, "scope_mismatch", "Name either place_id or scope_id.")
	case "unknown_project":
		writeRefusal(w, http.StatusNotFound, "unknown_project", "That Project is not known to this machine.")
	default:
		squadFailure(w, err, true)
	}
}
