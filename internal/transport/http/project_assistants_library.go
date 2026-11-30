package http

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// paLibraryAction names the Library routes under a Bot: GET library/usage and
// POST library/prune; any other method or path is not one of them.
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

func (h *projectAssistantHTTP) library(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	if route.action == "library-usage" {
		return h.libraryUsage(r, route)
	}
	if _, err := paHTTPQuery(r); err != nil {
		return nil, err
	}
	return h.pruneLibrary(w, r, route)
}

func paWireLibraryUsage(u projectassistantstore.LibraryUsage) contract.ProjectAssistantLibraryUsage {
	return contract.ProjectAssistantLibraryUsage{ContractVersion: pa.ContractVersion, Bytes: u.Bytes, Files: int64(u.Files)}
}

// libraryUsage reports what the Bot's stored files take on disk.
func (h *projectAssistantHTTP) libraryUsage(r *http.Request, route paHTTPRoute) (any, error) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, paHTTPFailure(pa.Invalid, "body")
	}
	q, err := paHTTPQuery(r, "machine_id")
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	if err = h.options.Service.LibraryAccess(r.Context(), key); err != nil {
		return nil, err
	}
	u, err := projectassistantstore.Library{Dir: h.options.Attachments.Dir}.Usage(r.Context(), key)
	if err != nil {
		return nil, err
	}
	return paWireLibraryUsage(u), nil
}

// pruneLibrary deletes, or with dry_run counts, the Library files of the
// Bot's messages older than the named number of days. The marks commit
// first; the bytes are removed after, and a file that could not be removed
// is reported and retried by the next deletion.
func (h *projectAssistantHTTP) pruneLibrary(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	q, err := paDecodeHTTP[contract.ProjectAssistantLibraryPruneRequest](w, r)
	if err != nil {
		return nil, err
	}
	c, err := h.command(r, route, q.Command, pa.LibraryPruneOperation)
	if err != nil {
		return nil, err
	}
	if q.OlderThanDays < 1 || q.OlderThanDays > pa.MaxLibraryPruneDays {
		return nil, paHTTPFailure(pa.Invalid, "older_than_days")
	}
	plan, err := h.options.Service.PruneLibrary(r.Context(), app.LibraryPruneRequest{Command: c, Days: int(q.OlderThanDays), DryRun: q.DryRun})
	if err != nil {
		return nil, err
	}
	library := projectassistantstore.Library{Dir: h.options.Attachments.Dir}
	result := contract.ProjectAssistantLibraryPruneResult{ContractVersion: pa.ContractVersion, Files: int64(plan.Selected), Remaining: int64(plan.Remaining)}
	if q.DryRun {
		result.Bytes = library.Measure(c.Key, plan.Dead, plan.Live)
	} else {
		reclaim, e := library.Reclaim(r.Context(), c.Key, plan.Dead, plan.Live, plan.Started)
		if e != nil {
			return nil, e
		}
		result.Bytes, result.Failed = reclaim.Bytes, int64(reclaim.Failed)
	}
	usage, err := library.Usage(r.Context(), c.Key)
	if err != nil {
		return nil, err
	}
	result.Usage = paWireLibraryUsage(usage)
	body, err := json.Marshal(result)
	return paEncodedOutput{body: body, check: func(ctx context.Context) error { return ctx.Err() }}, err
}
