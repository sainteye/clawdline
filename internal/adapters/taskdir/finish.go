package taskdir

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// The child's half of finishing: `clawdline task finish <task dir>`
// (docs/design-decisions.md D16).
//
// It replaces the validator the briefing used to carry as base64 inside a
// `node -e` line. The rules are that validator's, one for one, with one it
// lacked: the file must decode the way the broker decodes it. The two files it
// leaves behind are the old validator's too — the `.ready` marker binding the
// validated bytes, then `result.json` — so the broker reads a result finished
// this way exactly as it read one finished the old way. What changes is what a
// child needs: the
// binary that dispatched it, which is on this machine by construction, rather
// than a node that is on no Linux or Windows child's PATH by promise.
//
// One thing is deliberately different. The old line ended in `mv`, which
// replaces a result.json already there; this creates it only if it is absent,
// as the broker's own adoption does (AdoptReady). A result the broker may
// already have settled on is not rewritten by a second run.

// InvalidResult is a result.json.tmp the preflight refused, with the reason in
// the validator's words. Nothing was written: the tmp file is left for the
// child to correct.
type InvalidResult struct{ Reason string }

func (e InvalidResult) Error() string { return "task result preflight: invalid — " + e.Reason }

// ErrResultDiffers is a finish that found result.json already there holding
// other bytes. The task has reported once; nothing was replaced.
var ErrResultDiffers = errors.New("result.json already exists and holds a different result")

// Finished is what a finish did.
type Finished struct {
	TaskID string
	// Secret is the result's own task_secret, which the caller needs to ask
	// the broker to collect now. It is never printed.
	Secret string
	// Path is result.json.
	Path string
	// Already is result.json having been in place with exactly these bytes:
	// a second run of the same finish, which changes nothing.
	Already     bool
	ReportRound int
}

// Finish validates dir/result.json.tmp against dir/task.json and publishes it
// as dir/result.json. Optional extraReportFiles are disk paths explicitly
// attached via `clawdline task finish --report-file`.
//
// New tasks sign the draft locally and publish the checked bytes by link.
// Legacy tasks keep their signed-draft marker and broker adoption protocol.
func Finish(dir string, extraReportFiles ...string) (Finished, error) {
	return finish(dir, "result.json", 0, nil, extraReportFiles)
}

func FinishReport(dir string, round int, extraReportFiles ...string) (Finished, error) {
	return FinishReportAtInput(dir, round, nil, extraReportFiles...)
}

// FinishReportAtInput binds the newly signed bytes to the input revision
// observed before publication. Retrying reads the same signed bytes.
func FinishReportAtInput(dir string, round int, inputRevision *int64, extraReportFiles ...string) (Finished, error) {
	if round < 1 || round > pa.MaxWorkContinuations+1 {
		return Finished{}, InvalidResult{Reason: "report round is outside the allowed range"}
	}
	return finish(dir, reportFileName(round), round, inputRevision, extraReportFiles)
}

func reportFileName(round int) string {
	return "report-" + strconv.Itoa(round) + ".json"
}

