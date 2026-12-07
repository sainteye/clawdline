package workmetrics

import (
	"net/url"
	"testing"
	"time"
)

func TestWorkMetricsStageSamplesAndDistinctCounts(t *testing.T) {
	at := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	hour := time.Hour
	g := NewGraph()
	a, b, c, outside := Named("turn", "a"), Named("turn", "b"), Named("turn", "c"), Named("turn", "outside")
	shared, independent := Named("task", "shared"), Named("task", "independent")
	g.Starts = []Start{{a, at}, {b, at.Add(hour)}, {c, at.Add(2 * hour)}, {outside, at.Add(3 * hour)}}
	g.Link(a, shared)
	g.Link(b, shared)
	g.Link(shared, shared)
	g.Link(a, independent)
	g.Handoffs[shared] = at.Add(2 * hour)
	g.Handoffs[independent] = at.Add(-hour)
	g.AddAttention(shared, Named("note", "one"), at.Add(2*hour))
	g.AddAttention(a, Named("note", "one"), at.Add(2*hour))
	g.AddAttention(outside, Named("note", "out"), at.Add(4*hour))
	g.Landings[shared] = []Landing{{Commit: Commit{SHA: "first"}, RecordedAt: at.Add(3 * hour)}}
	g.Landings[independent] = []Landing{
		{Commit: Commit{SHA: "stale"}, RecordedAt: at.Add(-hour)},
		{Commit: Commit{SHA: "later"}, RecordedAt: at.Add(4 * hour)},
	}
	resolve := func(l Landing) (time.Time, time.Time) {
		if l.SHA == "first" {
			return at.Add(3 * hour), time.Time{}
		}
		if l.SHA == "later" {
			return at.Add(4 * hour), at.Add(5 * hour)
		}
		t.Fatalf("used a pre-request receipt: %#v", l)
		return time.Time{}, time.Time{}
	}
	report, err := g.Report(t.Context(), Window{at, at.Add(3 * hour)}, at.Add(6*hour), resolve)
	if err != nil {
		t.Fatal(err)
	}
	if report.Requests != 3 || report.Handoffs != 1 || report.Interruptions != 1 ||
		report.Main.Samples != 2 || report.Main.MedianSeconds == nil || *report.Main.MedianSeconds != 9000 ||
		report.Dev.Samples != 1 || report.Dev.MedianSeconds == nil || *report.Dev.MedianSeconds != 18000 {
		t.Fatalf("report: %+v", report)
	}
	empty, err := NewGraph().Report(t.Context(), report.Window, report.ObservedAt, resolve)
	if err != nil || empty.Main.MedianSeconds != nil || empty.Dev.MedianSeconds != nil {
		t.Fatalf("unknown stages: %+v, %v", empty, err)
	}
}

func TestWorkMetricsWindow(t *testing.T) {
	now := time.Date(2026, 2, 9, 1, 0, 0, 0, time.UTC)
	from := "2026-02-02T00:00:00+08:00"
	to := "2026-02-09T00:00:00+08:00"
	for _, tc := range []struct {
		q          url.Values
		start, end time.Time
	}{
		{nil, now.AddDate(0, 0, -7), now},
		{url.Values{"days": {"3"}}, now.AddDate(0, 0, -3), now},
		{url.Values{"since": {from}}, time.Date(2026, 2, 1, 16, 0, 0, 0, time.UTC), now},
		{url.Values{"since": {from}, "until": {to}}, time.Date(2026, 2, 1, 16, 0, 0, 0, time.UTC), time.Date(2026, 2, 8, 16, 0, 0, 0, time.UTC)},
	} {
		w, err := ParseWindow(tc.q, now)
		if err != nil || !w.Since.Equal(tc.start) || !w.Until.Equal(tc.end) {
			t.Errorf("ParseWindow(%v) = %+v, %v", tc.q, w, err)
		}
	}
	for _, q := range []url.Values{
		{"days": {"0"}}, {"days": {"7", "28"}}, {"sort": {"x"}}, {"until": {to}},
		{"days": {"7"}, "since": {from}}, {"since": {to}, "until": {from}},
		{"since": {from}, "until": {"2026-02-10T00:00:00Z"}},
	} {
		if _, err := ParseWindow(q, now); err == nil {
			t.Errorf("accepted invalid query %v", q)
		}
	}
}
