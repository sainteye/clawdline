package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/browserlaunch"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/config"
)

// browserCommand is `clawdline browser <op>`: an agent's use of the person's
// Chrome through the daemon and the Clawdline extension (docs/browser.md).
func browserCommand(args []string) {
	os.Exit(runBrowser(args, os.Getenv, os.Stdout, os.Stderr))
}

const browserUsage = `usage: clawdline browser <command>
  status                         whether the extension is connected and browser use is on
  prepare --mode user_chrome     prepare an extension folder without changing your Chrome
  launch [--browser PATH]        start Clawdline's own Chromium with the extension already in it
  install-host [--mode isolated|user_chrome] --extension-id ID [--chrome-dir PATH]
                                 connect the extension to the selected Chrome user-data directory
  open <url>                     open a new tab for this Session
  open --browser isolated --explicit <url>
                                 honor the person's explicit test-Chrome request for this Session
  --browser <mode>                choose an automatically allowed browser for an action
  --explicit                      use that browser for this Session at the person's explicit request;
                                 does not change global switches or bypass setup or emergency stop
  tabs                           list the tabs this Session may use
  navigate [--tab N] <url>       go to a new address in an existing tab
  read [--tab N]                 the page's text and the elements that can be pressed or filled
  click <text> | --x N --y N     press the element whose label is <text>, or a point
  type <text> | --stdin          type into the focused field (Chinese included); --stdin reads a
                                 Secret Handoff: clawdline secret run <note> -- clawdline browser type --stdin
  key <name>                     Enter, Tab, Backspace, Escape, ArrowDown, ArrowUp, PageDown, PageUp
  fill --label <field> --text <text>  replace the field; empty text clears it
  key SelectAll|Clear|Copy|Cut|Undo|Redo  edit the active field or use --label
  paste --text <text>            insert specified text; no system clipboard access
  select --label <field> <option>  choose an option by its label
  check --label <field> <true|false>  set a checkbox or radio button
  wait <visible text> | --label <element>  wait for the page to show it
  upload --label <field> [--drop|--picker] <file>...  attach local files to a file field, picker button or drop zone
  --within <name>                scope a field label to a named form, dialog or section
  scroll <down|up>               scroll the page by about one screen
  viewport <mobile|desktop>      switch this tab's responsive layout and browser user agent
  screenshot [--out FILE]        save a JPEG of the tab and print its path
  close [--tab N]                close a tab owned by this Session
  release                        stop using this Session's tab (the tab stays open)
  stop                           stop all browser use until the person resumes it
  audit [--limit N]              what this Session did in the browser`

func runBrowser(args []string, getenv func(string) string, out, errOut io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, cliCopy("core", "browser.usage", browserUsage))
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	if args[0] == "prepare" {
		return browserPrepare(args[1:], out, errOut)
	}
	if args[0] == "install-host" {
		return browserInstallHost(args[1:], out, errOut)
	}
	if args[0] == "launch" {
		return browserLaunch(args[1:], out, errOut)
	}
	b, err := openBroker(0)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	op, rest := args[0], args[1:]
	switch op {
	case "status":
		query := map[string][]string{}
		if conversation, _, err := conversationFromEnv(getenv); err == nil && conversation != "" {
			query["conversation"] = []string{conversation}
		}
		a, err := b.request(http.MethodGet, "/v1/browser/status", query, nil, "")
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		return report(out, errOut, "browser status", a)
	case "stop":
		a, err := b.request(http.MethodPost, "/v1/browser/stop", nil, map[string]bool{"stopped": true}, "")
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		return report(out, errOut, "browser stop", a)
	}
	conversation, _, err := conversationFromEnv(getenv)
	if err != nil || conversation == "" {
		fmt.Fprintln(errOut, "clawdline browser: run this from a Clawdline Session; no live conversation was found in the environment")
		return 2
	}
	if op == "audit" {
		fs := flag.NewFlagSet("browser audit", flag.ContinueOnError)
		fs.SetOutput(errOut)
		limit := fs.String("limit", "50", "rows")
		if fs.Parse(rest) != nil {
			return 2
		}
		a, err := b.request(http.MethodGet, "/v1/browser/audit", map[string][]string{"conversation": {conversation}, "limit": {*limit}}, nil, "")
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		return report(out, errOut, "browser audit", a)
	}
	cmdArgs, outFile, code := browserArgs(op, rest, os.Stdin, errOut)
	if code != 0 {
		return code
	}
	body := map[string]any{"conversation": conversation, "op": op, "args": cmdArgs}
	if mode, ok := cmdArgs["browser_mode"]; ok {
		body["browser_mode"] = mode
		delete(cmdArgs, "browser_mode")
	}
	if explicit, ok := cmdArgs["explicit"]; ok {
		body["explicit"] = explicit
		delete(cmdArgs, "explicit")
	}
	if op == "upload" {
		return runBrowserUpload(b, body, cmdArgs, out, errOut)
	}

	a, err := b.request(http.MethodPost, "/v1/browser/commands", nil, body, "")
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if op == "screenshot" && a.ok() {
		return saveScreenshot(a, outFile, out, errOut)
	}
	return report(out, errOut, "browser "+op, a)
}