func finish(dir, name string, round int, inputRevision *int64, extraReportFiles []string) (Finished, error) {
	taskBody, err := readBounded(filepath.Join(dir, "task.json"), resultLimit)
	if os.IsNotExist(err) {
		return Finished{}, ErrCredentialUnavailable
	}
	if err != nil {
		return Finished{}, InvalidResult{Reason: unreadable("task.json", err)}
	}
	id, local, err := credentialFromBrief(dir, taskBody)
	if err != nil {
		return Finished{}, err
	}
	if round != 0 && local == "" {
		return Finished{}, ErrCredentialUnavailable
	}
	out := Finished{TaskID: id, Secret: local, Path: filepath.Join(dir, name), ReportRound: round}
	draft := name + ".tmp"
	resultBody, err := readBounded(filepath.Join(dir, draft), resultLimit)
	if local != "" && os.IsNotExist(err) {
		if there, finalErr := readBounded(out.Path, resultLimit); finalErr == nil {
			resultBody, err = there, nil
			out.Already = true
		}
	}
	if err != nil {
		return Finished{}, InvalidResult{Reason: unreadable(draft, err)}
	}
	task, err := jsonObject(taskBody, "task.json")
	if err != nil {
		return Finished{}, err
	}
	result, err := jsonObject(resultBody, draft)
	if err != nil {
		return Finished{}, err
	}
	if !out.Already && len(extraReportFiles) > 0 {
		attached := make([]session.ReportFile, 0, len(extraReportFiles))
		if existing, present := result["report_files"]; present {
			raw, err := json.Marshal(existing)
			if err != nil || json.Unmarshal(raw, &attached) != nil {
				return Finished{}, InvalidResult{Reason: "report_files must be a list of report file objects"}
			}
		}
		for _, p := range extraReportFiles {
			rf, err := session.ReadReportFileFromDisk(p)
			if err != nil {
				return Finished{}, InvalidResult{Reason: "report file " + filepath.Base(p) + ": " + err.Error()}
			}
			attached = append(attached, rf)
		}
		checked, err := session.ValidateReportFiles(attached, true)
		if err != nil {
			return Finished{}, InvalidResult{Reason: "report_files invalid: " + err.Error()}
		}
		raw, err := json.Marshal(checked)
		if err != nil {
			return Finished{}, InvalidResult{Reason: "report_files could not be encoded"}
		}
		var asAny []any
		if err := json.Unmarshal(raw, &asAny); err != nil {
			return Finished{}, InvalidResult{Reason: "report_files could not be encoded"}
		}
		result["report_files"] = asAny
		if local == "" {
			resultBody, err = json.Marshal(result)
			if err != nil {
				return Finished{}, InvalidResult{Reason: "the result could not be encoded"}
			}
		}
	}
	if out.Already {
		if result["task_secret"] != local {
			return Finished{}, ErrResultDiffers
		}
	} else if local != "" {
		if _, present := result["task_secret"]; present {
			return Finished{}, InvalidResult{Reason: "omit task_secret from result.json.tmp; the CLI signs it"}
		}
		if _, present := result["report_round"]; present {
			return Finished{}, InvalidResult{Reason: "omit report_round from the draft; the CLI sets it"}
		}
		if _, present := result["close_input_revision"]; present {
			return Finished{}, InvalidResult{Reason: "omit close_input_revision from the draft; the CLI sets it"}
		}
		result["task_secret"] = local
		if inputRevision != nil {
			result["close_input_revision"] = *inputRevision
		}
		if round != 0 {
			result["report_round"] = float64(round)
		}
		resultBody, err = json.Marshal(result)
		if err != nil {
			return Finished{}, InvalidResult{Reason: "the signed result could not be encoded"}
		}
		if int64(len(resultBody)) > resultLimit {
			return Finished{}, InvalidResult{Reason: unreadable("signed result.json", ErrTooLarge)}
		}
	}
	if reason := ValidateResult(task, result); reason != "" {
		return Finished{}, InvalidResult{Reason: reason}
	}
	// And it must be what the broker reads, read by the broker's own decoder
	// (ReadResult). The old validator's rules are JavaScript's: `2.0` is an
	// integer there and `"seconds": 2.0` passed, and the broker — which reads
	// seconds as an int — then called the published file unreadable and never
	// settled the task. A check that reads something other than what runs is
	// not a check of it (design-guidelines DG-6).
	var decoded Result
	if err := json.Unmarshal(resultBody, &decoded); err != nil {
		return Finished{}, InvalidResult{Reason: draft + " is not what the broker reads: " + err.Error()}
	}
	if decoded.ReportRound != round {
		return Finished{}, ErrResultDiffers
	}
	if len(decoded.InvestigationReport) != 0 {
		if _, err := schedulewebhook.ParseInvestigationReport(decoded.InvestigationReport); err != nil {
			return Finished{}, InvalidResult{Reason: "investigation_report is not a bounded typed report"}
		}
	}
	out.Secret, _ = result["task_secret"].(string)

	if out.Already {
		return out, nil
	}
	if local != "" {
		return publishSignedResult(dir, out, resultBody)
	}
	return publishLegacyResult(dir, out, resultBody)
}

