package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// The thin commands besides the turn report: what each assistant's account
// has left, every landing still owed, a message to another session and a
// notification to the person. Each prints the daemon's JSON as it came.

func readCommand(name, path string, args []string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	port := fs.Int("port", 0, "the daemon's port (default CLAWDLINE_NEXT_PORT, else 7727)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintf(os.Stderr, cliCopy("misc", "relay.usage_clawdline_s_port_n.e0024b64", "usage: clawdline %s [--port n]\n"), name)
		os.Exit(2)
	}
	b, err := openBroker(*port)
	if err != nil {
		fail(err)
	}
	a, err := b.request(http.MethodGet, path, nil, nil, "")
	if err != nil {
		fail(err)
	}
	os.Exit(report(os.Stdout, os.Stderr, name, a))
}

// landingsCommand is GET /v1/orchestrator/landings: every landing still owed,
// or with --work-id every landing recorded for one Board item.
func landingsCommand(args []string) {
	fs := flag.NewFlagSet("landings", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	port := fs.Int("port", 0, "the daemon's port (default CLAWDLINE_NEXT_PORT, else 7727)")
	workID := fs.String("work-id", "", "a Board item id: list the landings recorded for it")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, cliCopy("misc", "relay.usage_clawdline_landings_work_id_id.d06cc2c7", "usage: clawdline landings [--work-id id] [--port n]"))
		os.Exit(2)
	}
	path := "/v1/orchestrator/landings"
	if id := strings.TrimSpace(*workID); id != "" {
		path += "?work_id=" + url.QueryEscape(id)
	}
	b, err := openBroker(*port)
	if err != nil {
		fail(err)
	}
	a, err := b.request(http.MethodGet, path, nil, nil, "")
	if err != nil {
		fail(err)
	}
	os.Exit(report(os.Stdout, os.Stderr, "landings", a))
}

// relayInputLimit bounds what is read from stdin: the daemon's own body cap.
// How many characters a message may have is the daemon's rule (100,000), and
// its refusal says so; it is not spelled a second time here.
const relayInputLimit = 2 << 20

const botMessagesPath = "/v1/orchestrator/bot-messages"

// sendCommand routes text to another Session or to a Project Bot.
func sendCommand(args []string) {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	to := fs.String("to", "", "the recipient's terminal id (from `clawdline sessions`… see the guide)")
	bot := fs.String("bot", "", "the recipient's Bot ID (from `clawdline send --list-bots`)")
	list := fs.Bool("list-bots", false, "list Bots in the current Session's Project")
	query := fs.String("query", "", "filter Bot names when listing")
	cursor := fs.String("cursor", "", "continue a Bot directory page")
	from := fs.String("from", "", "this session's terminal or conversation id (default: from the environment)")
	key := fs.String("key", "", "the Idempotency-Key; reuse the one printed by a failed attempt to retry it")
	port := fs.Int("port", 0, "the daemon's port (default CLAWDLINE_NEXT_PORT, else 7727)")
	if err := fs.Parse(args); err != nil ||
		(*list && (*to != "" || *bot != "" || *key != "" || fs.NArg() != 0)) ||
		(!*list && ((*to == "") == (*bot == "") || *query != "" || *cursor != "")) {
		sendUsage()
	}
	if *list {
		b, err := openBroker(*port)
		if err != nil {
			fail(err)
		}
		os.Exit(listRelayBots(os.Stdout, os.Stderr, b, *from, *query, *cursor, os.Getenv))
	}
	text := strings.Join(fs.Args(), " ")
	if text == "" {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, relayInputLimit+1))
		if err != nil {
			fail(err)
		}
		if len(data) > relayInputLimit {
			fail(fmt.Errorf(cliCopy("misc", "relay.message_too_large", "the message on stdin is larger than %d bytes, the most the daemon reads"), relayInputLimit))
		}
		text = string(data)
	}
	b, err := openBroker(*port)
	if err != nil {
		fail(err)
	}
	if *bot != "" {
		os.Exit(relaySend(os.Stdout, os.Stderr, b, botMessagesPath, "to_bot", *bot, *from, text, *key, os.Getenv))
	}
	os.Exit(relayMessage(os.Stdout, os.Stderr, b, *to, *from, text, *key, os.Getenv))
}

