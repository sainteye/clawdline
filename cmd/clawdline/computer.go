package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// surfaceCommand runs `clawdline browser` or `clawdline computer`.
func surfaceCommand(name string, args []string) {
	if name == "computer" {
		computerCommand(args)
		return
	}
	browserCommand(args)
}

func computerCommand(args []string) {
	os.Exit(runComputer(args, os.Getenv, os.Stdin, os.Stdout, os.Stderr, func() (*broker, error) { return openBroker(0) }))
}

const computerUsage = `usage: clawdline computer <command>
  status                          whether computer control is on, who holds it, the driver and platform
  tools                           the closed tool catalog
  list-apps | list-windows        what is running (filtered to the apps the person allowed)
  window-state --window ID [--no-image | --save-image PATH]
                                  a window's elements; act on their element_token
  desktop-state | zoom [--no-image | --save-image PATH] [--json A]
                                  a capture of the screen
  launch-app --app ID             start an allowed app
  click | double-click | right-click [--foreground] --element TOKEN | --window ID --x N --y N
  drag --json ARGS | scroll --json ARGS | set-value --element TOKEN --value V
  invoke-menu --window ID <menu> <item>... | --json ARGS
                                  invoke an application menu item (never pass pid; Clawdline binds it)
  type [--foreground] --element TOKEN <text>
                                  type text into an element
  type --stdin --element TOKEN    type a Secret Handoff after preflight:
                                  clawdline secret run <note> -- clawdline computer type --stdin --element TOKEN
  press-key [--foreground] --window ID <key> | --desktop <key>
  hotkey [--foreground] --window ID <k> <k>... | --desktop <k> <k>...
  preflight-secret --element TOKEN [--app ID] [--window ID]
                                  check a secure field before any secret is consumed
  release --lock-epoch N          give the computer back
  stop                            emergency stop until the person resumes
  audit [--limit N]               what this Session did with the computer
  install-driver                  ask the person to install the driver from Settings (no install from a Session)`

var computerToolFor = map[string]string{
	"list-apps": "list_apps", "list-windows": "list_windows", "window-state": "get_window_state",
	"desktop-state": "get_desktop_state", "zoom": "zoom", "launch-app": "launch_app", "click": "click",
	"double-click": "double_click", "right-click": "right_click", "drag": "drag", "scroll": "scroll",
	"type": "type_text", "press-key": "press_key", "hotkey": "hotkey", "set-value": "set_value",
	"invoke-menu": "invoke_menu",
}

func runComputer(args []string, getenv func(string) string, stdin io.Reader, out, errOut io.Writer, open func() (*broker, error)) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, computerUsage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	op, rest := args[0], args[1:]
	if op == "tools" {
		names := make([]string, 0, len(computerToolFor))
		for cli := range computerToolFor {
			names = append(names, cli)
		}
		_ = json.NewEncoder(out).Encode(map[string]any{"ok": true, "commands": names})
		return 0
	}
	if op == "install-driver" {
		fmt.Fprintln(errOut, "clawdline computer: the driver is installed by the person from Settings → Computer; a Session cannot install it")
		return 2
	}
	_, isTool := computerToolFor[op]
	switch op {
	case "status", "release", "stop", "audit", "preflight-secret":
	default:
		if !isTool {
			fmt.Fprintf(errOut, "clawdline computer: unknown command %q\n", op)
			return 2
		}
	}
	conversation, _, err := conversationFromEnv(getenv)
	if err != nil || conversation == "" {
		fmt.Fprintln(errOut, "clawdline computer: run this from a Clawdline Session; no live conversation was found in the environment")
		return 2
	}
	var method, path string
	var query map[string][]string
	var body any
	switch op {
	case "status":
		method, path, query = http.MethodGet, "/v1/computer/status", map[string][]string{"conversation": {conversation}}
	case "audit":
		fs := flag.NewFlagSet("computer audit", flag.ContinueOnError)
		fs.SetOutput(errOut)
		limit := fs.Int("limit", 50, "rows")
		if fs.Parse(rest) != nil || *limit <= 0 {
			return 2
		}
		method, path = http.MethodGet, "/v1/computer/audit"
		query = map[string][]string{"conversation": {conversation}, "limit": {strconv.Itoa(*limit)}}
	case "stop":
		method, path, body = http.MethodPost, "/v1/computer/stop", map[string]any{"conversation": conversation}
	case "release":
		fs := flag.NewFlagSet("computer release", flag.ContinueOnError)
		fs.SetOutput(errOut)
		epoch := fs.Uint64("lock-epoch", 0, "the lock epoch a command answered with")
		if fs.Parse(rest) != nil || *epoch == 0 {
			fmt.Fprintln(errOut, "clawdline computer release: --lock-epoch is required")
			return 2
		}
		method, path, body = http.MethodPost, "/v1/computer/release", map[string]any{"conversation": conversation, "lock_epoch": *epoch}
	case "preflight-secret":
		in, code := computerSecretTarget("computer preflight-secret", rest, errOut)
		if code != 0 {
			return code
		}
		in["conversation"] = conversation
		method, path, body = http.MethodPost, "/v1/computer/preflight-secret", in
	default:
		cmdArgs, opts, secret, code := computerArgs(op, rest, errOut)
		if code != 0 {
			return code
		}
		b, err := open()
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		if secret {
			return computerSecretType(b, conversation, cmdArgs, stdin, out, errOut)
		}
		a, err := b.request(http.MethodPost, "/v1/computer/commands", nil,
			map[string]any{"conversation": conversation, "tool": computerToolFor[op], "args": cmdArgs}, "")
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		return computerWriteOutput(out, errOut, "computer "+op, a, opts)
	}
	b, err := open()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	a, err := b.request(method, path, query, body, "")
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return report(out, errOut, "computer "+op, a)
}

