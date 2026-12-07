package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/browserbridge"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type routineChromeProvider struct {
	routineHumanProvider
	url    string
	hold   <-chan struct{}
	opened chan error
}

type routineChromeSession struct {
	*routineHumanSession
	provider *routineChromeProvider
}

func (p *routineChromeProvider) Open(_ context.Context, q app.OpenRequest, _ func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	return &routineChromeSession{routineHumanSession: &routineHumanSession{q: q, p: &p.routineHumanProvider}, provider: p}, nil
}

func (s *routineChromeSession) Send(_ context.Context, _ app.PromptRequest) (app.PendingPrompt, error) {
	return s, nil
}

func (s *routineChromeSession) Wait(ctx context.Context) (app.PromptResult, error) {
	if s.q.Binding.SessionSlot == "" {
		return app.PromptResult{FinalText: "Main session ready"}, nil
	}
	p := s.provider
	browser, ok := s.q.Tools.(app.BrowserTools)
	if !ok {
		err := fmt.Errorf("browser tools missing from routine slot")
		p.opened <- err
		return app.PromptResult{}, err
	}
	args, _ := json.Marshal(map[string]string{"url": p.url})
	_, err := browser.BrowserCommand(ctx, app.BrowserCommand{Op: "open", Args: args})
	if err == nil {
		read, readErr := browser.BrowserCommand(ctx, app.BrowserCommand{Op: "read"})
		err = readErr
		if err == nil && !strings.Contains(string(read.Value), "Scoped routine marker") {
			err = fmt.Errorf("routine could not read the opened page: %s", read.Value)
		}
	}
	p.opened <- err
	if err != nil {
		return app.PromptResult{}, err
	}
	select {
	case <-p.hold:
		return app.PromptResult{FinalText: "Read the routine tab"}, nil
	case <-ctx.Done():
		return app.PromptResult{}, ctx.Err()
	}
}

