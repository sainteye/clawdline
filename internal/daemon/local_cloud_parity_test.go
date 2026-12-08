package daemon

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/cloudhttp"
	"github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestLocalCloudParity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	pane := intProvWaitingPane("%4", "")
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	t.Setenv("CLAWDLINE_NEXT_DIR", t.TempDir())
	srv, cloudSvc, err := NewWithCloud(config.Config{Dir: t.TempDir(), Host: "127.0.0.1", Port: 7757})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = srv.StopProjectAssistants(context.Background())
		_ = srv.Close()
	})
	intProvConfigureInventory(srv, app.Inventory{Terminals: []ports.TerminalHost{pane}, Screen: pane})

	localToken, machineToken := intSessCredentials(t, srv)
	_, readonlyToken := intSessDevice(t, srv, "Reader", false)
	handler := srv.Handler()
	local := func(method, path, body, key, token string) *httptest.ResponseRecorder {
		r := intSessRequest(method, path, body, key)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	writeEnabled, contentEnabled, invited, readonly := true, true, false, false
	routed := 0
	bridge := cloudops.Bridge{
		MachineID: "mac-01",
		Router: cloud.Router{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				routed++
				handler.ServeHTTP(w, r)
			}),
			Authorize: cloud.LocalAuthorizer(localToken, machineToken),
		},
		AllowCommands: func() bool { return writeEnabled },
		Authority: func(_ context.Context, _ string, _ ed25519.PublicKey, write bool) cloudops.Authority {
			return cloudops.Authority{ClockReady: true, RosterReadable: true, RosterAllowsSender: true,
				WriteGateAllows: !write || writeEnabled, ViewerReadOnly: readonly && write, Invited: invited}
		},
		TranscriptAuthority: func(context.Context, string, ed25519.PublicKey) cloudops.Authority {
			return cloudops.Authority{ClockReady: true, RosterReadable: true, RosterAllowsSender: true,
				WriteGateAllows: true, ReadTranscriptAllows: contentEnabled}
		},
	}
	var seq uint64
	relay := func(t *testing.T, word, rail, key string, fields map[string]any) cloudops.Answer {
		t.Helper()
		seq++
		if key == "" {
			key = fmt.Sprintf("parity-%d", seq)
		}
		packet := map[string]any{"type": word, "session": cloudops.MachineReplySession, "request": key}
		for name, value := range fields {
			packet[name] = value
		}
		if rail == "r" {
			packet["machine_id"] = bridge.MachineID
		}
		raw, err := json.Marshal(packet)
		if err != nil {
			t.Fatal(err)
		}
		return bridge.Handle(t.Context(), cloudops.Command{Class: cloudops.ClassCtl, Sender: "web_fixture",
			Channel: rail + "/" + bridge.MachineID, Sequence: seq, Plaintext: raw})
	}
	t.Run("core reads", func(t *testing.T) {
		for _, tc := range []struct {
			path, word, rail, field string
			args                    map[string]any
		}{
			{"/v1/sessions?parts=list", "sessions.list", "r", "sessions", nil},
			{"/v1/board", "board", "ctl", "board", map[string]any{"item": "", "project": ""}},
			{"/v1/orchestrator/schedules", "schedules", "ctl", "schedules", nil},
			{"/v1/capacity", "capacity", "ctl", "capacity", nil},
		} {
			t.Run(tc.word, func(t *testing.T) {
				httpAnswer := local(http.MethodGet, tc.path, "", "", localToken)
				cloudAnswer := relay(t, tc.word, tc.rail, "", tc.args)
				if httpAnswer.Code != http.StatusOK || cloudAnswer.Status != httpAnswer.Code {
					t.Fatalf("local %d %s, cloud %d %s", httpAnswer.Code, httpAnswer.Body, cloudAnswer.Status, cloudAnswer.Payload)
				}
				fromHTTP := parityJSONObject(t, httpAnswer.Body.Bytes())
				fromCloud := parityCloudBody(t, cloudAnswer)
				if tc.word == "board" {
					for _, snapshot := range []map[string]any{fromHTTP, fromCloud} {
						board := snapshot["board"].(map[string]any)
						// Each read has its own timestamps and authenticated principal.
						for _, key := range []string{"source", "readState"} {
							section := board[key].(map[string]any)
							if _, ok := section["attemptedAt"].(float64); !ok {
								t.Errorf("%s.attemptedAt is missing from the board", key)
							}
							delete(section, "attemptedAt")
						}
						viewer := board["viewer"].(map[string]any)
						if id, _ := viewer["id"].(string); id == "" {
							t.Error("board viewer has no identity")
						}
						delete(viewer, "id")
					}
				}
				if value, present := fromHTTP[tc.field]; !present || !reflect.DeepEqual(value, fromCloud[tc.field]) {
					t.Fatalf("%s contract value differs: local %#v, cloud %#v", tc.field, value, fromCloud[tc.field])
				}
				for field := range fromHTTP {
					if _, ok := fromCloud[field]; !ok {
						t.Errorf("Cloud omitted %s from %s", field, tc.word)
					}
				}
				for field := range fromCloud {
					if _, ok := fromHTTP[field]; !ok {
						t.Errorf("Cloud added %s to %s", field, tc.word)
					}
				}
				if tc.word == "sessions.list" {
					rows, ok := fromCloud["sessions"].([]any)
					if !ok || len(rows) != 1 || rows[0].(map[string]any)["id"] != pane.s.ID {
						t.Fatalf("the fixture Session did not cross the relay: %#v", fromCloud)
					}
				}
			})
		}
	})
	t.Run("writes and retry", func(t *testing.T) {
		fields := intProvASnippet("Fixture title", "Fixture text")
		body, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		const path = "/v1/snippets"
		first := local(http.MethodPost, path, string(body), "local-create", localToken)
		retry := local(http.MethodPost, path, string(body), "local-create", localToken)
		remote := relay(t, "snippet-create", "ctl", "cloud-create", map[string]any{"snippet": fields})
		replayed := relay(t, "snippet-create", "ctl", "cloud-create", map[string]any{"snippet": fields})
		if first.Code != http.StatusOK || retry.Code != first.Code || first.Body.String() != retry.Body.String() ||
			remote.Status != first.Code || replayed.Status != remote.Status {
			t.Fatalf("local write/retry %d/%d and cloud write/retry %d/%d: %s %s",
				first.Code, retry.Code, remote.Status, replayed.Status, first.Body, remote.Payload)
		}
		httpItem := parityJSONObject(t, first.Body.Bytes())
		cloudItem, cloudRetry := parityCloudBody(t, remote), parityCloudBody(t, replayed)
		if !reflect.DeepEqual(cloudItem, cloudRetry) || httpItem["id"] == cloudItem["id"] ||
			httpItem["id"] == "" || cloudItem["id"] == "" || httpItem["id"] == nil || cloudItem["id"] == nil {
			t.Fatalf("receipt did not preserve the two distinct writes: %#v, %#v, %#v", httpItem, cloudItem, cloudRetry)
		}
		for _, field := range []string{"title", "body", "scope"} {
			if httpItem[field] != fields[field] || cloudItem[field] != fields[field] {
				t.Errorf("%s differs from the submitted values: local %#v, cloud %#v", field, httpItem[field], cloudItem[field])
			}
		}
		want := map[any]int{httpItem["id"]: 0, cloudItem["id"]: 0}
		for _, item := range parityCloudBody(t, relay(t, "snippets", "ctl", "", nil))["snippets"].([]any) {
			id := item.(map[string]any)["id"]
			if _, found := want[id]; found {
				want[id]++
			}
		}
		for id, count := range want {
			if count != 1 {
				t.Errorf("expected one stored write for %s, got %d", id, count)
			}
		}
	})
	t.Run("refusals", func(t *testing.T) {
		const missing = "3b000000-0000-4000-8000-00000000dead"
		for _, tc := range []struct {
			method, path, body, word, code string
			fields                         map[string]any
			status                         int
		}{
			{http.MethodPost, "/v1/sessions/%254/key", `{"key":"0"}`, "answer", "bad_request",
				map[string]any{"session": "%4", "answer": "0", "expect": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, 400},
			{http.MethodDelete, "/v1/snippets/" + missing, "", "snippet-delete", "snippet_not_found",
				map[string]any{"id": missing}, 404},
			{http.MethodDelete, "/v1/orchestrator/schedules/" + missing, "", "schedule-delete", "not_found",
				map[string]any{"id": missing}, 404},
		} {
			got := local(tc.method, tc.path, tc.body, "invalid-local", localToken)
			answer := relay(t, tc.word, "ctl", "", tc.fields)
			if got.Code != tc.status || parityLocalCode(t, got) != tc.code {
				t.Errorf("local %s: %d %s", tc.word, got.Code, got.Body)
			}
			parityRefusal(t, answer, tc.status, tc.code)
		}
		before := routed
		parityRefusal(t, relay(t, "answer", "ctl", "", map[string]any{"session": "%4", "answer": "1"}), 428, "menu_unverified")
		if routed != before || len(pane.intProvDone()) != 0 {
			t.Fatal("unverified Cloud menu answer reached the terminal")
		}

		fields := intProvASnippet("Denied", "Fixture text")
		body, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		localDenied := local(http.MethodPost, "/v1/snippets", string(body), "readonly-local", readonlyToken)
		if localDenied.Code != http.StatusForbidden || parityLocalCode(t, localDenied) != "forbidden" {
			t.Fatalf("Local read-only device wrote: %d %s", localDenied.Code, localDenied.Body)
		}
		readonly = true
		args := map[string]any{"snippet": fields}
		parityRefusal(t, relay(t, "snippet-create", "ctl", "", args), 403, "viewer_read_only")
		readonly = false
		writeEnabled = false
		parityRefusal(t, relay(t, "snippet-create", "ctl", "", args), 403, "cloud_commands_disabled")
		writeEnabled = true
		if routed != before {
			t.Fatal("a Cloud preflight refusal reached the write route")
		}
	})
	t.Run("local exemption", func(t *testing.T) {
		invites := &enrollment.BrowserInvites{
			Pinned: adaptercloud.NewPinnedStore(filepath.Join(srv.cfg.Dir, "pins")),
		}
		cloudSvc.SetEnrollment(&cloudhttp.Enrollment{Invites: invites})
		t.Cleanup(func() { cloudSvc.SetEnrollment(nil) })
		line := parityInviteLine{invites: invites}
		httptransport.SetCloudLine(srv.cfg.Dir, line)
		t.Cleanup(func() { httptransport.SetCloudLine(srv.cfg.Dir, nil) })
		want := local(http.MethodGet, "/v1/cloud/browser-invites", "", "", localToken)
		got := relay(t, "browser-invite-list", "ctl", "", nil)
		if want.Code != http.StatusOK || got.Status != want.Code ||
			!reflect.DeepEqual(parityJSONObject(t, want.Body.Bytes()), parityCloudBody(t, got)) {
			t.Fatalf("owner did not retain the local exemption: %d %s / %d %s", want.Code, want.Body, got.Status, got.Payload)
		}
		invited = true
		defer func() { invited = false }()
		before := routed
		parityRefusal(t, relay(t, "browser-invite-list", "ctl", "", nil), 403, "invited_browser_machine_word")
		if routed != before {
			t.Fatal("invited browser reached the exempt route")
		}
	})
	t.Run("content rail requires its own grant", func(t *testing.T) {
		contentEnabled = false
		before := routed
		parityRefusal(t, relay(t, "sessions.list", "r", "", nil), 403, "read_transcript_required")
		parityRefusal(t, relay(t, "sessions.list", "ctl", "", nil), 403, "read_only_channel")
		parityRefusal(t, relay(t, "capacity", "r", "", nil), 403, "read_only_channel")
		if routed != before {
			t.Fatal("a refused rail reached the daemon")
		}
		if normal := relay(t, "capacity", "ctl", "", nil); !normal.OK() {
			t.Fatalf("content-free read depends on transcript grant: %d %s", normal.Status, normal.Payload)
		}
	})
}

