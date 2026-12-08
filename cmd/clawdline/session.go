package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// `clawdline session report`: the root's own delivery receipt for a turn that
// is finished — the check that reads "delivered, awaiting approval" on the
// session's row. It is two requests the guide used to spell out as curl:
// whoami, to turn this conversation into the terminal the daemon watches, and
// POST …/sessions/<terminal>/complete with the one sentence.
//
// The conversation is this assistant's own id, which both assistants export
// to the commands they run: Claude Code as CLAUDE_CODE_SESSION_ID (the
// transcript's uuid; measured with Claude Code on 2026-09-19) and Codex as
// CODEX_THREAD_ID. Owned ACP tools use CLAWDLINE_PROTOCOL_SESSION_FILE,
// published after session/new. `--conversation` names an explicit ID, and
// `--terminal` skips the lookup when the caller already knows the row.

// conversationEnv are the variables that name this assistant's conversation,
// in the order they are asked. Read them through conversationFromEnv, which
// refuses when two assistants' variables disagree.
var conversationEnv = []string{"CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID", "CODEX_SESSION_ID", "CLAWDLINE_PROTOCOL_SESSION_FILE"}

type repeatableStringFlag []string

func (f *repeatableStringFlag) String() string { return strings.Join(*f, ",") }
func (f *repeatableStringFlag) Set(v string) error {
	*f = append(*f, v)
	return nil
}

func sessionCommand(args []string) {
	if len(args) > 0 && args[0] == "close" {
		sessionCloseCommand(args[1:])
		return
	}
	if len(args) > 0 && args[0] == "smart-title" {
		sessionSmartTitleCommand(args[1:])
		return
	}
	if len(args) == 0 || args[0] != "report" {
		sessionUsage()
	}
	fs := flag.NewFlagSet("session report", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	closeDecision := fs.String("close", "", cliCopy("workflow", "session.close", "ready or keep"))
	closeReason := fs.String("close-reason", "", cliCopy("workflow", "session.close_reason", "why the Session needs to stay open"))
	closeUntil := fs.String("close-until", "", cliCopy("workflow", "session.close_until", "landing, when it is the only remaining condition"))
	closeRevision := fs.Int64("close-revision", -1, cliCopy("workflow", "session.close_revision", "input revision shown in the Bot's worker message"))
	closeKey := fs.String("close-key", "", cliCopy("workflow", "session.close_key", "optional new request key for a deliberate change to an earlier close decision"))
	taskDir := fs.String("task-dir", "", cliCopy("workflow", "session.task_dir", "finished Bot task directory for an authenticated close amendment"))
	landed := fs.String("landed-commit", "", cliCopy("workflow", "session.landed_commit", "full commit ID on main for the current checkout"))
	evidenceFile := fs.String("evidence-file", "", cliCopy("workflow", "session.evidence_file", "complete verified delivery evidence JSON file"))
	var reportFilePaths repeatableStringFlag
	fs.Var(&reportFilePaths, "report-file", cliCopy("workflow", "session.report_file", "text/markdown report file to attach and copy into daemon storage (repeatable)"))
	summary := fs.String("summary", "", cliCopy("workflow", "session.one_concrete_sentence_at_most_500_characters", "one concrete sentence, at most 500 characters"))
	conversation := fs.String("conversation", "", cliCopy("workflow", "session.this_assistant_s_conversation_id_default_from_the", "this assistant's conversation id (default: from the environment)"))
	terminal := fs.String("terminal", "", cliCopy("workflow", "session.the_terminal_id_to_report_for_instead_of", "the terminal id to report for, instead of asking whoami"))
	port := fs.Int("port", 0, cliCopy("workflow", "session.the_daemon_s_port_default_clawdline_next_port", "the daemon's port (default CLAWDLINE_NEXT_PORT, else 7727)"))
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		sessionUsage()
	}
	b, err := openBroker(*port)
	if err != nil {
		fail(err)
	}
	evidence := ""
	if *evidenceFile != "" {
		raw, err := readDeliveryEvidenceFile(*evidenceFile)
		if err != nil {
			fail(err)
		}
		evidence = string(raw)
	}
	var landing contract.BrokerSessionDeliveryLanding
	if *landed != "" {
		cwd, err := os.Getwd()
		if err != nil {
			fail(err)
		}
		landing = contract.BrokerSessionDeliveryLanding{Commit: *landed, Checkout: cwd}
	}
	var close *session.ReportClose
	if *closeDecision != "" || *closeReason != "" || *closeUntil != "" {
		raw, _ := json.Marshal(map[string]string{"decision": *closeDecision, "reason": *closeReason, "until": *closeUntil})
		decision, err := session.ParseReportClose(raw)
		if err != nil {
			fail(errors.New(cliCopy("workflow", "session.close_invalid", "Use --close ready, or --close keep --close-reason <text> with optional --close-until landing.")))
		}
		close = &decision
	}
	if *taskDir != "" {
		if close == nil || *closeRevision < 0 || evidence != "" || landing.Commit != "" || len(reportFilePaths) != 0 {
			fail(errors.New(cliCopy("workflow", "session.task_close_invalid", "Use --task-dir with --close and --close-revision from the Bot's message. Omit delivery evidence, landing proof, and attachments.")))
		}
		os.Exit(reportTaskClose(os.Stdout, os.Stderr, b, *taskDir, *close, *closeRevision, *closeKey))
	}
	var reportFiles []session.ReportFile
	for _, p := range reportFilePaths {
		rf, err := session.ReadReportFileFromDisk(p)
		if err != nil {
			fail(err)
		}
		reportFiles = append(reportFiles, rf)
	}
	if len(reportFiles) > 0 {
		checked, err := session.ValidateReportFiles(reportFiles, true)
		if err != nil {
			fail(err)
		}
		reportFiles = checked
	}
	os.Exit(reportSessionWithReport(os.Stdout, os.Stderr, b, *summary, *conversation, *terminal, evidence, os.Getenv, landing, close, reportFiles))
}