func publishLegacyResult(dir string, out Finished, resultBody []byte) (Finished, error) {
	if err := writeReady(dir, out.TaskID, resultBody); err != nil {
		return Finished{}, fmt.Errorf("could not write result.json.ready: %w", err)
	}
	// The validated bytes, not the tmp file: what is published is what was
	// checked, whatever happens to the tmp file after it was read.
	staged := filepath.Join(dir, fmt.Sprintf("result.json.finishing-%d", os.Getpid()))
	if err := writeExclusive(staged, resultBody); err != nil {
		return Finished{}, fmt.Errorf("could not stage result.json: %w", err)
	}
	defer os.Remove(staged)
	if err := os.Link(staged, out.Path); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return Finished{}, fmt.Errorf("could not publish result.json: %w", err)
		}
		there, readErr := os.ReadFile(out.Path)
		// The marker binds bytes that will now never be published, and a
		// marker is only ever a promise of a publication.
		_ = os.Remove(filepath.Join(dir, "result.json.ready"))
		if readErr != nil || !bytes.Equal(there, resultBody) {
			return Finished{}, fmt.Errorf("%w; this task has already reported, and result.json.tmp is left "+
				"where it is", ErrResultDiffers)
		}
		out.Already = true
	}
	_ = os.Remove(filepath.Join(dir, "result.json.tmp"))
	_ = os.Remove(filepath.Join(dir, "result.json.ready"))
	return out, nil
}

// A protected, staged result is linked directly to its final name. Until
// that succeeds the unsigned draft remains available for a fresh attempt.
func publishSignedResult(dir string, out Finished, body []byte) (Finished, error) {
	name := filepath.Base(out.Path)
	staged, err := stageProtected(dir, name, body)
	if err != nil {
		return Finished{}, fmt.Errorf("could not stage %s: %w", name, err)
	}
	defer os.Remove(staged)
	if err := os.Link(staged, out.Path); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return Finished{}, fmt.Errorf("could not publish %s: %w", name, err)
		}
		there, err := readBounded(out.Path, resultLimit)
		if err != nil || !bytes.Equal(there, body) {
			return Finished{}, ErrResultDiffers
		}
		out.Already = true
	}
	if err := syncDir(dir); err != nil {
		return Finished{}, fmt.Errorf("could not sync %s: %w", name, err)
	}
	_ = os.Remove(out.Path + ".tmp")
	return out, nil
}

// WriteReceipt publishes an offline acceptance or progress receipt privately.
func WriteReceipt(dir string, receipt Progress) error {
	name := "accepted.json"
	if receipt.Note != "" {
		name = "progress.json"
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	staged, err := stageProtected(dir, name, append(body, '\n'))
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	return os.Rename(staged, filepath.Join(dir, name))
}

func stageProtected(dir, name string, body []byte) (string, error) {
	temp := "." + name + "-" + rand.Text()
	path := filepath.Join(dir, temp)
	f, err := openProtectedTaskFile(dir, temp, true)
	if err != nil {
		return "", err
	}
	_, err = f.Write(body)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(path)
		return "", errors.Join(err, closeErr)
	}
	return path, nil
}

// writeReady is the marker, written whole under a name of its own and renamed
// into place, as the old validator wrote it.
func writeReady(dir, id string, body []byte) error {
	sum := sha256.Sum256(body)
	marker, err := json.Marshal(ready{Protocol: 1, TaskID: id, Ready: true, SHA256: hex.EncodeToString(sum[:])})
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "result.json.ready")
	tmp := fmt.Sprintf("%s.writing-%d", path, os.Getpid())
	if err := writeExclusive(tmp, append(marker, '\n')); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// writeExclusive creates path, 0600, refusing one that exists.
