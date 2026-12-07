package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkMetricsCLI(t *testing.T) {
	entryLanguage(t, "en")
	for _, tc := range []struct {
		name       string
		args       []string
		status     int
		body, want string
		exit       int
	}{
		{"text", []string{"work"}, 200, metricFixture, "Observed handoffs: 2", 0},
		{"json", []string{"work", "--json", "--since", "2026-02-01T00:00:00+08:00"}, 200, metricFixture, `"observed_handoffs": 2`, 0},
		{"old daemon", []string{"work", "--json"}, 501, `{"error":"not_implemented","detail":"this daemon does not own that route yet"}`, "work_metrics_unavailable", 1},
		{"unknown route", []string{"work", "--json"}, 404, "not found", "work_metrics_unavailable", 1},
		{"unavailable", []string{"work", "--json"}, 503, `{"error":"work_metrics_unavailable","detail":"read failed"}`, "work_metrics_unavailable", 1},
		{"invalid body", []string{"work"}, 200, "{}", "work_metrics_unavailable", 1},
		{"bad window", []string{"work", "--until", "2026-02-01T00:00:00Z"}, 0, "", "bad_work_metrics_window", 2},
		{"help", []string{"work", "--help"}, 0, "", "--since", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/usage/bot-work" || r.Header.Get("X-Clawdline-Orchestrator") != "fixture" {
					t.Errorf("wrong request: %v", r)
				}
				if tc.name == "json" && r.URL.Query().Get("since") != tc.args[len(tc.args)-1] {
					t.Errorf("timezone offset did not survive query encoding: %v", r.URL)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer s.Close()
			var stdout, stderr bytes.Buffer
			exit := runWorkMetrics(tc.args, &stdout, &stderr, func(int) (*broker, error) {
				if tc.status == 0 {
					t.Fatal("help and invalid arguments must avoid the daemon")
				}
				return &broker{base: s.URL, token: "fixture", client: s.Client()}, nil
			})
			got := stdout.String()
			if tc.exit != 0 {
				if got != "" {
					t.Fatalf("refusal wrote to stdout: %q", got)
				}
				got = stderr.String()
			}
			if exit != tc.exit || !strings.Contains(got, tc.want) {
				t.Fatalf("exit %d, stdout %q, stderr %q", exit, stdout.String(), stderr.String())
			}
		})
	}
}

const metricFixture = `{"since":"2026-02-01T00:00:00Z","until":"2026-02-08T00:00:00Z","observed_at":"2026-02-08T00:00:00Z","requests":1,"observed_handoffs":2,"observed_interruptions":1,"time_to_main":{"samples":1,"median_seconds":12},"time_to_dev":{"samples":0,"median_seconds":null}}`