// browserArgs turns the words after an op into the command's JSON arguments.
func browserArgs(op string, rest []string, stdin io.Reader, errOut io.Writer) (map[string]any, string, int) {
	fs := flag.NewFlagSet("browser "+op, flag.ContinueOnError)
	fs.SetOutput(errOut)
	tab := fs.Int("tab", 0, "tab id")
	x := fs.Float64("x", -1, "x")
	y := fs.Float64("y", -1, "y")
	outFile := fs.String("out", "", "file")
	fromStdin := fs.Bool("stdin", false, "read the text from standard input")
	label := fs.String("label", "", "exact field or element label")
	within := fs.String("within", "", "accessible name of the enclosing section")
	drop := fs.Bool("drop", false, "target a named drop zone with upload")
	picker := fs.Bool("picker", false, "activate a standalone file-picker button with upload")
	editText := fs.String("text", "", "replacement or paste text")
	browser := fs.String("browser", "", "native, isolated or user_chrome")
	explicit := fs.Bool("explicit", false, "the person explicitly requested this browser for this Session")
	if fs.Parse(rest) != nil {
		return nil, "", 2
	}
	words := strings.Join(fs.Args(), " ")
	args := map[string]any{}
	if *browser != "" {
		if *browser != "native" && *browser != "isolated" && *browser != "user_chrome" {
			fmt.Fprintln(errOut, cliCopy("core", "browser.invalid_selection", "Choose native, isolated or user_chrome with --browser."))
			return nil, "", 2
		}
		args["browser_mode"] = *browser
	}
	if *explicit {
		if *browser == "" {
			fmt.Fprintln(errOut, cliCopy("core", "browser.explicit_selection_required", "Use --explicit only with a browser the person explicitly requested via --browser."))
			return nil, "", 2
		}
		args["explicit"] = true
	}
	if *tab > 0 {
		args["tab"] = *tab
	}
	need := func(name string) bool {
		if strings.TrimSpace(words) == "" {
			fmt.Fprintf(errOut, "clawdline browser %s: %s is required\n", op, name)
			return false
		}
		return true
	}
	if *label != "" {
		args["label"] = *label
	}
	if *within != "" {
		args["within"] = *within
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "text" {
			args["text"] = *editText
		}
	})
	if op == "upload" && *drop {
		args["drop"] = true
	}
	if op == "upload" && *picker {
		args["picker"] = true
	}
	if handled, ok := browserEditingArgs(op, fs.Args(), args, errOut); handled {
		if !ok {
			return nil, "", 2
		}
		return args, *outFile, 0
	}
	switch op {
	case "open", "navigate":
		if !need("a URL") {
			return nil, "", 2
		}
		args["url"] = words
	case "click":
		if *x >= 0 && *y >= 0 {
			args["x"], args["y"] = *x, *y
		} else if !need("the element's text, or --x and --y") {
			return nil, "", 2
		} else {
			args["target"] = words
		}
	case "type":
		if *fromStdin {
			// A secret arrives here from `clawdline secret run`: it is typed,
			// never printed, and the audit keeps only its length.
			data, err := io.ReadAll(io.LimitReader(stdin, maxStdinText+1))
			if err != nil || len(data) > maxStdinText || len(data) == 0 {
				fmt.Fprintln(errOut, "clawdline browser type --stdin: standard input was empty, unreadable or larger than 16 KiB")
				return nil, "", 2
			}
			text := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
			args["text"], args["secret"] = text, true
			break
		}
		if !need("the text") {
			return nil, "", 2
		}
		args["text"] = words
	case "key":
		if !need("a key name") {
			return nil, "", 2
		}
		args["key"] = words
	case "scroll":
		if words == "" {
			words = "down"
		}
		if words != "down" && words != "up" {
			fmt.Fprintln(errOut, "clawdline browser scroll: down or up")
			return nil, "", 2
		}
		args["direction"] = words
	case "viewport":
		if words != "mobile" && words != "desktop" {
			fmt.Fprintln(errOut, "clawdline browser viewport: use mobile or desktop")
			return nil, "", 2
		}
		args["mode"] = words
	case "close":
		if words != "" {
			fmt.Fprintln(errOut, "clawdline browser close: use --tab N, or no arguments for the current tab")
			return nil, "", 2
		}
	case "tabs", "read", "screenshot", "release":
	default:
		fmt.Fprintln(errOut, cliCopy("core", "browser.usage", browserUsage))
		return nil, "", 2
	}
	return args, *outFile, 0
}

