package observability

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
	"github.com/sainteye/clawdline/internal/transport/cloud"
)

func (s *Service) refusalStatsRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if cloud.ViaCloud(r.Context()) && cloud.CloudViewerOf(r.Context()) == "" {
		s.refuse(w, 403, "refusal_stats_owner_local",
			"Refusal statistics require a paired reader of this machine.",
			"權限與錯誤統計僅供這台機器已配對且可讀取的裝置查看。")
		return
	}
	if !readerAllowed(r) {
		s.refuse(w, 403, "forbidden",
			"A paired device with read permission is required.",
			"需要具有讀取權限的配對裝置。")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		s.refuse(w, 405, "bad_request",
			"Refusal statistics are read with GET.",
			"請使用 GET 讀取權限與錯誤統計。")
		return
	}
	rt := s.refusals()
	if rt == nil {
		s.refuse(w, 503, "refusal_stats_unavailable",
			"Refusal statistics are unavailable in this daemon.",
			"這個 daemon 目前未啟用權限與錯誤統計。")
		return
	}
	if len(r.URL.RawQuery) > refusalmetrics.MaxTargetBytes {
		s.badRefusalStatsQuery(w)
		return
	}
	filter, err := parseRefusalStatsQuery(r, int(rt.Limit("query_rows")))
	if err != nil {
		s.badRefusalStatsQuery(w)
		return
	}
	deadline := time.Now().Add(time.Duration(rt.Limit("query_seconds")) * time.Second)
	if at, ok := r.Context().Deadline(); ok && at.Before(deadline) {
		deadline = at
	}
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(deadline)
	defer controller.SetWriteDeadline(time.Time{})

	summary, err := rt.Query(r.Context(), filter)
	if err != nil {
		if errors.Is(err, refusalmetrics.ErrQuery) {
			s.badRefusalStatsQuery(w)
			return
		}
		s.refuse(w, 503, "refusal_stats_unavailable",
			"Refusal statistics are temporarily unavailable; retry later.",
			"權限與錯誤統計暫時無法讀取，請稍後再試。")
		return
	}
	payload, err := json.Marshal(summary)
	if err != nil || int64(len(payload)) > rt.Limit("query_bytes") || r.Context().Err() != nil {
		s.refuse(w, 503, "refusal_stats_unavailable",
			"Refusal statistics are temporarily unavailable; retry later.",
			"權限與錯誤統計暫時無法讀取，請稍後再試。")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(200)
	if r.Method == http.MethodGet {
		_, _ = w.Write(payload)
	}
}

func parseRefusalStatsQuery(r *http.Request, maxRecent int) (refusalmetrics.Filter, error) {
	out := refusalmetrics.Filter{Hours: 24, RecentLimit: 50}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return out, err
	}
	for k, v := range values {
		if (k != "hours" && k != "source" && k != "kind" && k != "recent_limit") || len(v) != 1 {
			return out, refusalmetrics.ErrQuery
		}
	}
	if v := values.Get("hours"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || !refusalmetrics.ValidHours(n) {
			return out, refusalmetrics.ErrQuery
		}
		out.Hours = n
	}
	if v := values.Get("source"); v != "" {
		switch v {
		case refusalmetrics.SourceHTTP, refusalmetrics.SourceBotTool, refusalmetrics.SourceCloud:
			out.Source = v
		default:
			return out, refusalmetrics.ErrQuery
		}
	}
	if v := values.Get("kind"); v != "" {
		switch v {
		case refusalmetrics.KindPermissionDenied, refusalmetrics.KindError:
			out.Kind = v
		default:
			return out, refusalmetrics.ErrQuery
		}
	}
	if v := values.Get("recent_limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxRecent {
			return out, refusalmetrics.ErrQuery
		}
		out.RecentLimit = n
	}
	return out, nil
}

func (s *Service) badRefusalStatsQuery(w http.ResponseWriter) {
	s.refuse(w, 400, "refusal_stats_bad_query",
		"Use hours=1, 6, 24, 168 or 720, optional source/kind, and recent_limit 1..200.",
		"請使用 hours=1、6、24、168 或 720，選填 source／kind 與 recent_limit（1～200）。")
}