func writeExclusive(path string, body []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(body); err != nil {
		f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func unreadable(label string, err error) string {
	if errors.Is(err, ErrTooLarge) {
		return fmt.Sprintf("%s is larger than the broker reads (%d bytes)", label, resultLimit)
	}
	return label + " is not readable JSON"
}

// jsonObject is readJSON: one JSON object, numbers kept as written so that an
// integer is told from a fraction the way the old validator told them.
func jsonObject(body []byte, label string) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var value any
	// Anything after the value but whitespace is JSON.parse's refusal too.
	if err := dec.Decode(&value); err != nil || len(bytes.TrimSpace(body[dec.InputOffset():])) != 0 {
		return nil, InvalidResult{Reason: label + " is not readable JSON"}
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, InvalidResult{Reason: label + " must contain one JSON object"}
	}
	return obj, nil
}

// ValidateResult is the preflight: the empty string when result may be
// published for task, else the reason it may not, in the old validator's
// words (orchestrator/result-preflight.js until D16 retired it).
func ValidateResult(task, result map[string]any) string {
	if !isOne(task["clawdline_protocol"]) || !isTaskID(task["task_id"]) {
		return "task.json has no valid protocol identity"
	}
	var reasons []string
	if value, present := result["close"]; present {
		raw, err := json.Marshal(value)
		if err != nil {
			return "invalid close decision"
		}
		if _, err := session.ParseReportClose(raw); err != nil {
			reasons = append(reasons, "close must have decision ready, or keep with a reason of 1–500 characters and optional until landing")
		}
	}
	if value, present := result["investigation_report"]; present {
		raw, err := json.Marshal(value)
		report, parseErr := schedulewebhook.ParseInvestigationReport(raw)
		if err != nil || parseErr != nil {
			reasons = append(reasons, "investigation_report must use the bounded health investigation report schema")
		}
		binding, _ := task["investigation"].(map[string]any)
		if report != nil && (binding == nil || binding["investigation_id"] != report.InvestigationID) {
			reasons = append(reasons, "investigation_report must match this task's investigation")
		}

		if task["kind"] != schedulewebhook.InvestigationKind {
			reasons = append(reasons, "investigation_report requires an investigation task")
		}
	}

	if !isOne(result["clawdline_protocol"]) {
		reasons = append(reasons, "clawdline_protocol must be 1")
	}
	if !isTaskID(result["task_id"]) || result["task_id"] != task["task_id"] {
		reasons = append(reasons, "task_id must be a lowercase UUID matching task.json")
	}
	if s, ok := result["task_secret"].(string); !ok || !taskSecretPattern.MatchString(s) {
		reasons = append(reasons, "task_secret must be 64 lowercase hexadecimal characters")
	}
	if s := result["status"]; s != "success" && s != "failure" {
		reasons = append(reasons, "status must be success or failure")
	}
	if task["kind"] == "verification_gate" {
		reasons = append(reasons, "a verification_gate must use clawdline task gate-result; ordinary result.json cannot finish it")
	}
	if _, present := result["gate_verdict"]; present {
		reasons = append(reasons, "gate_verdict is broker-authored and is not valid in an ordinary result.json")
	}
	if row, present := result["verification"]; present {
		reasons = append(reasons, verificationReasons(row)...)
	}
	if rows, present := result["leftovers"]; present {
		if reason := validateLeftovers(rows); reason != "" {
			reasons = append(reasons, reason)
		}
	}
	if value, present := result["carries"]; present {
		if reason := validateCarries(value, result["task_id"]); reason != "" {
			reasons = append(reasons, reason)
		}
	}
	if value, present := result["report_files"]; present {
		raw, err := json.Marshal(value)
		var files []session.ReportFile
		if err != nil || json.Unmarshal(raw, &files) != nil {
			reasons = append(reasons, "report_files must be a list of bounded UTF-8 text report objects")
		} else if _, err := session.ValidateReportFiles(files, true); err != nil {
			reasons = append(reasons, "report_files invalid: "+err.Error())
		}
	}
	review, hasReview := result["review"]
	if requiresReview(task) && result["status"] == "success" && !hasReview {
		reasons = append(reasons, "a successful review task requires a closed review receipt")
	}
	if hasReview {
		if reason := validateReview(review); reason != "" {
			reasons = append(reasons, reason)
		}
	}
	return strings.Join(reasons, "\n")
}

var (
	taskIDPattern     = regexp.MustCompile(`^[a-f0-9-]+$`)
	taskSecretPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	slugPattern       = regexp.MustCompile(`^[a-z0-9._-]+$`)
)

// requiresReview is a review node of a graph, or — with no graph — a task
// whose kind has the word "review" in it.
func requiresReview(task map[string]any) bool {
	if graph, ok := task["graph"].(map[string]any); ok {
		if nodes, ok := graph["nodes"].([]any); ok {
			current, hasCurrent := graph["current_node"]
			for _, n := range nodes {
				node, ok := n.(map[string]any)
				if !ok {
					continue
				}
				id, hasID := node["id"]
				// `node.id === graph.current_node`, where two absent values
				// are equal too.
				if hasID == hasCurrent && (!hasID || reflect.DeepEqual(id, current)) {
					return node["kind"] == "review"
				}
			}
		}
	}
	kind, _ := task["kind"].(string)
	for _, word := range strings.FieldsFunc(strings.ToLower(kind), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) {
		if word == "review" {
			return true
		}
	}
	return false
}

// validateLeftovers is the child's own account of what it did not do: absent,
// or a bounded list of rows whose keys are exactly the three the protocol
// names (work.Leftover).
//
// It is checked here, and refused here, for the reason `verification` is: an
// optional field that is present and wrong is not a smaller delivery, it is a
// delivery whose extra sentence nobody can read. The tmp file is left where it
// is and the child corrects it. A child that writes no leftovers at all passes
// this without ever meeting it.
// validateCarries admits a list of distinct task ids other than this one.
func validateCarries(value any, self any) string {
	rows, ok := value.([]any)
	if !ok || len(rows) > work.CarriesLimit {
		return fmt.Sprintf("carries must be a list of at most %d task ids", work.CarriesLimit)
	}
	seen := map[any]bool{}
	for _, row := range rows {
		if s, ok := row.(string); !ok || len(s) != 36 || !isTaskID(row) || row == self || seen[row] {
			return "carries must list distinct lowercase task UUIDs other than this task"
		}
		seen[row] = true
	}
	return ""
}

func validateLeftovers(value any) string {
	rows, ok := value.([]any)
	if !ok || len(rows) > work.LeftoversLimit {
		return fmt.Sprintf("leftovers must be a list of at most %d entries", work.LeftoversLimit)
	}
	titles := map[string]bool{}
	for _, r := range rows {
		row, ok := r.(map[string]any)
		if !ok || !onlyKeys(row, "title", "why", "suggested_acceptance") {
			return "each leftover must use only the title/why/suggested_acceptance schema"
		}
		title, _ := row["title"].(string)
		if !nonEmpty(row["title"], work.LeftoverTitleLimit) {
			return fmt.Sprintf("each leftover needs a title of 1 to %d characters", work.LeftoverTitleLimit)
		}
		if reason := work.OutcomeTitleRefusal(title); reason != "" {
			return "each leftover title must say what completion changes: " + reason
		}
		if !absentOrBounded(row["why"], work.LeftoverWhyLimit) ||
			!absentOrBounded(row["suggested_acceptance"], work.LeftoverAcceptanceLimit) {
			return fmt.Sprintf("a leftover's why and suggested_acceptance are strings of at most %d characters",
				work.LeftoverWhyLimit)
		}
		key := strings.Join(strings.Fields(title), " ")
		if titles[key] {
			return "two leftovers of one result may not have the same title"
		}
		titles[key] = true
	}
	return ""
}

// onlyKeys is exactKeys for a shape with optional members: every key present
// is one of keys, and nothing else is.
func onlyKeys(obj map[string]any, keys ...string) bool {
	known := map[string]bool{}
	for _, k := range keys {
		known[k] = true
	}
	for k := range obj {
		if !known[k] {
			return false
		}
	}
	return true
}

// VerificationScopeLimit is the longest `verification.scope` a result may
// carry, in UTF-16 units — the old validator's limit, kept.
const VerificationScopeLimit = 300

// verificationReasons names each independent field that is wrong and, for the
// scope, how long it was. The single sentence it replaced listed every rule at once
// and called a 410-character scope "non-empty"; four of eight children
// sampled on 2026-09-25 were refused by it on their first finish, and three of
// them went reading this file or the binary to learn that the real rule was a
// length.
func verificationReasons(row any) []string {
	v, ok := row.(map[string]any)
	if !ok {
		return []string{"verification must be an object with runs, seconds, last and scope"}
	}
	var reasons []string
	if !nonNegativeInteger(v["runs"]) {
		reasons = append(reasons, "verification.runs must be a non-negative integer")
	}
	if !nonNegativeInteger(v["seconds"]) {
		reasons = append(reasons, "verification.seconds must be a non-negative integer")
	}
	if !oneOf(v["last"], "pass", "fail", "skipped") {
		reasons = append(reasons, `verification.last must be "pass", "fail" or "skipped"`)
	}
	s, ok := v["scope"].(string)
	if !ok || strings.TrimSpace(s) == "" {
		reasons = append(reasons, "verification.scope must be a non-empty string")
	} else if n := jsLength(s); n > VerificationScopeLimit {
		reasons = append(reasons, fmt.Sprintf("verification.scope is %d characters; at most %d are allowed — shorten it", n, VerificationScopeLimit))
	}
	return reasons
}

// absentOrBounded is an optional string field: missing, or a string no longer
// than max. An empty one is allowed — a child that has no why says so by
// leaving it empty, and that is not a malformed delivery.
func absentOrBounded(v any, max int) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && jsLength(s) <= max
}

