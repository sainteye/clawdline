package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const botManagementPath = "/v1/orchestrator/bots"

func botEntryCommand(command string, args []string) {
	if command == "project-assistants" {
		os.Exit(projectAssistantsCommand(context.Background(), args, config.Load().Dir, os.Stdout, os.Stderr))
	}
	os.Exit(runBot(args, os.Stdin, os.Stdout, os.Stderr, openBroker))
}

func botUsage(w io.Writer) {
	fmt.Fprintln(w, cliCopy("bot", "usage", "Usage: clawdline bot <list|show|create|rename|hide|unhide|delete> [options]"))
	fmt.Fprintln(w, cliCopy("bot", "list", "  list [--query <name>] [--limit <rows>] [--cursor <next_cursor>]"))
	fmt.Fprintln(w, cliCopy("bot", "show", "  show <bot-id>"))
	fmt.Fprintln(w, cliCopy("bot", "create", "  create (--personal | --project <id>) --name <name> --agent <claude|codex|gemini|grok> [--instructions-file <path|->]"))
	fmt.Fprintln(w, cliCopy("bot", "rename", "  rename --name <name> --version <current-version> <bot-id>"))
	fmt.Fprintln(w, cliCopy("bot", "visibility", "  hide | unhide <bot-id>"))
	fmt.Fprintln(w, cliCopy("bot", "delete", "  delete --confirm <bot-id>   permanently deletes this Bot and its conversation"))
	fmt.Fprintln(w, cliCopy("bot", "options", "Place flags before the Bot ID. Every action accepts --port. For create, rename, hide and unhide, use --key for an exact retry. Output is JSON."))
	fmt.Fprintln(w, cliCopy("bot", "projects", "Find registered Project IDs with clawdline project list --json."))
}

func runBot(args []string, stdin io.Reader, stdout, stderr io.Writer, open func(int) (*broker, error)) int {
	usage := func() int { botUsage(stderr); return 2 }
	if len(args) == 0 {
		return usage()
	}
	op := args[0]
	if op == "help" || op == "-h" || op == "--help" {
		botUsage(stdout)
		return 0
	}

	flags := flag.NewFlagSet("bot "+op, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	port := flags.Int("port", 0, "")
	var key, name, agent, project, instructionsFile, search, cursor string
	var personal, confirm bool
	var version int64
	var size int
	method := http.MethodGet
	switch op {
	case "list":
		flags.StringVar(&search, "query", "", "")
		flags.StringVar(&cursor, "cursor", "", "")
		flags.IntVar(&size, "limit", pa.MaxPageRows, "")
	case "show":
	case "create":
		method = http.MethodPost
		flags.BoolVar(&personal, "personal", false, "")
		flags.StringVar(&project, "project", "", "")
		flags.StringVar(&name, "name", "", "")
		flags.StringVar(&agent, "agent", "", "")
		flags.StringVar(&instructionsFile, "instructions-file", "", "")
	case "rename":
		method = http.MethodPatch
		flags.StringVar(&name, "name", "", "")
		flags.Int64Var(&version, "version", 0, "")
	case "hide", "unhide":
		method = http.MethodPut
	case "delete":
		method = http.MethodDelete
		flags.BoolVar(&confirm, "confirm", false, "")
	default:
		return usage()
	}
	write := method != http.MethodGet
	if write {
		flags.StringVar(&key, "key", "", "")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			botUsage(stdout)
			return 0
		}
		return usage()
	}
	needsID := op != "list" && op != "create"
	query := url.Values{}
	if needsID {
		if flags.NArg() != 1 || strings.TrimSpace(flags.Arg(0)) == "" {
			return usage()
		}
		query.Set("bot_id", flags.Arg(0))
	} else if flags.NArg() != 0 {
		return usage()
	}
	name = strings.TrimSpace(name)
	var body any
	switch op {
	case "list":
		if size < 1 || size > pa.MaxPageRows {
			return usage()
		}
		query.Set("query", search)
		query.Set("cursor", cursor)
		query.Set("page_size", strconv.Itoa(size))
	case "create":
		if agent == "gemini" {
			agent = string(pa.Gemini)
		}
		if name == "" || !pa.Agent(agent).Valid() || personal == (project != "") || project != strings.TrimSpace(project) {
			return usage()
		}
		instructions, err := botInstructions(instructionsFile, stdin)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		body = contract.SessionBotCreate{
			Name: name, Agent: contract.ProjectAssistantAgent(agent), ProjectID: project, Instructions: instructions,
		}
	case "rename":
		if name == "" || version < 1 {
			return usage()
		}
		body = contract.SessionBotRename{Name: name, ExpectedVersion: version}
	case "hide", "unhide":
		body = contract.SessionBotVisibility{Hidden: op == "hide"}
	case "delete":
		if !confirm {
			return usage()
		}
	}

	b, err := open(*port)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	request := botManagementRequest{method: method, query: query, body: body, key: key}
	return request.run(b, op, stdout, stderr)
}