func saveScreenshot(a answer, outFile string, out, errOut io.Writer) int {
	var body struct {
		Value struct {
			Data string `json:"data"`
			URL  string `json:"url"`
		} `json:"value"`
	}
	if json.Unmarshal(a.Body, &body) != nil || body.Value.Data == "" {
		fmt.Fprintln(errOut, "clawdline browser screenshot: the extension returned no image")
		return 1
	}
	data, err := base64.StdEncoding.DecodeString(body.Value.Data)
	if err != nil {
		fmt.Fprintln(errOut, "clawdline browser screenshot: the image was not valid base64")
		return 1
	}
	if outFile == "" {
		shotPath, err := browserlaunch.WriteDefaultShot(config.Dir(), data)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		outFile = shotPath
	} else {
		if err := os.WriteFile(outFile, data, 0o600); err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
	}
	_ = json.NewEncoder(out).Encode(map[string]any{"ok": true, "path": outFile, "url": body.Value.URL, "bytes": len(data)})
	return 0
}

// maxStdinText bounds what `type --stdin` reads, within the bridge's own
// argument bound.
const maxStdinText = 16 << 10

// ---- native messaging host ----

// nativeMessageLimit is Chrome's bound on one message from a host to an
// extension (1 MiB). Results the other way are bounded by the daemon.
const nativeMessageLimit = 1 << 20

// browserHostCommand is `clawdline browser-host`, which Chrome starts for the
// Clawdline extension. It relays commands from the daemon's long poll to the
// extension on stdout, and the extension's results from stdin to the daemon.
func browserHostCommand() {
	os.Exit(runBrowserHost(os.Stdin, os.Stdout, os.Stderr))
}

func runBrowserHost(in io.Reader, out io.Writer, errOut io.Writer) int {
	mode := os.Getenv("CLAWDLINE_BROWSER_MODE")
	if mode == "" {
		mode = "isolated"
	}
	profile := os.Getenv("CLAWDLINE_BROWSER_PROFILE")
	if profile == "" && mode == "isolated" {
		profile = browserlaunch.ProfileDir(config.Dir())
	}
	if !browserlaunch.ValidHostMode(mode) || !filepath.IsAbs(profile) {
		fmt.Fprintln(errOut, "browser-host: use isolated or user_chrome and an absolute profile directory")
		return 2
	}
	b, err := openBroker(0)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return relayBrowserHost(b, mode, profile, in, out, errOut)
}