func sendUsage() {
	fmt.Fprintln(os.Stderr, cliCopy("misc", "relay.usage_clawdline_send_to_terminal_id.5473b1c8", "usage: clawdline send --to <terminal id> [--from id] [--key k] [--port n] [text…]"))
	fmt.Fprintln(os.Stderr, cliCopy("misc", "relay.relays_text_into_another_session_s.4141e207", "  relays text into another session's composer; with no text arguments it is read from stdin"))
	fmt.Fprintln(os.Stderr, cliCopy("misc", "relay.usage_bot_send", "       clawdline send --bot <Bot ID> [--from id] [--key k] [--port n] [text…]"))
	fmt.Fprintln(os.Stderr, cliCopy("misc", "relay.usage_bot_list", "       clawdline send --list-bots [--query name] [--cursor cursor] [--from id] [--port n]"))
	os.Exit(2)
}

// relayMessage is the command, answering its exit status.
func relayMessage(stdout, stderr io.Writer, b *broker, to, from, text, key string, getenv func(string) string) int {
	if strings.TrimSpace(to) == "" {
		fmt.Fprintln(stderr, cliCopy("misc", "relay.clawdline_send_to_is_required_the_r.e38db4e1", "clawdline send: --to is required: the recipient's terminal id"))
		return 2
	}
	return relaySend(stdout, stderr, b, "/v1/orchestrator/messages", "to_session", to, from, text, key, getenv)
}

func relaySender(stderr io.Writer, from string, getenv func(string) string) string {
	if from != "" {
		return from
	}
	from, _, err := conversationFromEnv(getenv)
	if err != nil {
		fmt.Fprintf(stderr, cliCopy("misc", "relay.clawdline_send_s_nothing_was_sent.9b2b65d4", "clawdline send: %s Nothing was sent.\n"), conversationRefusal(err, "--from"))
	} else if from == "" {
		fmt.Fprintf(stderr, cliCopy("misc", "relay.clawdline_send_cannot_tell_who_is_s.d7a9f4bb", "clawdline send: cannot tell who is sending: none of %s is set. Pass --from.\n"),
			strings.Join(conversationEnv, ", "))
	}
	return from
}

func listRelayBots(stdout, stderr io.Writer, b *broker, from, query, cursor string, getenv func(string) string) int {
	from = relaySender(stderr, from, getenv)
	if from == "" {
		return 2
	}
	q := url.Values{"from_session": {from}}
	if query != "" {
		q.Set("query", query)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	a, err := b.request(http.MethodGet, botMessagesPath, q, nil, "")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return report(stdout, stderr, "send", a)
}

func relaySend(stdout, stderr io.Writer, b *broker, path, targetField, to, from, text, key string, getenv func(string) string) int {
	if strings.TrimSpace(text) == "" {
		fmt.Fprintln(stderr, cliCopy("misc", "relay.clawdline_send_there_is_no_text_to.c80dc607", "clawdline send: there is no text to send"))
		return 2
	}
	from = relaySender(stderr, from, getenv)
	if from == "" {
		return 2
	}
	if key == "" {
		key = newKey("send")
	}
	// Said before the request, so that an attempt that dies on the way can
	// be retried as the same message rather than typed a second time.
	fmt.Fprintf(stderr, "Idempotency-Key: %s\n", key)
	a, err := b.request(http.MethodPost, path, nil,
		map[string]string{"from_session": from, targetField: to, "text": text}, key)
	if err != nil {
		fmt.Fprintln(stderr, cliCopy("misc", "relay.clawdline_send.c2fd59f3", "clawdline send:"), err)
		fmt.Fprintf(stderr, cliCopy("misc", "relay.to_retry_the_same_message_clawdline.8019a979", "To retry the same message: clawdline send --key %s …\n"), key)
		return 1
	}
	return report(stdout, stderr, "send", a)
}

// notifyCommand is POST /v1/orchestrator/notify: a push to the person's
// subscribed devices, for something they are waiting on.
func notifyCommand(args []string) {
	fs := flag.NewFlagSet("notify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	title := fs.String("title", "", "1–80 characters")
	body := fs.String("body", "", "1–500 characters")
	session := fs.String("session", "", "the terminal id the notification opens (optional)")
	port := fs.Int("port", 0, "the daemon's port (default CLAWDLINE_NEXT_PORT, else 7727)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *title == "" || *body == "" {
		fmt.Fprintln(os.Stderr, cliCopy("misc", "relay.usage_clawdline_notify_title_1_80_c.83c8c10c", "usage: clawdline notify --title <1–80 characters> --body <1–500 characters> [--session terminal] [--port n]"))
		os.Exit(2)
	}
	b, err := openBroker(*port)
	if err != nil {
		fail(err)
	}
	req := map[string]string{"title": *title, "body": *body}
	if *session != "" {
		req["session_id"] = *session
	}
	a, err := b.request(http.MethodPost, "/v1/orchestrator/notify", nil, req, "")
	if err != nil {
		fail(err)
	}
	os.Exit(report(os.Stdout, os.Stderr, "notify", a))
}
