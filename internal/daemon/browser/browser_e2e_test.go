package browser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/browserlaunch"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/browserpolicy"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// TestBrowserBridgeEndToEnd drives a real Chromium through the whole path:
// `clawdline browser` → this server → `clawdline browser-host` (started by
// Chromium through native messaging) → extension/chrome. It runs only when
// both are named:
//
//	CLAWDLINE_BROWSER_E2E_BIN=<built clawdline> CLAWDLINE_BROWSER_E2E_CHROMIUM=<Chromium binary> \
//	  go test ./internal/daemon/browser -run TestBrowserBridgeEndToEnd -v
//
// The isolated harness uses Chromium or Chrome for Testing with --load-extension. Nothing
// touches the person's daemon or Chrome profile: the profile is a temporary
// directory and the host is registered inside it.
func TestBrowserBridgeEndToEnd(t *testing.T) {
	for _, mode := range []string{"isolated", "user_chrome"} {
		t.Run(mode, func(t *testing.T) { testBrowserBridgeEndToEnd(t, mode) })
	}
}

// Both modes use a temporary Chrome for Testing profile. No manifest is
// installed into the person's usual Chrome by this acceptance test.
func testBrowserBridgeEndToEnd(t *testing.T, mode string) {
	bin, chromium := os.Getenv("CLAWDLINE_BROWSER_E2E_BIN"), os.Getenv("CLAWDLINE_BROWSER_E2E_CHROMIUM")
	if bin == "" || chromium == "" {
		t.Skip("set CLAWDLINE_BROWSER_E2E_BIN and CLAWDLINE_BROWSER_E2E_CHROMIUM to run")
	}
	conversation := "20000000-0000-4000-8000-000000000001"
	live := session.Session{ID: "pane-browser", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: conversation, State: session.StateWorking, Label: "Browser test"}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	// Real paths: macOS's TMPDIR is under the /var symlink.
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	s := New(config.Config{Dir: dir, Port: port})
	s.BindRuntime(Runtime{Broker: browserTestBroker(t, dir, live)})
	f := newBrowserFixture(t, s)
	initialMode := mode
	if mode == "isolated" {
		initialMode = "native"
	}
	if _, err := nextconfig.Open(dir).Set(map[string]any{"browser_mode": initialMode}); err != nil {
		t.Fatal(err)
	}
	selectedBridge, err := s.Profiles().Channel(mode)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f.h}
	go srv.Serve(listener)
	t.Cleanup(func() { srv.Close() })

	// Pages to browse, served beside the daemon.
	pages := http.NewServeMux()
	pages.HandleFunc("/form", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width,initial-scale=1"><title>Form</title><body style="font:16px system-ui;margin:40px">
<h1>Sign in to the test site</h1>
<a href="/check-in" target="_blank" rel="noopener">Open check-in in a new tab</a>
<label>Name <input id=name aria-label="Name"></label><br><br>
<label>Password <input id=pw type=password aria-label="Password"></label><br><br>
<button id=go onclick="document.getElementById('out').textContent='Hello, '+document.getElementById('name').value">Continue</button>
<input type=password value="synthetic-unlabelled-password"><input placeholder="Code" value="synthetic-unlabelled-code"><p id=out></p><p id=layout></p><script>function layout(){document.getElementById('layout').textContent='Viewport '+innerWidth+' '+(/Android.*Mobile/.test(navigator.userAgent)?'mobile':'desktop')}window.onresize=layout;layout()</script><div id=shadowhost></div><button onclick="shadowhost.shadowRoot.firstChild.focus()">Focus custom password</button><button onclick="document.getElementById('out').textContent='Shadow length '+shadowhost.shadowRoot.firstChild.value.length">Check custom password</button><script>shadowhost.attachShadow({mode:'open'}).innerHTML='<input type=password>'</script></body>`))
	})
	pages.HandleFunc("/draft", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<!doctype html><meta charset="utf-8"><title>Drafts</title>
<body style="font:16px system-ui">
<section aria-labelledby="first"><h2 id="first">First draft</h2><p>Recipient One · Subject One</p><p>Draft saved</p>
<div contenteditable="true" aria-label="Message body" style="border:1px solid;min-height:30px">Original body one</div></section>
<section aria-labelledby="second"><h2 id="second">Second draft</h2><p>Recipient Two · Subject Two</p>
<div id="draft" contenteditable="true" aria-label="Message body" style="border:1px solid;min-height:30px"><p>Original body two</p><blockquote>Original quote</blockquote></div>
<label>Email address <input type="email"></label>
<label>Delivery type <select id="delivery"><option>Standard</option><option>Priority</option></select></label>
<label><input id="updates" type="checkbox"> Receive updates</label>
<label for="attachment">Supporting file</label><input hidden id="attachment" type="file">
<label>Private code <input id="code" autocomplete="one-time-code" value="synthetic-code-never-copy"></label>
<p role="status" id="saved"></p></section><p id="form-state"></p><p id="file-state"></p>
<div contenteditable="true" aria-label="Outer editor">Must stay <span contenteditable="true" tabindex="0" aria-label="Inner editor">Replace me</span> Also stays</div>
<script>
let timer;
draft.oninput=()=>{ saved.textContent="Saving"; clearTimeout(timer); timer=setTimeout(()=>saved.textContent="Draft saved", 250) };
function update() {document.getElementById("form-state").textContent=delivery.value+" / "+updates.checked}
delivery.onchange=update; updates.onchange=update;
attachment.onchange=async()=>{ const file=attachment.files[0]; document.getElementById("file-state").textContent=file.name+" / "+await file.text() };
</script>`))
	})

	pages.HandleFunc("/check-in", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte("<!doctype html><title>Check-in</title><h1>Continue check-in here</h1>"))
	})

	registerUploadFixture(pages)

	pageListener, _ := net.Listen("tcp", "127.0.0.1:0")
	pageSrv := &http.Server{Handler: pages}
	go pageSrv.Serve(pageListener)
	t.Cleanup(func() { pageSrv.Close() })
	formURL := "http://" + pageListener.Addr().String() + "/form"

	ext := browserlaunch.ExtensionDir(dir)
	if err := browserlaunch.WriteExtension(ext); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(ext))
	id := []byte(hex.EncodeToString(sum[:16]))
	for i, c := range id {
		v, _ := strconv.ParseUint(string(c), 16, 8)
		id[i] = byte('a' + v)
	}
	profile, _ := filepath.EvalSymlinks(t.TempDir())
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "CLAWDLINE_NEXT_DIR=" + dir,
		"CLAWDLINE_NEXT_PORT=" + strconv.Itoa(port), "CLAUDE_CODE_SESSION_ID=" + conversation}
	run := func(args ...string) (string, string, int) {
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		var out, errOut strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return out.String(), errOut.String(), code
	}
	if out, errOut, code := run("browser", "install-host", "--extension-id", string(id), "--chrome-dir", profile, "--mode", mode); code != 0 {
		t.Fatalf("install-host: %d %s %s", code, out, errOut)
	}
	if _, errOut, code := run("browser", "open", "--browser", mode, "--explicit", formURL); code == 0 || !strings.Contains(errOut, "browser_setup_required") {
		t.Fatalf("an explicit browser request bypassed missing setup: %d %s", code, errOut)
	}
	chrome := exec.Command(chromium, "--user-data-dir="+profile, "--load-extension="+ext, "--disable-extensions-except="+ext,
		"--headless=new", "--no-first-run", "--no-default-browser-check", "--use-mock-keychain", "--disable-features=OmniboxEverywhere", "--window-size=1280,860", "about:blank")
	// TestMain gives this package an empty HOME; --use-mock-keychain keeps
	// Chromium from stalling on the macOS keychain there. The launcher pins
	// the daemon itself, so the host needs nothing else from this environment.
	chrome.Env = os.Environ()
	logPath := filepath.Join(t.TempDir(), "chromium.log")
	logFile, _ := os.Create(logPath)
	chrome.Stderr = logFile
	chrome.Args = append(chrome.Args[:1], append([]string{"--enable-logging=stderr", "--v=0", "--remote-debugging-port=9357"}, chrome.Args[1:]...)...)
	if err := chrome.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { chrome.Process.Kill(); chrome.Wait() })
	deadline := time.Now().Add(20 * time.Second)
	ready := func() bool {
		if mode == "isolated" {
			return selectedBridge.SetupConnected()
		}
		return selectedBridge.Status().Connected
	}
	for !ready() {
		if time.Now().After(deadline) {
			data, _ := os.ReadFile(logPath)
			var lines []string
			for _, l := range strings.Split(string(data), "\n") {
				if strings.Contains(strings.ToLower(l), "native") || strings.Contains(l, "extension") || strings.Contains(l, "ERROR") {
					lines = append(lines, l)
				}
			}
			if len(lines) > 30 {
				lines = lines[len(lines)-30:]
			}
			targets := ""
			if res, err := http.Get("http://127.0.0.1:9357/json"); err == nil {
				var list []struct{ Type, URL string }
				json.NewDecoder(res.Body).Decode(&list)
				res.Body.Close()
				for _, l := range list {
					targets += l.Type + " " + l.URL + "\n"
				}
			}
			alive, _ := exec.Command("ps", "-p", strconv.Itoa(chrome.Process.Pid), "-o", "pid,stat,command").CombinedOutput()
			logData, _ := os.ReadFile(logPath)
			if len(logData) > 2000 {
				logData = logData[len(logData)-2000:]
			}
			t.Logf("targets:\n%s\nchromium process:\n%s\nlog tail:\n%s", targets, alive, logData)
			ps, _ := exec.Command("sh", "-c", "ps -ax -o pid,command | grep browser-host | grep -v grep").CombinedOutput()
			manifest, _ := os.ReadFile(filepath.Join(profile, "NativeMessagingHosts", "com.clawdline.browser.json"))
			t.Fatalf("the browser host never polled (id %s)\nprocesses:\n%s\nmanifest:\n%s\nChromium said:\n%s", id, ps, manifest, strings.Join(lines, "\n"))
		}
		time.Sleep(200 * time.Millisecond)
	}

	if mode == "isolated" {
		policy, err := s.Policy()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Profiles().DoSession(t.Context(), conversation, "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "", false); err != browserbridge.NativeTools {
			t.Fatalf("setup readiness granted Agent access: %v", err)
		}
		rec := f.serve(f.person(http.MethodPost, "/v1/browser/settings", `{"browser_enabled":true,"browser_notify_new_site":true}`, f.send))
		if rec.Code != http.StatusOK {
			t.Fatalf("Finish settings: %d %s", rec.Code, rec.Body)
		}
		deadline = time.Now().Add(10 * time.Second)
		for !selectedBridge.Status().Connected {
			if time.Now().After(deadline) {
				t.Fatal("host did not enter operational mode after consent")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	host := selectedBridge.Status().Host
	if host.Mode != mode || host.Profile != profile {
		t.Fatalf("native host binding: %+v, expected %s %s", host, mode, profile)
	}
	mustJSON := func(name, out, errOut string, code int, into any) {
		t.Helper()
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", name, code, errOut)
		}
		if into != nil && json.Unmarshal([]byte(out), into) != nil {
			t.Fatalf("%s: not JSON: %s", name, out)
		}
	}
	var opened struct {
		Value struct {
			Tab   int    `json:"tab"`
			Title string `json:"title"`
		} `json:"value"`
	}
	out, errOut, code := run("browser", "open", formURL)
	mustJSON("open", out, errOut, code, &opened)
	if opened.Value.Tab == 0 || opened.Value.Title != "Form" {
		t.Fatalf("open: %s", out)
	}
	out, errOut, code = run("browser", "viewport", "mobile")
	mustJSON("mobile viewport", out, errOut, code, nil)
	var mobilePage struct {
		Value struct {
			Text string `json:"text"`
		} `json:"value"`
	}
	out, errOut, code = run("browser", "read")
	mustJSON("mobile layout", out, errOut, code, &mobilePage)
	if !strings.Contains(mobilePage.Value.Text, "Viewport 390 mobile") {
		t.Fatalf("the site did not reflow into mobile mode: %s", mobilePage.Value.Text)
	}
	mobileShot := filepath.Join(t.TempDir(), "mobile.jpg")
	out, errOut, code = run("browser", "screenshot", "--out", mobileShot)
	mustJSON("mobile screenshot", out, errOut, code, nil)
	mobileData, _ := os.ReadFile(mobileShot)
	imageSize, err := jpeg.DecodeConfig(bytes.NewReader(mobileData))
	if err != nil || imageSize.Width != 390 || imageSize.Height != 720 {
		t.Fatalf("mobile screenshot: %+v %v", imageSize, err)
	}
	out, errOut, code = run("browser", "click", "Name")
	mustJSON("mobile click Name", out, errOut, code, nil)
	out, errOut, code = run("browser", "viewport", "desktop")
	mustJSON("desktop viewport", out, errOut, code, nil)
	var page struct {
		Value struct {
			Text     string `json:"text"`
			Elements []struct {
				Label string `json:"label"`
			} `json:"elements"`
		} `json:"value"`
	}
	out, errOut, code = run("browser", "read")
	mustJSON("read", out, errOut, code, &page)
	if strings.Contains(string(out), "synthetic-unlabelled-password") || strings.Contains(string(out), "synthetic-unlabelled-code") {
		t.Fatal("read exposed form field values")
	}
	if !strings.Contains(page.Value.Text, "Sign in to the test site") || len(page.Value.Elements) < 3 {
		t.Fatalf("read: %s", out)
	}
	out, errOut, code = run("browser", "click", "Name")
	mustJSON("click Name", out, errOut, code, nil)
	out, errOut, code = run("browser", "type", "王小明")
	mustJSON("type", out, errOut, code, nil)
	out, errOut, code = run("browser", "click", "Password")
	mustJSON("click Password", out, errOut, code, nil)
	out, errOut, code = run("browser", "type", "hunter2")
	mustJSON("type password", out, errOut, code, nil)
	out, errOut, code = run("browser", "click", "Continue")
	mustJSON("click Continue", out, errOut, code, nil)
	out, errOut, code = run("browser", "read")
	mustJSON("read after", out, errOut, code, &page)
	if !strings.Contains(page.Value.Text, "Hello, 王小明") {
		t.Fatalf("the form did not receive the typed Chinese name: %s", page.Value.Text)
	}

	const shadowText = "shadow-audit-check"
	out, errOut, code = run("browser", "click", "Focus custom password")
	mustJSON("focus custom password", out, errOut, code, nil)
	out, errOut, code = run("browser", "type", shadowText)
	mustJSON("type custom password", out, errOut, code, nil)
	out, errOut, code = run("browser", "click", "Check custom password")
	mustJSON("check custom password", out, errOut, code, nil)
	out, errOut, code = run("browser", "read")
	mustJSON("read custom password length", out, errOut, code, &page)
	if !strings.Contains(page.Value.Text, "Shadow length "+strconv.Itoa(len(shadowText))) {
		t.Fatalf("custom field did not receive input: %s", page.Value.Text)
	}
	shot := filepath.Join(t.TempDir(), "tab.jpg")
	out, errOut, code = run("browser", "screenshot", "--out", shot)
	mustJSON("screenshot", out, errOut, code, nil)
	if data, err := os.ReadFile(shot); err != nil || len(data) < 1000 || data[0] != 0xFF || data[1] != 0xD8 {
		t.Fatalf("screenshot is not a JPEG: %v %d bytes", err, len(data))
	}
	if keep := os.Getenv("CLAWDLINE_BROWSER_E2E_SHOT"); keep != "" {
		data, _ := os.ReadFile(shot)
		os.WriteFile(keep, data, 0o644)
	}

	out, errOut, code = run("browser", "click", "Open check-in in a new tab")
	mustJSON("open check-in from the website", out, errOut, code, nil)
	var checkInTab int
	waitForChromeGroupTest(t, "the conversation could not see the website's new tab", func() bool {
		for _, tab := range selectedBridge.Status().Tabs {
			if tab.Tab != opened.Value.Tab && tab.Conversation == conversation && tab.Current {
				checkInTab = tab.Tab
				return true
			}
		}
		return false
	})
	policy, err := s.Policy()
	if err != nil {
		t.Fatal(err)
	}
	tabArgs, _ := json.Marshal(map[string]int{"tab": checkInTab})
	out, errOut, code = run("browser", "read")
	mustJSON("continue in the website's new current tab", out, errOut, code, &page)
	if !strings.Contains(page.Value.Text, "Continue check-in here") {
		t.Fatalf("default read stayed in the original tab: %s", out)
	}
	rawCheckIn, err := s.Profiles().DoOwned(t.Context(), conversation, "read", tabArgs, policy, "")
	if err != nil || !bytes.Contains(rawCheckIn, []byte("Continue check-in here")) {
		t.Fatalf("read check-in with Bot ownership rules: %s %v", rawCheckIn, err)
	}
	out, errOut, code = run("browser", "release", "--tab", strconv.Itoa(checkInTab))
	mustJSON("release check-in", out, errOut, code, nil)

	if mode == "user_chrome" {
		testExistingChromeTabShare(t, s.Profiles(), selectedBridge, policy, conversation, opened.Value.Tab, formURL, "http://"+pageListener.Addr().String()+"/check-in")
	}

	// The live panel's own view: the page's CSS size comes with the picture,
	// so a tap on it can become a click at the same point.
	raw, err := selectedBridge.PersonDoForMode(context.Background(), "screenshot", opened.Value.Tab, nil, mode)
	var view struct {
		Width, Height int
		Data, Title   string
		Editables     []struct {
			X, Y, Width, Height float64
			Kind                string
		}
	}
	if err != nil || json.Unmarshal(raw, &view) != nil || view.Width < 300 || view.Height < 200 || view.Data == "" || view.Title != "Form" {
		t.Fatalf("person screenshot: %v %d×%d title %q", err, view.Width, view.Height, view.Title)
	}
	if len(view.Editables) < 4 {
		t.Fatalf("native keyboard geometry is missing: %+v", view.Editables)
	}
	geometry, _ := json.Marshal(view.Editables)
	for _, secret := range []string{"hunter2", "synthetic-unlabelled-password", "synthetic-unlabelled-code"} {
		if strings.Contains(string(geometry), secret) {
			t.Fatal("keyboard geometry exposed a field value")
		}
	}
	if _, err := selectedBridge.PersonDoForMode(context.Background(), "click", opened.Value.Tab, json.RawMessage(`{"x":10,"y":10}`), mode); err == nil {
		t.Fatal("the person clicked without taking the tab over")
	}

	// The person takes the tab over: the agent is refused and learns why.
	selectedBridge.SetPersonControlForMode(opened.Value.Tab, true, mode)
	for _, field := range view.Editables {
		if field.Kind != "password" {
			continue
		}
		args, _ := json.Marshal(map[string]float64{"x": field.X + field.Width/2, "y": field.Y + field.Height/2})
		answer, err := selectedBridge.PersonDoForMode(context.Background(), "click", opened.Value.Tab, args, mode)
		var focus struct {
			Editable string `json:"editable"`
		}
		if err != nil || json.Unmarshal(answer, &focus) != nil || focus.Editable != "password" {
			t.Fatalf("native focused field: %s %v", answer, err)
		}
		break
	}
	if _, err := selectedBridge.PersonDoForMode(context.Background(), "key", opened.Value.Tab, json.RawMessage(`{"key":"Tab"}`), mode); err != nil {
		t.Fatalf("the person's key during takeover: %v", err)
	}
	if _, errOut, code := run("browser", "read"); code == 0 || !strings.Contains(errOut, "browser_person_controlling") {
		t.Fatalf("during takeover: %d %s", code, errOut)
	}
	selectedBridge.SetPersonControlForMode(opened.Value.Tab, false, mode)
	// The emergency stop: an agent may stop, but not resume.
	if out, errOut, code := run("browser", "stop"); code != 0 {
		t.Fatalf("stop: %s %s", out, errOut)
	}
	if _, errOut, code := run("browser", "read"); code == 0 || !strings.Contains(errOut, "browser_stopped") {
		t.Fatalf("after stop: %d %s", code, errOut)
	}
	s.Profiles().SetStopped(false)

	var audit struct {
		Rows []struct {
			Op       string `json:"op"`
			Text     string `json:"text"`
			TextLen  int    `json:"text_length"`
			Password bool   `json:"password"`
			Site     string `json:"site"`
			Target   string `json:"target"`
		} `json:"rows"`
	}
	out, errOut, code = run("browser", "audit", "--limit", "50")
	mustJSON("audit", out, errOut, code, &audit)
	var typedName, typedPassword, typedShadow, clickedContinue bool
	for _, r := range audit.Rows {
		if r.Op == "type" && r.Text == "" && r.Password && r.TextLen == 3 {
			typedName = true
		}
		if r.Op == "type" && r.Password && r.Text == "" && r.TextLen == 7 {
			typedPassword = true
		}
		if r.Op == "type" && r.Password && r.Text == "" && r.TextLen == len(shadowText) {
			typedShadow = true
		}
		if r.Op == "type" && r.Text != "" {
			t.Fatal("typing retained plaintext")
		}
		if r.Op == "click" && r.Target == "Continue" && r.Site == "127.0.0.1" {
			clickedContinue = true
		}
	}
	if !typedName || !typedPassword || !typedShadow || !clickedContinue {
		t.Fatalf("audit is missing a row (name %v, password %v, continue %v): %s", typedName, typedPassword, clickedContinue, out)
	}
	journalDir := dir
	if mode != s.Profiles().Legacy().Mode() {
		journalDir = filepath.Join(dir, "browser-profiles", mode)
	}
	disk, err := os.ReadFile(filepath.Join(journalDir, browserbridge.JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"王小明", "hunter2", shadowText} {
		if bytes.Contains(disk, []byte(text)) {
			t.Fatal("typed text reached disk audit")
		}
	}
	t.Logf("audit rows: %d; ordinary and custom password inputs remain private on disk", len(audit.Rows))
	out, errOut, code = run("browser", "close")
	mustJSON("close", out, errOut, code, nil)
	testBrowserEditing(t, selectedBridge, mode, strings.TrimSuffix(formURL, "/form")+"/draft", journalDir, run)
	testBrowserFileUpload(t, s, run, mode, strings.TrimSuffix(formURL, "/form")+"/upload")

	var remaining struct {
		Value struct {
			Tabs []struct{ Tab int } `json:"tabs"`
		} `json:"value"`
	}
	out, errOut, code = run("browser", "tabs")
	mustJSON("tabs after close", out, errOut, code, &remaining)
	if len(remaining.Value.Tabs) != 0 {
		t.Fatalf("Chrome kept the closed tab: %s", out)
	}
	if len(selectedBridge.Status().Tabs) != 0 {
		t.Fatal("closed tab ownership remained")
	}
	testAgentTabBudget(t, run, s.Profiles(), policy, conversation, formURL)
	if mode == "isolated" {
		testConcurrentNativeProfiles(t, s, bin, chromium, ext, string(id), formURL, run)
	}
}

func testAgentTabBudget(t *testing.T, run func(...string) (string, string, int), profiles *browserbridge.Profiles, policy browserpolicy.Policy, owner, address string) {
	t.Helper()
	tabs := make([]int, 0, browserbridge.MaxAgentTabs)
	for range browserbridge.MaxAgentTabs {
		out, errs, code := run("browser", "open", address)
		var receipt struct {
			Value struct{ Tab int }
		}
		if code != 0 || json.Unmarshal([]byte(out), &receipt) != nil || receipt.Value.Tab <= 0 {
			t.Fatalf("open within tab budget: %d %s %s", code, out, errs)
		}
		tabs = append(tabs, receipt.Value.Tab)
	}
	if out, errs, code := run("browser", "open", address); code == 0 || !strings.Contains(errs, "browser_tab_limit") {
		t.Fatalf("extra open did not return the typed limit: %d %s %s", code, out, errs)
	}
	reuse := json.RawMessage(fmt.Sprintf(`{"tab":%d,"url":%q}`, tabs[0], address+"?reused"))
	var moved struct {
		Tab int
		URL string
	}
	value, err := profiles.DoOwned(t.Context(), owner, "navigate", reuse, policy, "")
	if err != nil || json.Unmarshal(value, &moved) != nil || moved.Tab != tabs[0] || moved.URL != address+"?reused" {
		t.Fatalf("Bot navigation did not reuse the original tab: %s %v", value, err)
	}
	for _, tab := range tabs {
		if out, errs, code := run("browser", "close", "--tab", strconv.Itoa(tab)); code != 0 {
			t.Fatalf("close a tab within the budget: %d %s %s", code, out, errs)
		}
	}
}

func testBrowserEditing(t *testing.T, bridge *browserbridge.Bridge, mode, url, journalDir string, run func(...string) (string, string, int)) {
	t.Helper()
	call := func(args ...string) map[string]any {
		t.Helper()
		out, stderr, code := run(append([]string{"browser"}, args...)...)
		var receipt struct {
			Value map[string]any `json:"value"`
		}
		if code != 0 || json.Unmarshal([]byte(out), &receipt) != nil || receipt.Value == nil {
			t.Fatalf("browser %s: exit %d, %s %s", args[0], code, out, stderr)
		}
		return receipt.Value
	}
	reject := func(reason string, args ...string) {
		t.Helper()
		if _, stderr, code := run(append([]string{"browser"}, args...)...); code == 0 || !strings.Contains(stderr, reason) {
			t.Fatalf("browser %s should refuse %s: exit %d %s", args[0], reason, code, stderr)
		}
	}
	check := func(receipt map[string]any, key string, expected any) {
		t.Helper()
		if receipt[key] != expected {
			t.Fatalf("expected %s = %v, receipt %v", key, expected, receipt)
		}
	}
	tab := int(call("open", url)["tab"].(float64))
	reject("browser_element_ambiguous", "click", "Message body")
	check(call("click", "--within", "Second draft", "Message body"), "clicked", "Message body")
	reject("browser_element_ambiguous", "fill", "--label", "Message body", "--text", "wrong draft")
	const template = "測試草稿第一行\nSecond line of template"
	check(call("fill", "--within", "Second draft", "--label", "Message body", "--text", template), "verified", true)
	check(call("wait", "--within", "Second draft", "Draft saved"), "matched", true)
	check(call("wait", "--label", "Message body", "--within", "Second draft"), "matched", true)
	page := call("read")
	if visible := page["text"].(string); strings.Count(visible, "Draft saved") != 2 ||
		!strings.Contains(visible, "Recipient Two · Subject Two") ||
		!strings.Contains(visible, "Original body one") || strings.Contains(visible, "Original quote") {
		t.Fatalf("wrong draft or surrounding content changed: %s", visible)
	}
	check(call("key", "Meta+A"), "selected", true)
	check(call("key", "Cmd+C"), "text", template)
	check(call("copy", "--label", "Recipient Two · Subject Two"), "text", "Recipient Two · Subject Two")
	check(call("key", "Ctrl+X"), "text", template)
	check(call("key", "⌘Z"), "applied", true)
	check(call("key", "SelectAll"), "selected", true)
	check(call("copy"), "text", template)
	check(call("key", "⇧⌘Z"), "applied", true)
	check(call("paste", "--text", "synthetic-paste-text"), "applied", true)
	check(call("key", "SelectAll"), "selected", true)
	check(call("cut"), "text", "synthetic-paste-text")
	check(call("key", "--text", "synthetic-key-paste", "Command+V"), "applied", true)

	check(call("fill", "--label", "Email address", "--text", "test@example.test"), "verified", true)
	check(call("select", "--label", "Delivery type", "Priority"), "verified", true)
	check(call("check", "--label", "Receive updates", "true"), "checked", true)
	check(call("check", "--label", "Receive updates", "true"), "verified", true)
	check(call("wait", "Priority / true"), "matched", true)
	check(call("check", "--label", "Receive updates", "false"), "checked", false)
	check(call("fill", "--label", "Inner editor", "--text", "Replacement"), "verified", true)
	if visible := call("read")["text"].(string); !strings.Contains(visible, "Must stay Replacement Also stays") {
		t.Fatalf("editing a nested field changed its parent: %s", visible)
	}

	attachment := filepath.Join(t.TempDir(), "fixture.txt")
	if err := os.WriteFile(attachment, []byte("synthetic attachment contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(call("upload", "--label", "Supporting file", attachment), "attached", true)
	check(call("wait", "fixture.txt / synthetic attachment contents"), "matched", true)
	call("key", "--label", "Private code", "SelectAll")
	reject("browser_field_unavailable", "copy")
	reject("browser_field_unavailable", "cut")
	call("key", "--label", "Message body", "--within", "Second draft", "SelectAll")

	if err := bridge.SetPersonControlForMode(tab, true, mode); err != nil {
		t.Fatal(err)
	}
	reject("browser_person_controlling", "key", "Clear")
	for _, key := range []string{"SelectAll", "Clear", "Undo", "Redo"} {
		args, _ := json.Marshal(map[string]string{"key": key})
		if _, err := bridge.PersonDoForMode(t.Context(), "key", tab, args, mode); err != nil {
			t.Fatalf("person %s: %v", key, err)
		}
	}
	if err := bridge.SetPersonControlForMode(tab, false, mode); err != nil {
		t.Fatal(err)
	}
	if visible := call("read")["text"].(string); strings.Contains(visible, "synthetic-key-paste") ||
		!strings.Contains(visible, "Original body one") || !strings.Contains(visible, "Recipient Two · Subject Two") {
		t.Fatalf("the person's edit changed the wrong content: %s", visible)
	}
	call("close")
	journal, err := os.ReadFile(filepath.Join(journalDir, browserbridge.JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"Second line of template", "synthetic-paste-text", "synthetic-key-paste", "synthetic-code-never-copy"} {
		if bytes.Contains(journal, []byte(private)) {
			t.Fatal("private editing data reached the browser journal")
		}
	}
	t.Log("draft editing, waiting, form controls, attachments, and takeover passed through real Chrome")
}

// Keep the first real host running while a second temporary profile connects.
// Explicit CLI selection must not change the machine's automatic preference.
func testConcurrentNativeProfiles(t *testing.T, s *Service, bin, chromium, extension, id, page string, run func(...string) (string, string, int)) {
	t.Helper()
	profile, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := browserlaunch.InstallHostForMode(s.cfg.Dir, s.cfg.Port, bin, id, profile, "user_chrome"); err != nil {
		t.Fatal(err)
	}
	chrome := exec.Command(chromium, "--user-data-dir="+profile, "--load-extension="+extension, "--disable-extensions-except="+extension, "--headless=new", "--no-first-run", "--no-default-browser-check", "--use-mock-keychain", "--disable-features=OmniboxEverywhere", "about:blank")
	if err := chrome.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chrome.Process.Kill(); _ = chrome.Wait() })
	deadline := time.Now().Add(20 * time.Second)
	for !s.Profiles().Ready("user_chrome") {
		if time.Now().After(deadline) {
			t.Fatal("second native profile never connected")
		}
		time.Sleep(50 * time.Millisecond)
	}
	before, err := os.ReadFile(filepath.Join(s.cfg.Dir, nextconfig.FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"isolated", "user_chrome"} {
		out, errs, code := run("browser", "open", "--browser", mode, "--explicit", page)
		if code != 0 {
			t.Fatalf("explicit %s open: %d %s %s", mode, code, out, errs)
		}
	}
	isolated, _ := s.Profiles().Channel("isolated")
	usual, _ := s.Profiles().Channel("user_chrome")
	if len(isolated.Status().Tabs) != 1 || len(usual.Status().Tabs) != 1 {
		t.Fatal("switching lost a profile's owned tab")
	}
	after, err := os.ReadFile(filepath.Join(s.cfg.Dir, nextconfig.FileName))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("explicit native-profile selection changed machine settings", err)
	}
	for _, mode := range []string{"user_chrome", "isolated"} {
		out, errs, code := run("browser", "read", "--browser", mode, "--explicit")
		if code != 0 || !strings.Contains(out, "Sign in to the test site") {
			t.Fatalf("%s lost its page: %d %s %s", mode, code, out, errs)
		}
		out, errs, code = run("browser", "close", "--browser", mode, "--explicit")
		if code != 0 {
			t.Fatalf("%s native close: %d %s %s", mode, code, out, errs)
		}
	}
	if len(isolated.Status().Tabs) != 0 || len(usual.Status().Tabs) != 0 {
		t.Fatal("native profile close left owned tabs")
	}
	t.Log("Both real temporary Chrome profiles connected concurrently; explicit CLI choices kept global settings and closed their own tabs")
}

func waitForChromeGroupTest(t *testing.T, failure string, predicate func() bool) {
	t.Helper()
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		if predicate() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(failure)
}

func testExistingChromeTabShare(t *testing.T, profiles *browserbridge.Profiles, bridge *browserbridge.Bridge, policy browserpolicy.Policy, owner string, root int, rootURL, address string) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Log("existing-tab Chrome fixture needs Node with WebSocket support")
		return
	}
	eval := func(expression string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		const script = `
const targets = await (await fetch("http://127.0.0.1:9357/json/list")).json();
const worker = targets.find(target => target.type === "service_worker" && target.url.endsWith("/worker.js"));
const socket = new WebSocket(worker.webSocketDebuggerUrl);
try {
  await new Promise((resolve, reject) => {
    socket.onopen = () => socket.send(JSON.stringify({
      id: 1, method: "Runtime.evaluate",
      params: { expression: process.argv[1], awaitPromise: true, returnByValue: true },
    }));
    socket.onerror = reject;
    socket.onmessage = ({data}) => {
      const message = JSON.parse(data);
      if (message.id !== 1) return;
      if (message.error || message.result.exceptionDetails) reject(new Error(data));
      else { console.log(JSON.stringify(message.result.result.value)); resolve(); }
    };
  });
} finally { socket.close(); }`
		raw, err := exec.CommandContext(ctx, "node", "--input-type=module", "-e", script, expression).CombinedOutput()
		if err != nil {
			t.Fatalf("Chrome group fixture: %v %s", err, raw)
		}
		return strings.TrimSpace(string(raw))
	}

	var fixture struct {
		Tab, Group   int
		Title, Color string
	}
	// Chrome starts with a separate, unrelated window. Move an existing tab
	// into the agent window first to prove co-location does not grant access.
	expression := `(async () => {
		const source = await chrome.tabs.get(` + strconv.Itoa(root) + `);
		const group = await chrome.tabGroups.get(source.groupId);
		const original = (await chrome.tabs.query({url:"about:blank"}))[0];
		const other = await chrome.tabs.create({windowId:original.windowId,url:` + strconv.Quote(address) + `});
		await chrome.tabs.move(other.id, {windowId:source.windowId,index:-1});
		return {tab:other.id,group:group.id,title:group.title,color:group.color};
	})()`
	if err := json.Unmarshal([]byte(eval(expression)), &fixture); err != nil || fixture.Tab <= 0 ||
		fixture.Title != "Clawdline · "+strconv.Itoa(root) || fixture.Color != "blue" {
		t.Fatalf("expected Chrome's labeled blue group and an unrelated tab: %+v %v", fixture, err)
	}
	args, _ := json.Marshal(map[string]int{"tab": fixture.Tab})
	read := func(conversation string) (json.RawMessage, error) {
		return profiles.DoOwned(t.Context(), conversation, "read", args, policy, "")
	}
	if _, err := read(owner); err != browserbridge.OtherSessionsTab {
		t.Fatalf("the existing tab was exposed before sharing: %v", err)
	}
	eval("chrome.tabs.group({tabIds:" + strconv.Itoa(fixture.Tab) + ",groupId:" + strconv.Itoa(fixture.Group) + "})")
	waitForChromeGroupTest(t, "Chrome did not share the existing tab", func() bool {
		return bridge.OwnerOf(fixture.Tab) == owner
	})
	waitForChromeGroupTest(t, "the owner could not read the shared page", func() bool {
		raw, err := read(owner)
		return err == nil && bytes.Contains(raw, []byte("Continue check-in here"))
	})
	if _, err := read("bot-another-conversation"); err != browserbridge.OtherSessionsTab {
		t.Fatalf("another Bot could access the shared tab: %v", err)
	}
	if _, err := profiles.DoOwned(t.Context(), owner, "close", args, policy, ""); err != browserbridge.SharedTabClose {
		t.Fatalf("the Bot could close the person's shared tab: %v", err)
	}
	eval("chrome.tabs.ungroup(" + strconv.Itoa(fixture.Tab) + ").then(() => true)")
	waitForChromeGroupTest(t, "Chrome did not withdraw the tab share", func() bool {
		return bridge.OwnerOf(fixture.Tab) == ""
	})
	if _, err := read(owner); err != browserbridge.OtherSessionsTab {
		t.Fatalf("the Bot retained access after ungrouping: %v", err)
	}
	if got := eval("chrome.tabs.get(" + strconv.Itoa(fixture.Tab) + ").then(tab => tab.url)"); got != strconv.Quote(address) {
		t.Fatalf("ungrouping changed or closed the existing tab: %s", got)
	}
	if got := eval("chrome.tabs.get(" + strconv.Itoa(root) + ").then(tab => tab.url)"); got != strconv.Quote(rootURL) {
		t.Fatalf("sharing changed the original tab: %s", got)
	}
}