func sessionUsage() {
	fmt.Fprintln(os.Stderr, cliCopy("workflow", "session.usage_clawdline_session_report_summary_sentence_conversation_id", "usage: clawdline session report --summary <sentence> [--conversation id | --terminal id] [--port n]"))
	fmt.Fprintln(os.Stderr, cliCopy("workflow", "session.records_this_session_s_finished_turn_delivered_awaiting", "  records this session's finished turn: delivered, awaiting approval"))
	fmt.Fprintln(os.Stderr, cliCopy("workflow", "session.usage_clawdline_session_close_dry_run_conversation_id", "usage: clawdline session close [--dry-run] [--conversation id] [--terminal id] [--port n]"))
	fmt.Fprintln(os.Stderr, cliCopy("workflow", "session.audits_what_this_session_or_a_feature_root", "  audits what this session (or a Feature Root its Epic opened) still owes, and closes it only when nothing is"))
	fmt.Fprintln(os.Stderr, cliCopy("workflow", "session.usage_clawdline_session_smart_title", "usage: clawdline session smart-title [--conversation id | --terminal id] [--port n]"))
	fmt.Fprintln(os.Stderr, cliCopy("workflow", "session.renames_this_session_with_smart_naming", "  renames this Session with Smart naming, as Session info's button does, and prints the new title"))
	os.Exit(2)
}

// reportSession is the command, answering its exit status.
func reportSession(stdout, stderr io.Writer, b *broker, summary, conversation, terminal string,
	getenv func(string) string) int {
	return reportSessionEvidence(stdout, stderr, b, summary, conversation, terminal, "", getenv)
}

func readDeliveryEvidenceFile(path string) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, session.DeliveryEvidenceError("delivery_evidence_invalid")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return nil, session.DeliveryEvidenceError("delivery_evidence_invalid")
	}
	raw, err := io.ReadAll(io.LimitReader(f, session.DeliveryEvidenceBytesLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, session.DeliveryEvidenceError("delivery_evidence_invalid")
	}
	if len(raw) > session.DeliveryEvidenceBytesLimit {
		return nil, session.DeliveryEvidenceError("delivery_evidence_too_large")
	}
	return raw, nil
}

func reportSessionEvidence(stdout, stderr io.Writer, b *broker, summary, conversation, terminal, evidence string, getenv func(string) string, landing ...contract.BrokerSessionDeliveryLanding) int {
	var proof contract.BrokerSessionDeliveryLanding
	if len(landing) != 0 {
		proof = landing[0]
	}
	return reportSessionWithClose(stdout, stderr, b, summary, conversation, terminal, evidence, getenv, proof, nil)
}

