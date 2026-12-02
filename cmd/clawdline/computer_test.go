package main

import (
	"bytes"
	"encoding/json"
	"github.com/sainteye/clawdline/internal/adapters/cuadriver"
	"github.com/sainteye/clawdline/internal/domain/computer"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const computerTestConv = "20000000-0000-4000-8000-0000000000c1"

type computerSeen struct {
	method, path, query string
	body                map[string]any
}

func computerTestDaemon(t *testing.T, answer func(path string) (int, string)) (func() (*broker, error), func() []computerSeen) {
	t.Helper()
	var mu sync.Mutex
	var seen []computerSeen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		seen = append(seen, computerSeen{r.Method, r.URL.Path, r.URL.RawQuery, body})
		mu.Unlock()
		status, out := answer(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(out))
	}))
	t.Cleanup(srv.Close)
	open := func() (*broker, error) { return &broker{base: srv.URL, token: "synthetic", client: srv.Client()}, nil }
	return open, func() []computerSeen { mu.Lock(); defer mu.Unlock(); return append([]computerSeen{}, seen...) }
}

func computerEnv(k string) string {
	if k == "CLAUDE_CODE_SESSION_ID" {
		return computerTestConv
	}
	return ""
}

func TestComputerCLISendsEachCommandToItsRoute(t *testing.T) {
	open, seen := computerTestDaemon(t, func(string) (int, string) { return 200, `{"ok":true,"lock_epoch":3}` })
	for _, args := range [][]string{
		{"status"}, {"list-apps"}, {"click", "--element", "s:1"}, {"press-key", "Enter"},
		{"hotkey", "cmd", "s"}, {"release", "--lock-epoch", "3"}, {"stop"}, {"audit", "--limit", "5"},
		{"preflight-secret", "--element", "s:2", "--app", "com.example.notes"},
	} {
		var out, errOut bytes.Buffer
		if code := runComputer(args, computerEnv, strings.NewReader(""), &out, &errOut, open); code != 0 {
			t.Fatalf("%v: %d %s", args, code, errOut.String())
		}
	}
	got := seen()
	want := []string{"/v1/computer/status", "/v1/computer/commands", "/v1/computer/commands", "/v1/computer/commands",
		"/v1/computer/commands", "/v1/computer/release", "/v1/computer/stop", "/v1/computer/audit", "/v1/computer/preflight-secret"}
	if len(got) != len(want) {
		t.Fatalf("requests: %+v", got)
	}
	for i, w := range want {
		if got[i].path != w {
			t.Fatalf("request %d went to %s, want %s", i, got[i].path, w)
		}
	}
	if got[1].body["tool"] != "list_apps" || got[1].body["conversation"] != computerTestConv {
		t.Fatalf("list-apps body: %+v", got[1].body)
	}
	if args, _ := got[2].body["args"].(map[string]any); args["element_token"] != "s:1" {
		t.Fatalf("click args: %+v", got[2].body)
	}
	if got[5].body["lock_epoch"] != float64(3) || !strings.Contains(got[7].query, "limit=5") {
		t.Fatalf("release/audit: %+v %+v", got[5], got[7])
	}
}

func TestComputerCLIRefusesWithoutASessionOrArguments(t *testing.T) {
	open, seen := computerTestDaemon(t, func(string) (int, string) { return 200, `{"ok":true}` })
	none := func(string) string { return "" }
	var out, errOut bytes.Buffer
	if code := runComputer([]string{"status"}, none, nil, &out, &errOut, open); code != 2 {
		t.Fatalf("status outside a Session: %d", code)
	}
	for _, args := range [][]string{{"release"}, {"press-key"}, {"type"}, {"preflight-secret"}, {"nonsense"}, {"install-driver"}} {
		if code := runComputer(args, computerEnv, nil, &out, &errOut, open); code != 2 {
			t.Fatalf("%v: %d", args, code)
		}
	}
	if len(seen()) != 0 {
		t.Fatalf("a refused command reached the daemon: %+v", seen())
	}
}