func computerSecretTarget(name string, rest []string, errOut io.Writer) (map[string]any, int) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	element := fs.String("element", "", "element_token of the secure field")
	app := fs.String("app", "", "app id")
	window := fs.String("window", "", "window id")
	if fs.Parse(rest) != nil || *element == "" {
		fmt.Fprintln(errOut, "clawdline "+name+": --element is required")
		return nil, 2
	}
	in := map[string]any{"element_token": *element}
	if *app != "" {
		in["app_canonical_id"] = *app
	}
	if *window != "" {
		in["window_id"] = *window
	}
	return in, 0
}

type computerOutputOpts struct {
	noImage   bool
	saveImage string
}

// computerWriteOutput optionally decodes image_base64 to disk or strips it
// before printing JSON so captures do not flood an agent's stdout.
func computerWriteOutput(out, errOut io.Writer, label string, a answer, opts computerOutputOpts) int {
	if !a.ok() || (!opts.noImage && opts.saveImage == "") {
		return report(out, errOut, label, a)
	}
	var payload map[string]any
	if json.Unmarshal(a.Body, &payload) != nil {
		return report(out, errOut, label, a)
	}
	if b64, ok := payload["image_base64"].(string); ok && b64 != "" {
		if opts.saveImage != "" {
			raw, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				fmt.Fprintf(errOut, "clawdline %s: decode image: %v\n", label, err)
				return 1
			}
			if err := os.WriteFile(opts.saveImage, raw, 0o600); err != nil {
				fmt.Fprintf(errOut, "clawdline %s: save image: %v\n", label, err)
				return 1
			}
			payload["image_saved"] = opts.saveImage
		}
		delete(payload, "image_base64")
	}
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return report(out, errOut, label, a)
	}
	_, _ = out.Write(append(encoded, '\n'))
	return 0
}