func relayBrowserHost(b *broker, mode, profile string, in io.Reader, out, errOut io.Writer) int {
	b.client = &http.Client{Timeout: 45 * time.Second}
	var writeMu sync.Mutex
	send := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil || len(data) > nativeMessageLimit {
			return errors.New("browser-host: message too large for the extension")
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if err := binary.Write(out, binary.LittleEndian, uint32(len(data))); err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	}
	var resultsPending atomic.Bool
	// Recover prior receipts before polling can admit fresh commands or tab IDs.
	resultsPending.Store(true)
	resultsDone := make(chan struct{}, 1)
	resultsSettled := func() {
		resultsPending.Store(false)
		select {
		case resultsDone <- struct{}{}:
		default:
		}
	}
	var closeMu sync.Mutex
	closes := map[string]bool{}
	spool := browserCloseSpoolPath(config.Dir(), mode, profile)
	var infoMu sync.Mutex
	info := map[string]string{"version": "unknown", "mode": mode, "profile": profile}
	var firstHello sync.Once
	helloReady := make(chan struct{})
	hostCtx, cancelHost := context.WithCancel(context.Background())
	defer cancelHost()
	messages := readBrowserHostMessages(hostCtx, cancelHost, in)
	var workerExit atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		lock, err := browserProfileLock(hostCtx, spool+".lock")
		if err != nil {
			if hostCtx.Err() == nil {
				workerExit.Store(1)
				fmt.Fprintf(errOut, cliCopy("core", "browser_host.profile_lock_failed", "browser-host: profile ownership failed: %v")+"\n", err)
			}
			return
		}
		defer lock.Close()
		// Replay only result receipts. Never repeat a destructive command.
		if saved, err := loadBrowserCloseResults(spool); err != nil {
			fmt.Fprintf(errOut, cliCopy("core", "browser_host.receipt_recovery_failed", "browser-host: close receipt recovery failed: %v")+"\n", err)
			return
		} else if len(saved) > 0 {
			resultsPending.Store(true)
			if !postBrowserHostResults(hostCtx, b, saved, errOut, mode) {
				return
			}
			if err := os.Remove(spool); err != nil && !os.IsNotExist(err) {
				fmt.Fprintln(errOut, err)
				return
			}
		}
		resultsSettled()
		for {
			var msg []byte
			select {
			case <-hostCtx.Done():
				return
			case next, ok := <-messages:
				if !ok {
					return
				}
				msg = next
			}
			var m struct {
				Hello   map[string]string `json:"hello"`
				Results json.RawMessage   `json:"results"`
			}
			if json.Unmarshal(msg, &m) != nil {
				continue
			}
			if len(m.Hello) > 0 {
				updateBrowserHostInfo(&infoMu, info, m.Hello)
				firstHello.Do(func() { close(helloReady) })
			}
			if len(m.Results) > 0 {
				resultsPending.Store(true)
				closeMu.Lock()
				saved, err := browserCloseReceipts(m.Results, closes)
				closeMu.Unlock()
				if err != nil {
					fmt.Fprintln(errOut, err)
					return
				}
				if len(saved) > 0 {
					for {
						if err := saveBrowserCloseResults(spool, saved); err == nil {
							break
						} else {
							fmt.Fprintf(errOut, cliCopy("core", "browser_host.receipt_save_failed", "browser-host: save close receipts: %v")+"\n", err)
						}
						select {
						case <-hostCtx.Done():
							return
						case <-time.After(3 * time.Second):
						}
					}
				}
				if !postBrowserHostResults(hostCtx, b, m.Results, errOut, mode) {
					return
				}
				if len(saved) > 0 {
					if err := os.Remove(spool); err != nil && !os.IsNotExist(err) {
						fmt.Fprintln(errOut, err)
						return
					}
				}
				resultsSettled()
			}
		}
	}()
	// The first long poll must advertise the actual worker's capabilities.
	select {
	case <-done:
		return int(workerExit.Load())
	case <-helloReady:
	}
	for {
		select {
		case <-done:
			return int(workerExit.Load())
		default:
		}
		if resultsPending.Load() {
			select {
			case <-done:
				return int(workerExit.Load())
			case <-resultsDone:
			}
			continue
		}
		infoMu.Lock()
		body := map[string]string{}
		for k, v := range info {
			body[k] = v
		}
		infoMu.Unlock()
		a, err := b.requestContext(hostCtx, http.MethodPost, "/v1/browser/host/poll", nil, body, "")
		if err != nil || !a.ok() {
			_ = send(map[string]any{"daemon": "unreachable"})
			select {
			case <-done:
				return int(workerExit.Load())
			case <-time.After(3 * time.Second):
			}
			continue
		}
		var polled struct {
			Commands          []json.RawMessage `json:"commands"`
			ExtensionOutdated bool              `json:"extension_outdated"`
		}
		if json.Unmarshal(a.Body, &polled) != nil {
			continue
		}
		_ = send(map[string]any{"daemon": "connected", "extension_outdated": polled.ExtensionOutdated})
		for _, c := range polled.Commands {
			var command browserbridge.Command
			_ = json.Unmarshal(c, &command)
			if refusal := browserHostUploadRefusal(command, &infoMu, info); refusal != "" {
				if !postBrowserHostRefusal(hostCtx, b, command, refusal, errOut, mode) {
					return 1
				}
				continue
			}
			// Automatic scoped cleanup can be retried by its open identity.
			// An explicit close still owes the original caller its receipt.
			if command.Op == "close" || command.Op == "close_scoped" && command.Tab > 0 {
				closeMu.Lock()
				if len(closes) >= maxBrowserCloseReceipts {
					closeMu.Unlock()
					fmt.Fprintln(errOut, cliCopy("core", "browser_host.too_many_closes", "browser-host: too many unsettled close commands"))
					if !postBrowserHostRefusal(hostCtx, b, command, browserbridge.QueueFull, errOut, mode) {
						return 1
					}
					continue
				}
				closes[command.ID] = true
				closeMu.Unlock()
			}
			if err := send(map[string]json.RawMessage{"command": c}); err != nil {
				fmt.Fprintln(errOut, err)
			}
		}
	}
}