type botManagementRequest struct {
	method string
	query  url.Values
	body   any
	key    string
}

func (r botManagementRequest) run(b *broker, op string, stdout, stderr io.Writer) int {
	write := r.method != http.MethodGet
	if write {
		if r.key == "" {
			r.key = newKey("bot")
		}
		fmt.Fprintf(stderr, "Idempotency-Key: %s\n", r.key)
	}
	a, err := b.request(r.method, botManagementPath, r.query, r.body, r.key)
	if err != nil {
		fmt.Fprintln(stderr, err)
		if write {
			botUncertain(stderr, op)
		}
		return 1
	}
	if !a.ok() {
		code := report(stdout, stderr, "bot "+op, a)
		if write && a.Status >= http.StatusInternalServerError && a.Status != http.StatusNotImplemented {
			botUncertain(stderr, op)
		}
		return code
	}
	if !validBotManagementAnswer(op, r.query.Get("bot_id"), a.Body) {
		fmt.Fprintln(stderr, cliCopy("bot", "unreadable", "The daemon did not return a matching Bot management response."))
		if write {
			botUncertain(stderr, op)
		}
		return 1
	}
	return report(stdout, stderr, "bot "+op, a)
}

func botInstructions(path string, stdin io.Reader) (string, error) {
	if path == "" {
		return "", nil
	}
	reader := stdin
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer file.Close()
		reader = file
	}
	data, err := io.ReadAll(io.LimitReader(reader, pa.MaxInstructionBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > pa.MaxInstructionBytes || !utf8.Valid(data) {
		return "", fmt.Errorf(cliCopy("bot", "instructions", "Instructions must be UTF-8 and at most %d bytes."), pa.MaxInstructionBytes)
	}
	return string(data), nil
}

func botUncertain(w io.Writer, op string) {
	if op == "delete" {
		fmt.Fprintln(w, cliCopy("bot", "check_delete", "The deletion result is uncertain. Check the same Bot ID with clawdline bot show."))
		return
	}
	fmt.Fprintln(w, cliCopy("bot", "retry", "The result is uncertain. Retry on the same Bot source with the printed --key and the original options."))
}

func validBotManagementAnswer(op, botID string, body []byte) bool {
	switch op {
	case "list":
		var page contract.SessionBotPage
		return json.Unmarshal(body, &page) == nil && page.MachineID != "" && page.Items != nil
	case "delete":
		var result struct {
			Key     contract.ProjectAssistantBotKey `json:"key"`
			Deleted bool                            `json:"deleted"`
		}
		return json.Unmarshal(body, &result) == nil && result.Deleted && result.Key.BotID == botID && result.Key.MachineID != ""
	default:
		var result contract.SessionBotResult
		return json.Unmarshal(body, &result) == nil && result.Bot.Key.MachineID != "" && result.Bot.Key.BotID != "" &&
			(botID == "" || result.Bot.Key.BotID == botID) && (op == "show" || result.ReceiptID != "")
	}
}