// computerArgs turns an op's words into the tool's JSON arguments; secret is
// true for `type --stdin`.
func computerArgs(op string, rest []string, errOut io.Writer) (map[string]any, computerOutputOpts, bool, int) {
	fs := flag.NewFlagSet("computer "+op, flag.ContinueOnError)
	fs.SetOutput(errOut)
	raw := fs.String("json", "", "the tool's arguments as one JSON object")
	element := fs.String("element", "", "element_token")
	window := fs.String("window", "", "window id")
	app := fs.String("app", "", "app id")
	value := fs.String("value", "", "value for set-value")
	x := fs.Int("x", -1, "x")
	y := fs.Int("y", -1, "y")
	stdin := fs.Bool("stdin", false, "read the text from a Secret Handoff")
	foreground := fs.Bool("foreground", false, "request foreground delivery (requires Allow foreground in Settings)")
	desktop := fs.Bool("desktop", false, "target the desktop scope instead of one window")
	noImage := fs.Bool("no-image", false, "omit image_base64 from stdout")
	saveImage := fs.String("save-image", "", "save decoded capture image to PATH and omit image_base64 from stdout")
	if fs.Parse(rest) != nil {
		return nil, computerOutputOpts{}, false, 2
	}
	opts := computerOutputOpts{noImage: *noImage, saveImage: *saveImage}
	args := map[string]any{}
	if *raw != "" {
		if err := json.Unmarshal([]byte(*raw), &args); err != nil {
			fmt.Fprintln(errOut, "clawdline computer "+op+": --json must be one JSON object")
			return nil, opts, false, 2
		}
	}
	set := func(k, v string) {
		if v != "" {
			args[k] = v
		}
	}
	set("element_token", *element)
	set("window_id", *window)
	set("app_id", *app)
	set("value", *value)
	if *foreground {
		args["delivery_mode"] = "foreground"
	}
	if *desktop {
		args["scope"] = "desktop"
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if given["x"] != given["y"] {
		fmt.Fprintln(errOut, "clawdline computer "+op+": give --x and --y together")
		return nil, opts, false, 2
	}
	if given["x"] {
		if *x < 0 || *y < 0 {
			fmt.Fprintln(errOut, "clawdline computer "+op+": --x and --y must not be negative")
			return nil, opts, false, 2
		}
		args["x"], args["y"] = *x, *y
	}
	words := fs.Args()
	if code := applyComputerOpWords(op, rest, words, *stdin, *element, args, errOut); code != 0 {
		return nil, opts, false, code
	}
	return args, opts, op == "type" && *stdin, 0
}

func applyComputerOpWords(op string, rest, words []string, stdin bool, element string, args map[string]any, errOut io.Writer) int {
	switch op {
	case "type", "press-key", "hotkey", "invoke-menu":
		terminated := len(words) < len(rest) && rest[len(rest)-len(words)-1] == "--"
		for _, w := range words {
			if !terminated && len(w) > 1 && strings.HasPrefix(w, "-") {
				fmt.Fprintf(errOut, "clawdline computer %s: %q looks like a flag after the text; put flags first, or `--` before text that starts with -\n", op, w)
				return 2
			}
		}
	}
	hasTarget := func() bool {
		_, hasWin := args["window_id"]
		scope, _ := args["scope"].(string)
		return hasWin || scope == "desktop"
	}
	switch op {
	case "type":
		if stdin {
			if len(words) > 0 || element == "" {
				fmt.Fprintln(errOut, "clawdline computer type --stdin: name the field with --element and give no text")
				return 2
			}
			return 0
		}
		if len(words) == 0 {
			fmt.Fprintln(errOut, "clawdline computer type: give the text, or --stdin for a secret")
			return 2
		}
		args["text"] = strings.Join(words, " ")
	case "press-key":
		if len(words) != 1 {
			fmt.Fprintln(errOut, "clawdline computer press-key: give one key")
			return 2
		}
		if !hasTarget() {
			fmt.Fprintln(errOut, "clawdline computer press-key: give --window ID or --desktop")
			return 2
		}
		args["key"] = words[0]
	case "hotkey":
		if len(words) == 0 {
			fmt.Fprintln(errOut, "clawdline computer hotkey: give the keys")
			return 2
		}
		if !hasTarget() {
			fmt.Fprintln(errOut, "clawdline computer hotkey: give --window ID or --desktop")
			return 2
		}
		args["keys"] = words
	case "invoke-menu":
		if len(words) > 0 {
			args["path"] = words
		}
		_, hasPath := args["path"]
		_, hasWin := args["window_id"]
		if !hasPath || !hasWin {
			fmt.Fprintln(errOut, "clawdline computer invoke-menu: give --window ID <menu> <item>... (or --json)")
			return 2
		}
	case "set-value":
		if _, ok := args["value"]; !ok {
			if len(words) > 0 {
				args["value"] = strings.Join(words, " ")
			}
		}
	}
	return 0
}

// computerSecretType checks the field first and reads the secret only after
// the daemon agreed it is a verified secure field. A refusal leaves the
// handoff unread and the secret is never echoed.
func computerSecretType(b *broker, conversation string, args map[string]any, stdin io.Reader, out, errOut io.Writer) int {
	pre := map[string]any{"conversation": conversation, "element_token": args["element_token"]}
	a, err := b.request(http.MethodPost, "/v1/computer/preflight-secret", nil, pre, "")
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if !a.ok() {
		return report(out, errOut, "computer type --stdin", a)
	}
	// Secret delivery runs through a route that keeps the value out of every
	// log; until the platform can verify a secure field the preflight above
	// refuses, so no secret is read here.
	fmt.Fprintln(errOut, "clawdline computer type --stdin: secret delivery is not available on this daemon yet; nothing was read or typed")
	return 1
}