func readBrowserHostMessages(ctx context.Context, cancel context.CancelFunc, in io.Reader) <-chan []byte {
	messages := make(chan []byte)
	go func() {
		defer close(messages)
		defer cancel()
		r := bufio.NewReader(in)
		for {
			msg, err := readNativeMessage(r)
			if err != nil {
				return
			}
			select {
			case messages <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()
	return messages
}

func updateBrowserHostInfo(mu *sync.Mutex, info, hello map[string]string) {
	if hello == nil {
		return
	}
	mu.Lock()
	defer mu.Unlock()

	delete(info, "upload_paths")
	delete(info, "tab_groups")
	delete(info, "managed_tabs")
	delete(info, "open_inventory")
	for k, v := range hello {
		if k == "version" || k == "browser" || ((k == "scoped_tabs" || k == "editing" || k == "upload_paths" || k == "tab_groups" || k == "managed_tabs" || k == "open_inventory") && v == "1") || (k == "folder" && (v == "stable" || v == "revision")) {
			info[k] = v
		}
	}
}

func browserHostUploadRefusal(c browserbridge.Command, mu *sync.Mutex, info map[string]string) browserbridge.Refusal {
	if c.Op != "upload" {
		return ""
	}
	mu.Lock()
	ready := info["upload_paths"] == "1" && info["editing"] == "1"
	mu.Unlock()
	if !ready {
		return browserbridge.ExtensionReloadRequired
	}
	if time.Now().UnixMilli() >= c.ExpiresAtMillis {
		return browserbridge.Cancelled
	}
	return ""
}

func postBrowserHostRefusal(ctx context.Context, b *broker, c browserbridge.Command, refusal browserbridge.Refusal, errOut io.Writer, mode string) bool {
	body, _ := json.Marshal([]browserbridge.Result{{ID: c.ID, Tab: c.Tab, Error: string(refusal)}})
	return postBrowserHostResults(ctx, b, body, errOut, mode)
}

func readNativeMessage(r io.Reader) ([]byte, error) {
	var n uint32
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return nil, err
	}
	if n > 64<<20 {
		return nil, errors.New("browser-host: message too large")
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(r, buf)
	return buf, err
}

// ---- installing the host for one Chrome profile directory ----

// browserInstallHost writes Chrome's native messaging manifest for the
// extension into a Chrome user-data directory, and a launcher that pins this
// daemon's directory and port (internal/adapters/browserlaunch).
func browserInstallHost(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("browser install-host", flag.ContinueOnError)
	fs.SetOutput(errOut)
	extID := fs.String("extension-id", "", "the extension's id")
	chromeDir := fs.String("chrome-dir", "", "Chrome's user-data directory")
	mode := fs.String("mode", "isolated", "isolated or user_chrome")
	if fs.Parse(args) != nil {
		return 2
	}
	if fs.NArg() != 0 || !browserlaunch.ValidHostMode(*mode) || !browserlaunch.ValidExtensionID(*extID) {
		fmt.Fprintln(errOut, "usage: clawdline browser install-host [--mode isolated|user_chrome] --extension-id <32 letters a-p> [--chrome-dir <absolute path>]")
		return 2
	}
	if *chromeDir == "" && *mode == "user_chrome" {
		var err error
		*chromeDir, err = browserlaunch.UserChromeDir()
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
	}
	if *chromeDir == "" || !filepath.IsAbs(*chromeDir) {
		fmt.Fprintln(errOut, "clawdline browser install-host: name an absolute --chrome-dir")
		return 2
	}
	dir := config.Dir()
	exe, err := browserlaunch.LauncherBinary(dir)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	port, err := daemonPort()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	host, err := browserlaunch.InstallHostForMode(dir, port, exe, *extID, *chromeDir, *mode)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	_ = json.NewEncoder(out).Encode(map[string]any{"ok": true, "manifest": host.Manifest, "launcher": host.Launcher, "mode": *mode, "profile": *chromeDir})
	return 0
}