// TestComputerCLISecretTypeFailsClosedWithoutReadingStdin: when the field
// cannot be verified, the handoff is never read and never echoed.
func TestComputerCLISecretTypeFailsClosedWithoutReadingStdin(t *testing.T) {
	open, seen := computerTestDaemon(t, func(string) (int, string) {
		return 422, `{"ok":false,"code":"computer_target_unverified","error":"the secure field could not be verified"}`
	})
	secret := &countingReader{r: strings.NewReader("synthetic-secret-value")}
	var out, errOut bytes.Buffer
	code := runComputer([]string{"type", "--stdin", "--element", "s:3"}, computerEnv, secret, &out, &errOut, open)
	if code == 0 {
		t.Fatal("an unverified secret field was accepted")
	}
	if secret.n != 0 {
		t.Fatalf("stdin was read: %d bytes", secret.n)
	}
	if strings.Contains(out.String()+errOut.String(), "synthetic-secret-value") {
		t.Fatal("the secret was echoed")
	}
	if !strings.Contains(out.String()+errOut.String(), "computer_target_unverified") {
		t.Fatalf("the refusal code is not shown: %s %s", out.String(), errOut.String())
	}
	if got := seen(); len(got) != 1 || got[0].path != "/v1/computer/preflight-secret" {
		t.Fatalf("requests: %+v", got)
	}
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestComputerDriverRefusalsAreKnownNotDelivered(t *testing.T) {
	for err, code := range map[error]computer.RefusalCode{
		cuadriver.ErrDriverMissing: computer.CodeDriverMissing, cuadriver.ErrDriverIntegrityFailed: computer.CodeDriverIntegrityFailed,
		cuadriver.ErrPlatformUnsupported: computer.CodePlatformUnsupported,
	} {
		if got := computer.CodeOf(driverRefusal(err)); got != code {
			t.Errorf("%v -> %q", err, got)
		}
	}
	if computer.CodeOf(driverRefusal(cuadriver.ErrDriverUnavailable)) != "" {
		t.Error("an unknown delivery became a refusal")
	}
	res, err := normalizeToolResult(cuadriver.ToolResult{Content: []json.RawMessage{
		json.RawMessage(`{"type":"text","text":"{\"windows\":[]}"}`), json.RawMessage(`{"type":"image","data":"iVBORw0KGgoAAAANSUhEUgAAAAIAAAABCAIAAAB7QOjdAAAAC0lEQVR4nGNgAAMAAAcAAbKGrPQAAAAASUVORK5CYII=","mimeType":"image/png"}`)}})
	if err != nil || string(res.Result) != `{"windows":[]}` || res.Width != 2 || res.Height != 1 {
		t.Fatalf("normalized %+v %v", res, err)
	}
}

func TestComputerShutdownCancelsCloudAndClosesTheDriverOnce(t *testing.T) {
	calls := 0
	ctx, stop := computerShutdownContext(func() error {
		calls++
		return nil
	})
	if calls != 0 || ctx.Err() != nil {
		t.Fatal("driver cleanup ran during startup")
	}
	stop()
	stop()
	if calls != 1 || ctx.Err() == nil {
		t.Fatalf("shutdown left %d driver closes and context error %v", calls, ctx.Err())
	}
}

func TestComputerCLIRefusesHalfCoordinatesAndSwallowedFlags(t *testing.T) {
	open, seen := computerTestDaemon(t, func(string) (int, string) { return 200, `{"ok":true}` })
	for _, args := range [][]string{
		{"click", "--window", "7", "--x", "10"},
		{"click", "--window", "7", "--y", "10"},
		{"type", "hello", "--element", "s:1"},
		{"press-key", "Enter", "--json", "{}"},
		{"hotkey", "cmd", "--element", "s:1"},
	} {
		var out, errOut bytes.Buffer
		if code := runComputer(args, computerEnv, strings.NewReader(""), &out, &errOut, open); code != 2 || errOut.Len() == 0 {
			t.Fatalf("%v: exit %d, %q; want exit 2 with a message", args, code, errOut.String())
		}
	}
	if n := len(seen()); n != 0 {
		t.Fatalf("a refused command reached the daemon %d times", n)
	}
	var out, errOut bytes.Buffer
	if code := runComputer([]string{"type", "--element", "s:1", "--", "-5 degrees"}, computerEnv, strings.NewReader(""), &out, &errOut, open); code != 0 {
		t.Fatalf("text after -- was refused: %d %s", code, errOut.String())
	}
	if got := seen(); len(got) != 1 || got[0].body["args"].(map[string]any)["text"] != "-5 degrees" {
		t.Fatalf("type after -- sent %#v", got)
	}
}