// TestRoutineAgainstIsolatedChrome uses the production HTTP Server, Host,
// Bridge, native messaging host and worker, with a scripted provider.
func RunRoutineAgainstIsolatedChrome(t *testing.T, mount MountBrowser) {
	bin, chromium := os.Getenv("CLAWDLINE_BROWSER_E2E_BIN"), os.Getenv("CLAWDLINE_BROWSER_E2E_CHROMIUM")
	if bin == "" || chromium == "" {
		t.Skip("set CLAWDLINE_BROWSER_E2E_BIN and CLAWDLINE_BROWSER_E2E_CHROMIUM")
	}
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	f := newPAServerFixture(t, true)
	f.mountBrowser(mount)
	t.Setenv("CLAWDLINE_NEXT_DIR", f.s.cfg.Dir)
	if _, err := f.s.settingsFile().Set(map[string]any{"browser_policy": json.RawMessage(`{"order":["isolated","native","user_chrome"],"automatic":{"native":false,"isolated":true,"user_chrome":false}}`)}); err != nil {
		t.Fatal(err)
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<h1>Scoped routine marker</h1>")
	}))
	defer site.Close()
	target, sentinel := site.URL+"/routine", site.URL+"/person"
	hold := make(chan struct{})
	provider := &routineChromeProvider{url: target, hold: hold, opened: make(chan error, 1)}
	f.s.projectAssistants.provider = func() (app.Provider, error) { return provider, nil }
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	server := httptest.NewServer(f.h)
	defer server.Close()

	profile, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := exec.Command(bin, "browser", "prepare", "--mode", "user_chrome").Output()
	if err != nil {
		t.Fatal(err)
	}
	var extension struct {
		Directory string `json:"directory"`
		ID        string `json:"extension_id"`
	}
	if err := json.Unmarshal(prepared, &extension); err != nil || extension.Directory == "" || extension.ID == "" {
		t.Fatalf("prepare extension: %s (%v)", prepared, err)
	}
	listen, _ := url.Parse(server.URL)
	install := exec.Command(bin, "browser", "install-host", "--mode", "isolated", "--extension-id", extension.ID, "--chrome-dir", profile)
	install.Env = append(os.Environ(), "CLAWDLINE_NEXT_PORT="+listen.Port())
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("install test host: %v (%s)", err, out)
	}
	ext := extension.Directory
	logPath := filepath.Join(t.TempDir(), "chrome.log")
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	chrome := exec.Command(chromium, "--headless=new", "--remote-debugging-port=0", "--user-data-dir="+profile,
		"--load-extension="+ext, "--disable-extensions-except="+ext, "--no-first-run", "--no-default-browser-check",
		"--use-mock-keychain", "--disable-features=OmniboxEverywhere", sentinel)
	chrome.Stderr = log
	if err := chrome.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = chrome.Process.Kill(); _ = chrome.Wait() }()
	bridge, err := f.s.browserService().Profiles().Channel("isolated")
	if err != nil {
		t.Fatal(err)
	}
	eventuallyWithin := func(wait time.Duration, name string, check func() bool) {
		t.Helper()
		for end := time.Now().Add(wait); time.Now().Before(end); {
			if check() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		tail, _ := os.ReadFile(logPath)
		t.Fatalf("%s: %s", name, tail)
	}
	eventuallyWithin((browserbridge.HostPollSeconds+10)*time.Second, "Chrome native host did not advertise scoped tabs", func() bool {
		status := bridge.Status()
		return status.Connected && status.Host.ScopedTabs == "1"
	})
	eventually := func(name string, check func() bool) {
		t.Helper()
		eventuallyWithin(12*time.Second, name, check)
	}
	tabs := func() map[string]bool {
		body, err := os.ReadFile(filepath.Join(profile, "DevToolsActivePort"))
		if err != nil {
			return nil
		}
		debugPort, _, _ := strings.Cut(string(body), "\n")
		client := &http.Client{Timeout: time.Second}
		res, err := client.Get("http://127.0.0.1:" + debugPort + "/json/list")
		if err != nil {
			return nil
		}
		defer res.Body.Close()
		var list []struct{ Type, URL string }
		if json.NewDecoder(res.Body).Decode(&list) != nil {
			return nil
		}
		pages := map[string]bool{}
		for _, tab := range list {
			if tab.Type == "page" {
				pages[tab.URL] = true
			}
		}
		return pages
	}
	eventually("pre-existing tab missing", func() bool { return tabs()[sentinel] })
	paServerOK(t, f.send(t, f.local, "routine-chrome-main"))
	routineHumanIdle(t, f)
	base := "/v1/project-assistants/" + f.key.BotID + "/routines"
	page := routineHumanPage(t, f, server, "", "", 100)
	save := contract.ProjectAssistantRoutineSaveRequest{
		Command: f.command(pa.EditOperation, "scoped-save"), Fence: page.Fence,
		Name: "Scoped Chrome", Instruction: "Read the local page", TimeoutSeconds: 30,
		Triggers: []contract.ProjectAssistantRoutineTrigger{{Type: "interval", Seconds: 3600}},
	}
	if status, raw := routineHumanTCP(t, f, server, "POST", base, f.local, save); status != 200 {
		t.Fatalf("save: %d %s", status, raw)
	}
	page = routineHumanPage(t, f, server, "", "", 100)
	def := page.Definitions[0]
	run := contract.ProjectAssistantRoutineActionRequest{
		Command: f.command(pa.EditOperation, "scoped-run"), Fence: page.Fence, ID: def.ID, ExpectedRevision: def.Version,
	}
	if status, raw := routineHumanTCP(t, f, server, "POST", base+"/"+def.ID+"/runs", f.local, run); status != 200 {
		t.Fatalf("run: %d %s", status, raw)
	}
	select {
	case err := <-provider.opened:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("routine did not complete open and read")
	}
	eventually("test tabs did not coexist while the routine was live", func() bool {
		got := tabs()
		return got[sentinel] && got[target]
	})
	close(hold)
	eventually("routine result was not stored", func() bool {
		page := routineHumanPage(t, f, server, def.ID, "", 100)
		return len(page.Runs) == 1 && page.Runs[0].State == "succeeded" && page.Runs[0].Result == "Read the routine tab"
	})
	eventuallyWithin((browserbridge.HostPollSeconds+10)*time.Second, "only the routine tab should close", func() bool {
		got := tabs()
		return got[sentinel] && !got[target]
	})
	t.Log("isolated Chrome: routine opened and read local page; the routine tab closed after success and the pre-existing tab stayed open")
}