// validateReview is the closed review receipt: a verdict, and exactly the three
// axes, each passing with no findings or carrying at least one. A finding's
// severity is blocking or non_blocking; important and minor, from the older
// template, are still accepted and count as non-blocking. safe_to_land means
// no findings at all, proceed_with_findings means findings of which none is
// blocking, and changes_required stays legal whenever there are findings.
func validateReview(value any) string {
	review, ok := value.(map[string]any)
	if !ok || !exactKeys(review, "verdict", "axes") || !oneOf(review["verdict"], "safe_to_land", "proceed_with_findings", "changes_required") {
		return "review must contain only a valid verdict and exactly three axes"
	}
	axes, ok := review["axes"].([]any)
	if !ok || len(axes) != 3 {
		return "review must contain only a valid verdict and exactly three axes"
	}
	wanted := map[string]bool{"specification": true, "repository_invariants": true, "runtime_failure_behavior": true}
	seen := map[string]bool{}
	findings, blocking := 0, 0
	for _, a := range axes {
		axis, ok := a.(map[string]any)
		name, _ := axis["axis"].(string)
		list, listOK := axis["findings"].([]any)
		if !ok || !exactKeys(axis, "axis", "status", "findings") || !wanted[name] || seen[name] ||
			!oneOf(axis["status"], "pass", "findings") || !listOK || len(list) > 32 {
			return "review axes must be unique, closed, named axes with valid status and findings"
		}
		seen[name] = true
		ids := map[string]bool{}
		for _, f := range list {
			finding, ok := f.(map[string]any)
			id, _ := finding["id"].(string)
			evidence, evidenceOK := finding["evidence"].([]any)
			if !ok || !exactKeys(finding, "id", "severity", "summary", "evidence") || !isSlug(finding["id"]) || ids[id] ||
				!oneOf(finding["severity"], "blocking", "non_blocking", "important", "minor") || !nonEmpty(finding["summary"], 500) ||
				!evidenceOK || len(evidence) < 1 || len(evidence) > 8 || !allNonEmpty(evidence, 500) {
				return "each review finding must use the exact id/severity/summary/evidence schema"
			}
			ids[id] = true
			findings++
			if finding["severity"] == "blocking" {
				blocking++
			}
		}
		if (axis["status"] == "pass") != (len(list) == 0) {
			return "a passing axis has no findings and a findings axis has at least one"
		}
	}
	if len(seen) != len(wanted) {
		return "review must contain each required axis once"
	}
	if (review["verdict"] == "safe_to_land") != (findings == 0) {
		return "review verdict must agree with its findings"
	}
	if review["verdict"] == "proceed_with_findings" && blocking > 0 {
		return "proceed_with_findings is for findings none of which is blocking; use changes_required"
	}
	return ""
}

