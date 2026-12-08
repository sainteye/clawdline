package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func reportTaskClose(stdout, stderr io.Writer, b *broker, dir string, close session.ReportClose, revision int64, key string) int {
	id, secret, err := taskdir.LoadCredential(dir)
	if err != nil {
		printTaskCredentialError(stderr, "session report", err)
		return 1
	}
	raw, _ := json.Marshal(struct {
		Close    session.ReportClose `json:"close"`
		Revision int64               `json:"input_revision"`
	}{close, revision})
	if key == "" {
		sum := sha256.Sum256(raw)
		key = hex.EncodeToString(sum[:])
	}
	req, err := http.NewRequest(http.MethodPost, b.base+"/v1/orchestrator/tasks/"+id+"/complete?mode=close_amendment", bytes.NewReader(raw))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	req.Header.Set(beatsvc.HeaderTaskSecret, secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	res, err := b.client.Do(req)
	if err != nil {
		fmt.Fprintln(stderr, cliCopy("task", "finish.report_unconfirmed", "The broker did not confirm receipt. Retry the same command to confirm the saved report."))
		return 1
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, collectAnswerLimit))
	if err != nil {
		return 1
	}
	return report(stdout, stderr, "session report", answer{Status: res.StatusCode, Body: []byte(strings.ReplaceAll(string(body), secret, "[redacted]"))})
}
