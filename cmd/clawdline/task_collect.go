package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
)

// askCollect is POST …/tasks/<id>/complete: "collect it now", carrying
// nothing but the task's own secret (D15).
func askCollect(stdout, stderr io.Writer, done taskdir.Finished, port int, client *http.Client) int {
	url := "http://127.0.0.1:" + strconv.Itoa(port) + "/v1/orchestrator/tasks/" + done.TaskID + "/complete"
	if done.ReportRound > 0 {
		url += "?report_round=" + strconv.Itoa(done.ReportRound)
	}
	req, err := http.NewRequest(http.MethodPost, url, nil)
	if err != nil {
		fmt.Fprintln(stderr, "clawdline task finish:", err)
		return 1
	}
	req.Header.Set(orchestrator.HeaderTaskSecret, done.Secret)
	res, err := taskHTTPClient(client, 10*time.Second).Do(req)
	if err != nil {
		// No loopback in this sandbox, or no daemon on that port: the file is
		// the report, and it is in place.
		if done.ReportRound > 0 {
			fmt.Fprintln(stderr, cliCopy("task", "finish.report_unconfirmed", "The broker did not confirm receipt. Retry the same command to confirm the saved report."))
			return 1
		}
		fmt.Fprintf(stdout, cliCopy("task", "finish.broker_unreachable_result_saved", "The broker at 127.0.0.1:%d could not be asked to collect it now (%v). Nothing is lost: "+
			"result.json is the completion signal, and the broker reads it at its next look.\n"), port, err)
		return 0
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, collectAnswerLimit))
	code, message := "", ""
	if refusal, ok := parseCLIHTTPRefusal(body); ok {
		code, message = refusal.Code, refusal.humanDetail(currentCLILanguage())
		message = strings.ReplaceAll(message, done.Secret, "[redacted]")
	}
	if done.ReportRound > 0 {
		if res.StatusCode == http.StatusOK {
			fmt.Fprintln(stdout, cliCopy("task", "finish.report_collected", "The broker collected the report. End this turn and wait for the dispatcher."))
			return 0
		}
		if res.StatusCode >= http.StatusInternalServerError {
			fmt.Fprintln(stderr, cliCopy("task", "finish.report_unconfirmed", "The broker did not confirm receipt. Retry the same command to confirm the saved report."))
			return 1
		}
		if code == "" {
			code = res.Status
		}
		fmt.Fprintf(stderr, cliCopy("task", "finish.report_refused", "The broker refused the report (%s): %s\n"), code, message)
		for _, line := range (answer{Status: res.StatusCode, Body: body}).refusalExtras() {
			if strings.HasPrefix(line, "field: ") || strings.HasPrefix(line, "next_step: ") {
				fmt.Fprintln(stderr, strings.ReplaceAll(line, done.Secret, "[redacted]"))
			}
		}
		return 1
	}
	switch {
	case res.StatusCode == http.StatusOK:
		fmt.Fprintln(stdout, cliCopy("task", "finish.collected", "The broker collected it: this task is settled on result.json."))
		return 0
	case code == "already_done":
		fmt.Fprintln(stdout, cliCopy("task", "finish.already_collected", "The broker had already collected it."))
		return 0
	case code == taskdir.ErrCredentialUnavailable.Error():
		printTaskCredentialError(stderr, "finish", taskdir.ErrCredentialUnavailable)
		return 1
	case code == "result_rejected" || code == "result_unreadable" || code == "forbidden":
		// Published, and refused: the broker will never settle on this file,
		// and finish does not replace a result.json. Say how to get out.
		fmt.Fprintf(stderr, cliCopy("task", "finish.refused", "The broker refused result.json (%s): %s\n"), code, message)
		fmt.Fprintf(stderr, cliCopy("task", "finish.replace", "It stays where it is. To replace it, delete %s, write result.json.tmp again and run this again.\n"),
			done.Path)
		return 1
	}
	said := res.Status
	if code != "" {
		said = code + ": " + strings.TrimSpace(message)
	}
	fmt.Fprintf(stdout, cliCopy("task", "finish.not_collected_prefix", "The broker did not collect it now (%s). result.json is in place, and the broker reads it ")+
		cliCopy("task", "finish.not_collected_suffix", "at its next look.\n"), said)
	return 0
}

// `clawdline task accept <task dir>`: a child signing for its briefing.
//
// The briefing used to carry the curl line for …/accepted, a paragraph on
// why `--fail-with-body`, and a second recipe for accepted.json when there is
// no loopback — 0.6% of every child's cost, measured on 2026-09-26, to say
// one thing. This is that thing as one line, and it does what `task finish`
// does when the broker cannot be reached: leaves the file the broker collects.
//
// The CLI reads the local credential. Legacy tasks still accept their
// credential through the environment or standard input.
//
// Exit status: 0 when the broker has the receipt or the receipt file is in
// place; 1 when the broker refused it, or nothing could be written; 2 for a
// usage mistake.

// A legacy or offline broker can still receive an ordinary active-round
// report. A later amendment needs proof of the input revision it covered.
func taskCloseInputRevision(dir string, port int, client *http.Client) *int64 {
	id, secret, err := taskdir.LoadCredential(dir)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	url := "http://127.0.0.1:" + strconv.Itoa(port) + "/v1/orchestrator/tasks/" + id + "/complete?mode=close_revision"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set(orchestrator.HeaderTaskSecret, secret)
	res, err := taskHTTPClient(client, time.Second).Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	var body struct {
		InputRevision *int64 `json:"input_revision"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, collectAnswerLimit)).Decode(&body) != nil {
		return nil
	}
	return body.InputRevision
}