// isOne is `=== 1`: the number one, however it was written.
func isOne(v any) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	f, err := strconv.ParseFloat(string(n), 64)
	return err == nil && f == 1
}

func isTaskID(v any) bool {
	s, ok := v.(string)
	return ok && len(s) == 36 && taskIDPattern.MatchString(s)
}

// nonNegativeInteger is Number.isInteger(v) && v >= 0.
func nonNegativeInteger(v any) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	f, err := strconv.ParseFloat(string(n), 64)
	return err == nil && !math.IsInf(f, 0) && f == math.Trunc(f) && f >= 0
}

func oneOf(v any, choices ...string) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	for _, c := range choices {
		if s == c {
			return true
		}
	}
	return false
}

// jsLength is a string's length as JavaScript counts it, in UTF-16 units: the
// limits below are the old validator's, and they were counted that way.
func jsLength(s string) int { return len(utf16.Encode([]rune(s))) }

func nonEmpty(v any, max int) bool {
	s, ok := v.(string)
	return ok && strings.TrimSpace(s) != "" && jsLength(s) <= max
}

func allNonEmpty(list []any, max int) bool {
	for _, item := range list {
		if !nonEmpty(item, max) {
			return false
		}
	}
	return true
}

func isSlug(v any) bool {
	s, ok := v.(string)
	return ok && jsLength(s) > 0 && jsLength(s) <= 64 && !strings.HasPrefix(s, "-") &&
		slugPattern.MatchString(strings.ToLower(s))
}

func exactKeys(obj map[string]any, keys ...string) bool {
	if len(obj) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := obj[k]; !ok {
			return false
		}
	}
	return true
}
