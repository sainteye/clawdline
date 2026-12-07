package http

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// writeJSON sends one contract value as the whole body.
//
// Every route goes through here so that the header, the encoder and the
// treatment of an encoding failure are decided once. The value is a generated
// type, never a literal map: a map has no name, so nothing downstream can be
// written against it and nothing can notice when it changes.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// writeRefusal sends the one shape every refusal on this daemon has.
//
// `code` is the machine-readable half and is the only part a caller may branch
// on. `detail` is for a person reading a log and must never be parsed.
func writeRefusal(w http.ResponseWriter, status int, code, detail string) {
	writeRefusalWithSource(w, status, code, detail, true)
}

// writeRawRefusal keeps a detail assembled from runtime or external content
// ineligible for catalog lookup, even if its bytes equal a fixed sentence.
func writeRawRefusal(w http.ResponseWriter, status int, code, detail string) {
	writeRefusalWithSource(w, status, code, detail, false)
}

func writeRefusalWithSource(w http.ResponseWriter, status int, code, detail string, fixed bool) {
	key := ""
	if fixed {
		key = fixedRefusalKey(detail)
	}
	markFixedRefusalKey(w, key)
	markRefusalCode(w, code)
	markRefusalRule(w, key)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(contract.Refusal{Error: code, Detail: detail, DetailKey: key})
}

func fixedRefusalKey(detail string) string {
	return productcopy.HTTPRefusalKey(detail)
}

// The Cloud in-process recorder implements this narrow interface. Neither
// JSON text nor a header supplied by another handler can assert provenance.
func markFixedRefusalKey(w http.ResponseWriter, key string) {
	if key == "" {
		return
	}
	if recorder, ok := w.(interface{ ClawdlineFixedRefusalKey(string) }); ok {
		recorder.ClawdlineFixedRefusalKey(key)
	}
}

// markRefusalCode names the refusal a handler answered with to the route's
// counting writer, which logs every refused request (route_stats.go), so a
// refusal is visible to whoever checks the daemon log and not only to the
// caller that received it. It looks through wrapping writers.
func markRefusalCode(w http.ResponseWriter, code string) {
	for w != nil && code != "" {
		if c, ok := w.(interface{ ClawdlineRefusalCode(string) }); ok {
			c.ClawdlineRefusalCode(code)
			return
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		w = u.Unwrap()
	}
}

// markRefusalRule attaches a fixed rule tag or detail key for refusal statistics.
func markRefusalRule(w http.ResponseWriter, rule string) {
	for w != nil && rule != "" {
		if c, ok := w.(interface{ ClawdlineRefusalRule(string) }); ok {
			c.ClawdlineRefusalRule(rule)
			return
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		w = u.Unwrap()
	}
}

// writeRefusalAbout is writeRefusal for a refusal that can name what it was
// pointed at: a route this daemon does not own.
func writeRefusalAbout(w http.ResponseWriter, status int, code, detail string, about contract.Refusal) {
	WriteRefusalAboutWithSource(w, status, code, detail, about, true)
}

func WriteRefusalAboutWithSource(w http.ResponseWriter, status int, code, detail string, about contract.Refusal, fixed bool) {
	about.Error = code
	about.Detail = detail
	about.DetailKey = ""
	if fixed {
		about.DetailKey = productcopy.HTTPRefusalKey(detail)
	}
	markFixedRefusalKey(w, about.DetailKey)
	markRefusalCode(w, code)
	markRefusalRule(w, about.DetailKey)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(about)
}

func CloseRefusalWire(code, detail string, reasons []contract.CloseReason) contract.CloseRefusal {
	return closeRefusalWireWithSource(code, detail, reasons, true)
}

func CloseRefusalWireRaw(code, detail string, reasons []contract.CloseReason) contract.CloseRefusal {
	return closeRefusalWireWithSource(code, detail, reasons, false)
}

func closeRefusalWireWithSource(code, detail string, reasons []contract.CloseReason, fixed bool) contract.CloseRefusal {
	key := ""
	if fixed {
		key = productcopy.HTTPRefusalKey(detail)
	}
	return contract.CloseRefusal{
		Error: code, Detail: detail, DetailKey: key, Reasons: reasons,
	}
}

// writeNoSuchRoute is the one answer for a path this daemon has no handler
// for: an unknown top-level /v1 route (the fallback) and an unknown sub-route
// under a prefix handler alike. 501 `not_implemented` naming the route, so a
// console newer than this daemon can say "this machine needs an update"
// instead of "could not load". A route that exists and names a record that
// does not answers 404 instead; the two must never share a status, because
// before 2026-10-06 they did and a newer console could not tell them apart.
func writeNoSuchRoute(w http.ResponseWriter, r *http.Request) {
	p := routePath(r)
	log.Printf("not implemented: %s %s", r.Method, p)
	writeRefusalAbout(w, http.StatusNotImplemented, "not_implemented",
		"this daemon does not own that route yet", contract.Refusal{Route: p})
}

// refusalDetailFixed says the detail is authored copy a catalog may key. A
// Cause usually carries runtime text, but the bare "nothing was typed" marker
// that app.beforeTheFirstByte adds repeats the same fixed sentence; without
// this, every refusal made before the first byte reached a person untranslated.