func parityJSONObject(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		t.Fatalf("wanted an object, got %s (%v)", raw, err)
	}
	return body
}

func parityCloudBody(t *testing.T, answer cloudops.Answer) map[string]any {
	t.Helper()
	body, ok := parityJSONObject(t, answer.Payload)["body"].(map[string]any)
	if !ok {
		t.Fatalf("Cloud answer omitted its body: %d %s", answer.Status, answer.Payload)
	}
	return body
}

func parityRefusal(t *testing.T, got cloudops.Answer, status int, code string) {
	t.Helper()
	if got.Status != status || got.Code != code || intProvPayloadError(t, got)["code"] != code {
		t.Errorf("Cloud refusal = %d/%s %s, want %d/%s", got.Status, got.Code, got.Payload, status, code)
	}
}

func parityLocalCode(t *testing.T, answer *httptest.ResponseRecorder) string {
	t.Helper()
	failure := parityJSONObject(t, answer.Body.Bytes())["error"]
	if nested, ok := failure.(map[string]any); ok {
		failure = nested["code"]
	}
	code, _ := failure.(string)
	return code
}

type parityInviteLine struct{ invites *enrollment.BrowserInvites }

func (parityInviteLine) Status() cloud.Status { return cloud.Status{} }

func (l parityInviteLine) BrowserInvites() *enrollment.BrowserInvites { return l.invites }