func reportSessionWithClose(stdout, stderr io.Writer, b *broker, summary, conversation, terminal, evidence string, getenv func(string) string, landing contract.BrokerSessionDeliveryLanding, close *session.ReportClose) int {
	return reportSessionWithReport(stdout, stderr, b, summary, conversation, terminal, evidence, getenv, landing, close, nil)
}

func reportSessionWithReport(stdout, stderr io.Writer, b *broker, summary, conversation, terminal, evidence string, getenv func(string) string, landing contract.BrokerSessionDeliveryLanding, close *session.ReportClose, reportFiles []session.ReportFile) int {
	var digest string
	var commits int
	if evidence != "" {
		var err error
		digest, commits, err = session.ValidateDeliveryEvidence(evidence, summary)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	// Its length is the daemon's to judge (1–500 characters): one rule, in
	// the one place that enforces it.
	summary = strings.TrimSpace(summary)
	if summary == "" {
		fmt.Fprintln(stderr, cliCopy("workflow", "session.clawdline_session_report_summary_is_required_one_concrete", "clawdline session report: --summary is required: one concrete sentence about what was delivered"))
		return 2
	}
	if conversation == "" {
		var err error
		// With --terminal the conversation only asks for the reminders, which
		// are left out rather than asked for the wrong one.
		if conversation, _, err = conversationFromEnv(getenv); err != nil && terminal == "" {
			fmt.Fprintf(stderr, cliCopy("workflow", "session.clawdline_session_report_s_nothing_was_reported", "clawdline session report: %s Nothing was reported.\n"), conversationRefusal(err, "--conversation"))
			return 2
		}
	}
	if terminal == "" {
		if conversation == "" {
			fmt.Fprintf(stderr, cliCopy("workflow", "session.clawdline_session_report_cannot_tell_which_conversation_this", "clawdline session report: cannot tell which conversation this is: none of %s is set. ")+
				cliCopy("workflow", "session.pass_conversation_this_assistant_s_conversation_id_nothing", "Pass --conversation <this assistant's conversation id>. Nothing was reported.\n"),
				strings.Join(conversationEnv, ", "))
			return 2
		}
		who, err := b.request(http.MethodGet, "/v1/orchestrator/whoami",
			url.Values{"conversation_id": {conversation}}, nil, "")
		if err != nil {
			fmt.Fprintln(stderr, cliCopy("workflow", "session.clawdline_session_report", "clawdline session report:"), err)
			return 1
		}
		if !who.ok() {
			if code, _ := who.refusal(); who.Status == http.StatusConflict && code == orchestrator.BotTurnHasNoTerminal {
				fmt.Fprintln(stdout, cliCopy("workflow", "session.bot_turn_receipt", "Clawdline records this Bot turn when it ends."))
				return 0
			}
			return report(stdout, stderr, "session report (whoami)", who)
		}
		var id struct {
			TerminalID string `json:"terminal_id"`
		}
		if json.Unmarshal(who.Body, &id) != nil || id.TerminalID == "" {
			fmt.Fprintln(stderr, cliCopy("workflow", "session.clawdline_session_report_whoami_answered_without_a_terminal", "clawdline session report: whoami answered without a terminal id. Nothing was reported."))
			return 1
		}
		terminal = id.TerminalID
	}
	// One path segment: a tmux id such as %47 is otherwise read as an escape.
	path := "/v1/orchestrator/sessions/" + url.PathEscape(terminal) + "/complete"
	body := map[string]any{"summary": summary}
	if landing.Commit != "" {
		if !orchestrator.WorkReportCommit(landing.Commit) {
			fmt.Fprintln(stderr, cliCopy("workflow", "session.landed_commit_invalid", "Use the full commit ID with --landed-commit."))
			return 2
		}
		body["landing"] = landing
	}
	if close != nil {
		body["close"] = close
	}
	if len(reportFiles) > 0 {
		body["report_files"] = reportFiles
	}
	key := ""
	if evidence != "" {
		body["delivery_evidence"] = evidence
		identity := terminal + "\x00" + conversation + "\x00" + digest
		if p, ok := body["landing"]; ok {
			raw, _ := json.Marshal(p)
			identity += "\x00" + string(raw)
		}
		if close != nil {
			raw, _ := json.Marshal(close)
			identity += "\x00" + string(raw)
		}
		if len(reportFiles) > 0 {
			raw, _ := json.Marshal(reportFiles)
			identity += "\x00" + string(raw)
		}
		sum := sha256.Sum256([]byte(identity))
		key = "delivery-" + hex.EncodeToString(sum[:])
	}
	a, err := b.request(http.MethodPost, path, nil, body, key)
	if err != nil {
		fmt.Fprintln(stderr, cliCopy("workflow", "session.clawdline_session_report", "clawdline session report:"), err)
		return 1
	}
	if evidence != "" && a.ok() {
		var ack struct {
			OK      bool   `json:"ok"`
			Digest  string `json:"delivery_evidence_sha256"`
			Commits int    `json:"delivery_evidence_commits"`
		}
		if json.Unmarshal(a.Body, &ack) != nil || !ack.OK || ack.Digest != digest || ack.Commits != commits {
			fmt.Fprintln(stderr, "delivery_evidence_ack_unknown")
			return 1
		}
	}
	code := report(stdout, stderr, "session report", a)
	if code == 0 {
		remindOpenTodos(stderr, a.Body)
		if conversation != "" {
			remindUnacknowledgedCompletions(stderr, b, conversation)
		}
	}
	return code
}

// remindUnacknowledgedCompletions says, after the receipt, which of this
// root's children finished without the root acknowledging it — the line it
// was typed may never have reached it (a question on screen, a notice that
// gave up). It asks the root's own session-todos, the list a turn boundary
// reads; the receipt stands whatever this finds, and a list that could not be
// read is said as unknown, never as none. With only --terminal there is no
// conversation to ask about, and nothing is said.
func remindUnacknowledgedCompletions(stderr io.Writer, b *broker, conversation string) {
	unknown := cliCopy("workflow", "session.whether_a_child_of_this_session_finished_without", "Whether a child of this Session finished without being acknowledged could not be read.")
	a, err := b.request(http.MethodGet, "/v1/work/v2/agent/session-todos/"+url.PathEscape(conversation), nil, nil, "")
	if err != nil || !a.ok() {
		fmt.Fprintln(stderr, unknown)
		return
	}
	var answer struct {
		Completions []struct {
			TaskID      string `json:"task_id"`
			Title       string `json:"title"`
			State       string `json:"state"`
			ResultPath  string `json:"result_path"`
			NoticeID    string `json:"notice_id"`
			NoticeState string `json:"notice_state"`
		} `json:"unacknowledged_completions"`
		Unknown bool `json:"unacknowledged_completions_unknown"`
	}
	if json.Unmarshal(a.Body, &answer) != nil || answer.Unknown {
		fmt.Fprintln(stderr, unknown)
		return
	}
	if len(answer.Completions) == 0 {
		return
	}
	if len(answer.Completions) == 1 {
		fmt.Fprintf(stderr, cliCopy("workflow", "session.child_completion_one", "%d child task of this Session finished and is not acknowledged:\n"), len(answer.Completions))
	} else {
		fmt.Fprintf(stderr, cliCopy("workflow", "session.child_completion_many", "%d child tasks of this Session finished and are not acknowledged:\n"), len(answer.Completions))
	}
	for _, c := range answer.Completions {
		fmt.Fprintf(stderr, cliCopy("workflow", "session.s_s_s_notice_s", "  %s  %s (%s; notice %s)\n"), c.TaskID, c.Title, c.State, c.NoticeState)
		fmt.Fprintf(stderr, cliCopy("workflow", "session.then_clawdline_task_show_s_reading_it_closes", "    then: clawdline task show %s (reading it closes the notice)\n"), c.TaskID)
	}
}

// remindOpenTodos says, after the receipt, which to-dos the person sent to
// this Session are still not checked off. The receipt stands either way: a
// turn may end with to-dos open, and the exit status does not change.
func remindOpenTodos(stderr io.Writer, body []byte) {
	var answer struct {
		OpenTodos []struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"open_todos"`
		Truncated bool `json:"open_todos_truncated"`
		Unknown   bool `json:"open_todos_unknown"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return
	}
	if answer.Unknown {
		fmt.Fprintln(stderr, cliCopy("workflow", "session.the_to_dos_sent_to_this_session_could", "The to-dos sent to this Session could not be read, so whether any are still open is unknown."))
		return
	}
	if len(answer.OpenTodos) == 0 {
		return
	}
	count := fmt.Sprint(len(answer.OpenTodos))
	if answer.Truncated {
		count = cliCopy("workflow", "session.at_least", "At least ") + count
	}
	phrase := cliCopy("workflow", "session.to_dos_were_sent_to_this_session_and", "to-dos were sent to this Session and are not checked off:")
	if len(answer.OpenTodos) == 1 && !answer.Truncated {
		phrase = cliCopy("workflow", "session.to_do_was_sent_to_this_session_and", "to-do was sent to this Session and is not checked off:")
	}
	fmt.Fprintln(stderr, count, phrase)
	for _, td := range answer.OpenTodos {
		fmt.Fprintf(stderr, "  %s  %s\n", td.ID, td.Text)
	}
	fmt.Fprintln(stderr, cliCopy("workflow", "session.complete_each_finished_one_with_clawdline_todo_done", "Complete each finished one with: clawdline todo done <id>"))
}

// conversationFromEnv is this assistant's conversation from the environment
// and the variable that named it. A process can carry another assistant's
// variable too — a Codex started from a tmux whose global environment holds a
// Claude Code session id — and the order of conversationEnv cannot say which
// is the one running, so two assistants naming different conversations is an
// error, never the first one asked. Empty, with no error, when none is set.
func conversationFromEnv(getenv func(string) string) (id, name string, err error) {
	var found []string
	seen := map[string]string{} // assistant -> its conversation
	for _, env := range conversationEnv {
		v, readErr := conversationEnvValue(getenv, env)
		if readErr != nil {
			return "", "", readErr
		}
		if v == "" {
			continue
		}
		assistant, readErr := conversationAssistantFromEnv(getenv, env, v)
		if readErr != nil {
			return "", "", readErr
		}
		if _, ok := seen[assistant]; ok {
			continue
		}
		seen[assistant] = v
		found = append(found, env+"="+v)
		if id == "" {
			id, name = v, env
		} else if v != id {
			err = twoConversationsError(found)
		}
	}
	if err != nil {
		return "", "", err
	}
	return id, name, nil
}

// conversationEnvValue reads only the explicit pointer, never searches for an
// identity. A record is an address; broker and Squad authorization are unchanged.
type protocolSessionIdentity struct {
	Assistant      string `json:"assistant"`
	ConversationID string `json:"conversation_id"`
}

func conversationEnvValue(getenv func(string) string, name string) (string, error) {
	if name != "CLAWDLINE_PROTOCOL_SESSION_FILE" {
		return strings.TrimSpace(getenv(name)), nil
	}
	record, err := readProtocolSessionIdentity(getenv)
	return record.ConversationID, err
}

func conversationAssistantFromEnv(getenv func(string) string, name, conversation string) (string, error) {
	if name != "CLAWDLINE_PROTOCOL_SESSION_FILE" {
		return conversationAssistant[name], nil
	}
	record, err := readProtocolSessionIdentity(getenv)
	if err != nil {
		return "", err
	}
	if record.ConversationID != conversation {
		return "", errors.New("protocol_session_identity_changed")
	}
	return record.Assistant, nil
}

func readProtocolSessionIdentity(getenv func(string) string) (protocolSessionIdentity, error) {
	path := getenv("CLAWDLINE_PROTOCOL_SESSION_FILE")
	if path == "" {
		return protocolSessionIdentity{}, nil
	}
	invalid := func() (protocolSessionIdentity, error) {
		return protocolSessionIdentity{}, errors.New(cliCopy("workflow", "session.protocol_identity_invalid", "CLAWDLINE_PROTOCOL_SESSION_FILE must name a readable plain JSON file with assistant antigravity or grok and a nonempty conversation_id"))
	}
	if !filepath.IsAbs(path) {
		return invalid()
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > brokerTokenLimit {
		return invalid()
	}
	f, err := os.Open(path)
	if err != nil {
		return invalid()
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return invalid()
	}
	raw, err := io.ReadAll(io.LimitReader(f, brokerTokenLimit+1))
	if err != nil || len(raw) > brokerTokenLimit {
		return invalid()
	}
	var record protocolSessionIdentity
	if json.Unmarshal(raw, &record) != nil || (record.Assistant != "antigravity" && record.Assistant != "grok") || strings.TrimSpace(record.ConversationID) == "" {
		return invalid()
	}
	return record, nil
}

// twoConversationsError lists the variables, as NAME=value, of two assistants
// that name different conversations.
type twoConversationsError []string

func (e twoConversationsError) Error() string {
	return cliCopy("workflow", "session.cannot_tell_which_assistant_is_running_this", "cannot tell which assistant is running this: ") + strings.Join(e, cliCopy("workflow", "session.and", " and ")) +
		cliCopy("workflow", "session.name_different_conversations_and_one_of_them_was", " name different conversations, and one of them was inherited from another assistant")
}

// conversationRefusal is the sentence that says how to settle an ambiguous
// environment: the command's own flag, or unsetting the other assistant's
// variable.
func conversationRefusal(err error, flag string) string {
	return fmt.Sprintf(cliCopy("workflow", "session.v_pass_s_the_conversation_id_of_the", "%v. Pass %s <the conversation id of the assistant running this command>, ")+
		cliCopy("workflow", "session.or_run_it_without_the_other_assistant_s", "or run it without the other assistant's variable (for example `env -u CLAUDE_CODE_SESSION_ID clawdline …` from Codex)."),
		err, flag)
}

// `clawdline session close` lets a Session close itself, an Epic close a Root
// it opened, or a message board Lead close an enrolled Session. It reads closeability
// first, prints every blocker with who moves it, and closes only a `safe`
// one, naming the version it read so a Session that changed meanwhile is not
// closed on an old answer. It never forces: the daemon refuses force from an
// agent, and this command has no way to ask for it.

func sessionCloseCommand(args []string) {
	fs := flag.NewFlagSet("session close", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dryRun := fs.Bool("dry-run", false, cliCopy("workflow", "session.audit_only_print_what_the_session_still_owes", "audit only: print what the Session still owes, close nothing"))
	conversation := fs.String("conversation", "", cliCopy("workflow", "session.this_assistant_s_conversation_id_default_from_the", "this assistant's conversation id (default: from the environment)"))
	terminal := fs.String("terminal", "", cliCopy("workflow", "session.the_terminal_to_close_default_this_session_s", "the terminal to close (default: this Session's own)"))
	port := fs.Int("port", 0, cliCopy("workflow", "session.the_daemon_s_port_default_clawdline_next_port", "the daemon's port (default CLAWDLINE_NEXT_PORT, else 7727)"))
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		sessionUsage()
	}
	b, err := openBroker(*port)
	if err != nil {
		fail(err)
	}
	os.Exit(closeSession(os.Stdout, os.Stderr, b, *conversation, *terminal, *dryRun, os.Getenv))
}

// sessionCloseAudit is the daemon's closeability answer for an agent.
type sessionCloseAudit struct {
	TerminalID string `json:"terminal_id"`
	State      string `json:"state"`
	Version    string `json:"version"`
	Authority  string `json:"authority"`
	Reasons    []struct {
		Code        string `json:"code"`
		Kind        string `json:"kind"`
		SubjectKind string `json:"subject_kind"`
		SubjectID   string `json:"subject_id"`
		Mover       struct {
			Kind         string `json:"kind"`
			Self         bool   `json:"self"`
			PersonNeeded bool   `json:"person_needed"`
			SessionID    string `json:"session_id"`
		} `json:"mover"`
	} `json:"reasons"`
}

// closeSession is the command, answering its exit status.
func closeSession(stdout, stderr io.Writer, b *broker, conversation, terminal string, dryRun bool,
	getenv func(string) string) int {
	if conversation == "" {
		var err error
		if conversation, _, err = conversationFromEnv(getenv); err != nil {
			fmt.Fprintf(stderr, cliCopy("workflow", "session.clawdline_session_close_s_nothing_was_closed", "clawdline session close: %s Nothing was closed.\n"), conversationRefusal(err, "--conversation"))
			return 2
		}
	}
	if conversation == "" {
		fmt.Fprintf(stderr, cliCopy("workflow", "session.clawdline_session_close_cannot_tell_which_conversation_this", "clawdline session close: cannot tell which conversation this is: none of %s is set. ")+
			cliCopy("workflow", "session.pass_conversation_this_assistant_s_conversation_id_nothing_0954f9", "Pass --conversation <this assistant's conversation id>. Nothing was closed.\n"),
			strings.Join(conversationEnv, ", "))
		return 2
	}
	if terminal == "" {
		who, err := b.request(http.MethodGet, "/v1/orchestrator/whoami",
			url.Values{"conversation_id": {conversation}}, nil, "")
		if err != nil {
			fmt.Fprintln(stderr, cliCopy("workflow", "session.clawdline_session_close", "clawdline session close:"), err)
			return 1
		}
		if !who.ok() {
			return report(stdout, stderr, "session close (whoami)", who)
		}
		var id struct {
			TerminalID string `json:"terminal_id"`
		}
		if json.Unmarshal(who.Body, &id) != nil || id.TerminalID == "" {
			fmt.Fprintln(stderr, cliCopy("workflow", "session.clawdline_session_close_whoami_answered_without_a_terminal", "clawdline session close: whoami answered without a terminal id. Nothing was closed."))
			return 1
		}
		terminal = id.TerminalID
	}
	base := "/v1/work/v2/agent/sessions/" + url.PathEscape(terminal)
	a, err := b.request(http.MethodGet, base+"/closeability", url.Values{"session_id": {conversation}}, nil, "")
	if err != nil {
		fmt.Fprintln(stderr, cliCopy("workflow", "session.clawdline_session_close", "clawdline session close:"), err)
		return 1
	}
	if !a.ok() {
		return report(stdout, stderr, "session close (closeability)", a)
	}
	var audit sessionCloseAudit
	if json.Unmarshal(a.Body, &audit) != nil || audit.State == "" {
		fmt.Fprintln(stderr, cliCopy("workflow", "session.clawdline_session_close_the_closeability_answer_could_not", "clawdline session close: the closeability answer could not be read. Nothing was closed."))
		return 1
	}
	printCloseAudit(stdout, audit)
	turn := audit.onlyThisTurn()
	if turn && dryRun {
		fmt.Fprintf(stdout, cliCopy("workflow", "session.s_the_only_thing_left_is_this_turn", "%s: the only thing left is this turn; a real run would schedule the close for when ")+
			cliCopy("workflow", "session.the_turn_ends_dry_run_nothing_was_scheduled", "the turn ends (dry run: nothing was scheduled).\n"), terminal)
		return 0
	}
	if audit.State != "safe" && !turn {
		fmt.Fprintf(stderr, cliCopy("workflow", "session.clawdline_session_close_s_is_s_nothing_was", "clawdline session close: %s is %s; nothing was closed.\n"), terminal, audit.State)
		return 1
	}
	if dryRun {
		fmt.Fprintf(stdout, cliCopy("workflow", "session.s_is_safe_to_close_dry_run_nothing", "%s is safe to close (dry run: nothing was closed).\n"), terminal)
		return 0
	}
	c, err := b.request(http.MethodPost, base+"/close", nil, map[string]string{
		"session_id": conversation, "expected_closeability_version": audit.Version,
	}, "")
	if err != nil {
		fmt.Fprintln(stderr, cliCopy("workflow", "session.clawdline_session_close", "clawdline session close:"), err)
		return 1
	}
	if turn && c.Status == http.StatusAccepted {
		fmt.Fprintf(stdout, cliCopy("workflow", "session.s_close_scheduled_it_is_carried_out_when", "%s: close scheduled. It is carried out when this turn ends, if nothing else is owed by ")+
			cliCopy("workflow", "session.then_type_nothing_after_this_command_a_daemon", "then; type nothing after this command. A daemon restart before then drops it: run it again.\n"), terminal)
		return 0
	}
	return report(stdout, stderr, "session close", c)
}

// onlyThisTurn is the daemon's own test (agent_close_schedule.go): a Session
// closing itself whose one blocker is the turn it is running.
func (audit sessionCloseAudit) onlyThisTurn() bool {
	if audit.Authority != "self" || audit.State != "blocked" || len(audit.Reasons) == 0 {
		return false
	}
	for _, r := range audit.Reasons {
		if r.Code != "terminal_working" || r.SubjectID != audit.TerminalID {
			return false
		}
	}
	return true
}

// printCloseAudit names every blocker and who moves it.
func printCloseAudit(w io.Writer, audit sessionCloseAudit) {
	fmt.Fprintf(w, cliCopy("workflow", "session.s_s_closing_as_s", "%s: %s (closing as %s)\n"), audit.TerminalID, audit.State, audit.Authority)
	for _, r := range audit.Reasons {
		mover := r.Mover.Kind
		switch {
		case r.Mover.Self:
			mover = cliCopy("workflow", "session.this_session", "this session")
		case r.Mover.PersonNeeded:
			mover = cliCopy("workflow", "session.the_person", "the person")
		case r.Mover.SessionID != "":
			mover = cliCopy("workflow", "session.session", "session ") + r.Mover.SessionID
		}
		subject := ""
		if r.SubjectID != "" {
			subject = " " + strings.TrimSpace(r.SubjectKind+" "+r.SubjectID)
		}
		fmt.Fprintf(w, cliCopy("workflow", "session.s_s_s_moved_by_s", "  %s (%s)%s — moved by %s\n"), r.Code, r.Kind, subject, mover)
	}
}

// `clawdline session smart-title`: the Smart naming that Session info's button
// runs, for the Session that runs this command. Asked by the voice copilot to
// "use smart naming", a Codex Session in another project tried to drive the
// app's window instead (2026-11-13): no command or guide line named it.
func sessionSmartTitleCommand(args []string) {
	fs := flag.NewFlagSet("session smart-title", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	conversation := fs.String("conversation", "", cliCopy("workflow", "session.this_assistant_s_conversation_id_default_from_the", "this assistant's conversation id (default: from the environment)"))
	terminal := fs.String("terminal", "", cliCopy("workflow", "session.the_terminal_to_rename_default_this_session_s", "the terminal to rename (default: this Session's own)"))
	port := fs.Int("port", 0, cliCopy("workflow", "session.the_daemon_s_port_default_clawdline_next_port", "the daemon's port (default CLAWDLINE_NEXT_PORT, else 7727)"))
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		sessionUsage()
	}
	b, err := openBroker(*port)
	if err != nil {
		fail(err)
	}
	os.Exit(smartTitleSession(os.Stdout, os.Stderr, b, *conversation, *terminal, os.Getenv))
}

// smartTitleSession is the command, answering its exit status.
func smartTitleSession(stdout, stderr io.Writer, b *broker, conversation, terminal string, getenv func(string) string) int {
	prefix := cliCopy("workflow", "session.clawdline_session_smart_title", "clawdline session smart-title:")
	if terminal == "" {
		if conversation == "" {
			var err error
			if conversation, _, err = conversationFromEnv(getenv); err != nil {
				fmt.Fprintln(stderr, prefix, conversationRefusal(err, "--conversation"))
				return 2
			}
		}
		if conversation == "" {
			fmt.Fprintf(stderr, cliCopy("workflow", "session.smart_title_cannot_tell_which_session", "clawdline session smart-title: cannot tell which Session this is: none of %s is set. Pass --conversation or --terminal.\n"),
				strings.Join(conversationEnv, ", "))
			return 2
		}
		who, err := b.request(http.MethodGet, "/v1/orchestrator/whoami", url.Values{"conversation_id": {conversation}}, nil, "")
		if err != nil {
			fmt.Fprintln(stderr, prefix, err)
			return 1
		}
		if !who.ok() {
			return report(stdout, stderr, "session smart-title (whoami)", who)
		}
		var id struct {
			TerminalID string `json:"terminal_id"`
		}
		if json.Unmarshal(who.Body, &id) != nil || id.TerminalID == "" {
			fmt.Fprintln(stderr, cliCopy("workflow", "session.smart_title_whoami_without_terminal", "clawdline session smart-title: whoami answered without a terminal id. Nothing was renamed."))
			return 1
		}
		terminal = id.TerminalID
	}
	a, err := b.request(http.MethodPost, "/v1/orchestrator/sessions/"+url.PathEscape(terminal)+"/smart-title", nil, nil, newKey("smart-title"))
	if err != nil {
		fmt.Fprintln(stderr, prefix, err)
		return 1
	}
	if !a.ok() {
		return report(stdout, stderr, "session smart-title", a)
	}
	var named struct {
		Title        string `json:"title"`
		DisplayTitle string `json:"display_title"`
	}
	_ = json.Unmarshal(a.Body, &named)
	title := named.DisplayTitle
	if title == "" {
		title = named.Title
	}
	fmt.Fprintf(stdout, cliCopy("workflow", "session.smart_title_renamed", "This Session is now named \"%s\".\n"), title)
	return 0
}
