package taskdir

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// The broker half of a task directory: the brief on the way in, and the three
// files a child writes on the way out.
//
//	task.json          the brief, written once, 0600
//	CHILD.md           the task and its commands; the shared protocol is
//	                   `clawdline guide child`, 0600
//	credential         the local CLI's protected, per-task credential
//	accepted.json      the child's signed receipt for its briefing, when it
//	                   cannot reach loopback (D10)
//	progress.json      a material boundary change, rewritten in place
//	result.json.ready  the child's validator said the bytes below are valid
//	result.json        the completion signal, and the only one
//	artifacts/         what the child wants kept
//
// `result.json` is the completion signal because it is the one the child
// creates by rename: a half-written file is never mistaken for a finished one.
// The `.ready` marker exists for the other half of that race — a child whose
// shell died between validating and renaming — and it binds the exact bytes it
// validated, so age alone never becomes consent.

// ErrNoResult is the ordinary state of work still being done. It is returned
// rather than a zero value so that "nothing yet" cannot be read as "empty
// result".
var ErrNoResult = errors.New("no result yet")

// ErrTooLarge is a file a child wrote that is larger than the broker reads
// (limits N9). It is refused whole rather than read in part: a result cut at a
// byte count is a different result, and a truncated progress note is a
// different note.
var ErrTooLarge = errors.New("larger than the broker reads")

// The most of each child-written file the broker reads. A result is a
// paragraph, a list of names and at most a review's three axes of 32 findings;
// the rest are one sentence or one hash. Far past what they hold, short of what
// a mistake could make of them.
const (
	resultLimit = 4 << 20
	noteLimit   = 64 << 10
)

// readBounded is a whole file, refused with ErrTooLarge past limit bytes.
func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s: %w (%d bytes)", filepath.Base(path), ErrTooLarge, limit)
	}
	// A UTF-8 byte-order mark is what a default Windows text writer puts in
	// front of a file, and it is not part of the JSON. Left in, it read as
	// "result.json.tmp is not readable JSON" to a child that had written
	// perfectly good JSON, and the refusal never named the three bytes. It is
	// dropped here, at the one place these files are read, so what is parsed
	// and what is copied on to result.json are the same bytes.
	return bytes.TrimPrefix(body, utf8BOM), nil
}

// utf8BOM is EF BB BF: a zero-width no-break space encoded in UTF-8, which
// Windows tools write to mark a file as UTF-8 and JSON has no room for.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// ErrResultExists is an adoption that found result.json already there. The
// file that is there is the child's own, renamed into place, and adoption
// stands aside for it rather than writing over it (D16).
var ErrResultExists = errors.New("result.json already exists")

// ErrCredentialUnavailable covers missing, revoked, mismatched and unsafe credentials.
var ErrCredentialUnavailable = errors.New("task_credential_unavailable")

// ErrCredentialUnreadable is an open or read that failed without saying
// anything about the credential itself — a descriptor limit, a permission
// changed for a moment. It never authenticates; callers ask again later
// instead of refusing the task's receipts for good.
var ErrCredentialUnreadable = errors.New("task_credential_unreadable")

// credentialOpenError separates a credential that is gone or was substituted
// from a read that may succeed next time.
func credentialOpenError(err error) error {
	if errors.Is(err, ErrCredentialUnavailable) || errors.Is(err, fs.ErrNotExist) || substitutedCredential(err) {
		return ErrCredentialUnavailable
	}
	return ErrCredentialUnreadable
}

const credentialName = "credential"

// Brief is what goes into task.json. The field names are the protocol: a child
// reads this file with its own tools, and every assistant on this machine has
// been told these names.
type Brief struct {
	Investigation *schedulewebhook.InvestigationRef `json:"investigation,omitempty"`
	Protocol      int                               `json:"clawdline_protocol"`
	TaskID        string                            `json:"task_id"`
	// CredentialSHA256 identifies local-credential tasks without disclosing the value.
	CredentialSHA256 string   `json:"credential_sha256,omitempty"`
	Kind             string   `json:"kind"`
	Assistant        string   `json:"assistant"`
	PermissionMode   string   `json:"permission_mode"`
	Claims           []string `json:"claims"`
	Isolation        string   `json:"isolation"`
	ProjectDir       string   `json:"project_dir"`
	Title            string   `json:"title"`
	Instructions     string   `json:"instructions"`
	Deliverables     []string `json:"deliverables,omitempty"`
	TimeoutMinutes   int      `json:"timeout_minutes"`
	Persona          string   `json:"persona,omitempty"`
	CreatedAt        string   `json:"created_at"`
	Root             *RootRef `json:"root,omitempty"`
	// WorkID is the work item the dispatch named, kept in the file so a
	// respawn — which copies this file — is the same work (D36).
	WorkID string `json:"work_id,omitempty"`
	// AlsoWorkIDs are the further work items the same dispatch carries, kept
	// for a respawn as WorkID is.
	AlsoWorkIDs []string `json:"also_work_ids,omitempty"`
	// Graph is the task graph this task is a node of, kept in the file for the
	// child's own validator — a review node owes a closed review receipt —
	// and for a respawn, which copies this file.
	Graph json.RawMessage `json:"graph,omitempty"`
	// AutoCompactWindow is the window the dispatch asked the child to be
	// launched with — a number, or null for none — kept for a respawn, which
	// copies this file. Absent when the dispatch left it to the setting.
	AutoCompactWindow json.RawMessage `json:"auto_compact_window,omitempty"`
	// VerificationGate is the broker-internal frozen checker origin. It is
	// raw here so taskdir remains only the file exchange; orchestrator owns
	// its semantic validation.
	VerificationGate json.RawMessage `json:"verification_gate,omitempty"`
}

// RootRef is who the task is working for. `poll_only` is carried even when
// false because a reader that has to infer it cannot tell an attended root from
// one that was never recorded.
type RootRef struct {
	SessionID  string `json:"session_id"`
	Assistant  string `json:"assistant"`
	ProjectDir string `json:"project_dir"`
	Label      string `json:"label"`
	PollOnly   bool   `json:"poll_only"`
}

// Result is what a child writes when it is finished, or has failed for good.
//
// Only `status` and `summary` are required of it. The rest is what the child
// chose to say about itself, and it is kept verbatim in `Extra` rather than
// dropped: a broker that silently discards a field the protocol documents is
// how a protocol stops being one.
type Result struct {
	InvestigationReport json.RawMessage      `json:"investigation_report,omitempty"`
	Protocol            int                  `json:"clawdline_protocol"`
	TaskID              string               `json:"task_id"`
	Secret              string               `json:"task_secret"`
	Status              string               `json:"status"`
	Close               *session.ReportClose `json:"close,omitempty"`
	ReportRound         int                  `json:"report_round,omitempty"`
	CloseInputRevision  *int64               `json:"close_input_revision,omitempty"`
	Summary             string               `json:"summary"`
	Symbols             []string             `json:"symbols,omitempty"`
	Artifacts           []string             `json:"artifacts,omitempty"`
	ReportFiles         []session.ReportFile `json:"report_files,omitempty"`
	Review              json.RawMessage      `json:"review,omitempty"`
	// PairingComparison contains fingerprints observed over the helper's existing remote access.
	PairingComparison json.RawMessage `json:"pairing_comparison,omitempty"`
	Verify            *Verification   `json:"verification,omitempty"`
	// GateVerdict is filled only by the broker after it independently reads a
	// durable verification-gate submission. Ordinary result.json files cannot
	// author it.
	GateVerdict *contract.WorkGateResult `json:"gate_verdict,omitempty"`
	// Leftovers is the child's own account of what it did not do, in the
	// shape a machine reads (work.Leftover). It is optional and always was:
	// a child that writes none has delivered, and the field is absent rather
	// than empty so that "nothing was left over" and "this child never said"
	// stay the same silence they are on the wire.
	Leftovers []work.Leftover `json:"leftovers,omitempty"`
	// Carries names other tasks whose work this delivery brought along, for
	// example by cherry-picking it. When this task's own landing is proved,
	// the broker records each one incorporated if git shows every one of its
	// commits patch-equivalent in the landing commit, and leaves it pending
	// with the reason otherwise.
	Carries    []string `json:"carries,omitempty"`
	FinishedAt string   `json:"finished_at,omitempty"`
}

func (r Result) CloseDecision() session.ReportClose {
	if r.Close == nil {
		return session.EffectiveReportClose(session.ReportClose{})
	}
	return *r.Close
}

func decodeResult(body []byte, out *Result) error {
	type resultFields Result
	wire := struct {
		*resultFields
		Close json.RawMessage `json:"close"`
	}{resultFields: (*resultFields)(out)}
	if err := json.Unmarshal(body, &wire); err != nil {
		return err
	}
	if len(wire.Close) != 0 {
		close, err := session.ParseReportClose(wire.Close)
		if err != nil {
			return err
		}
		out.Close = &close
	}
	return nil
}

// Verification is the child's own account of what it ran.
type Verification struct {
	Runs    int    `json:"runs"`
	Seconds int    `json:"seconds"`
	Last    string `json:"last"`
	Scope   string `json:"scope"`
}

// Progress is one material boundary change. The child replaces the whole file
// each time; the broker keeps the newest few.
type Progress struct {
	Secret string `json:"task_secret"`
	Note   string `json:"note,omitempty"`
}

// ready is the finalization marker the child's validator writes.
type ready struct {
	Protocol int    `json:"clawdline_protocol"`
	TaskID   string `json:"task_id"`
	Ready    bool   `json:"finalization_ready"`
	SHA256   string `json:"result_sha256"`
}

// Write creates the task directory and puts the brief and the child's
// protocol in it.
//
// The directory is 0700 and each file 0600, in that order, so nothing is ever
// briefly world-readable. The credential is created separately before
// the child is launched.
func (r Root) Write(brief Brief, childMD string) (string, error) {
	dir := r.Path(brief.TaskID)
	if err := os.MkdirAll(filepath.Join(dir, "artifacts"), 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	body, err := json.MarshalIndent(brief, "", "  ")
	if err != nil {
		return "", err
	}
	if err := writeOwned(filepath.Join(dir, "task.json"), append(body, '\n')); err != nil {
		return "", err
	}
	if childMD != "" {
		if err := writeOwned(filepath.Join(dir, "CHILD.md"), []byte(childMD)); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// WriteCredential creates the credential exactly once, before the first input.
func (r Root) WriteCredential(id, secret string) error {
	if !isTaskID(id) || !taskSecretPattern.MatchString(secret) {
		return ErrCredentialUnavailable
	}
	f, err := openProtectedTaskFile(r.Path(id), credentialName, true)
	if err != nil {
		return ErrCredentialUnavailable
	}
	_, err = io.WriteString(f, id+"\n"+secret)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return ErrCredentialUnavailable
	}
	if err := syncDir(r.Path(id)); err != nil {
		return ErrCredentialUnavailable
	}
	return nil
}

// ReadCredential verifies the file against the digest from the caller's
// trusted task record (broker) or local manifest (CLI).
func ReadCredential(dir, id, digest string) (string, error) {
	if !isTaskID(id) || filepath.Base(filepath.Clean(dir)) != id || !taskSecretPattern.MatchString(digest) {
		return "", ErrCredentialUnavailable
	}
	f, err := openProtectedTaskFile(dir, credentialName, false)
	if err != nil {
		return "", credentialOpenError(err)
	}
	defer f.Close()
	prefix := id + "\n"
	body, err := io.ReadAll(io.LimitReader(f, int64(len(prefix)+sha256.Size*2+1)))
	if err != nil {
		return "", ErrCredentialUnreadable
	}
	if !bytes.HasPrefix(body, []byte(prefix)) {
		return "", ErrCredentialUnavailable
	}
	secret := body[len(prefix):]
	sum := sha256.Sum256(secret)
	if !taskSecretPattern.Match(secret) || subtle.ConstantTimeCompare([]byte(digest), []byte(hex.EncodeToString(sum[:]))) != 1 {
		return "", ErrCredentialUnavailable
	}
	return string(secret), nil
}

// LoadCredential returns the local identity and credential. An empty secret
// is reserved for a legacy manifest; callers may then use the legacy input.
func LoadCredential(dir string) (id, secret string, err error) {
	body, err := readBounded(filepath.Join(dir, "task.json"), resultLimit)
	if err != nil {
		return "", "", ErrCredentialUnavailable
	}
	return credentialFromBrief(dir, body)
}

func credentialFromBrief(dir string, body []byte) (id, secret string, err error) {
	var brief struct {
		TaskID     string          `json:"task_id"`
		Credential json.RawMessage `json:"credential_sha256"`
	}
	if json.Unmarshal(body, &brief) != nil || brief.TaskID == "" ||
		strings.ContainsAny(brief.TaskID, "/\\ \r\n\t?#%") || brief.TaskID == "." || brief.TaskID == ".." {
		return "", "", ErrCredentialUnavailable
	}
	if len(brief.Credential) == 0 {
		if _, err := os.Lstat(filepath.Join(dir, credentialName)); !os.IsNotExist(err) {
			return "", "", ErrCredentialUnavailable
		}
		return brief.TaskID, "", nil
	}
	var digest string
	if json.Unmarshal(brief.Credential, &digest) != nil {
		return "", "", ErrCredentialUnavailable
	}
	secret, err = ReadCredential(dir, brief.TaskID, digest)
	return brief.TaskID, secret, err
}

// writeOwned writes a file only this user can read, without a window where it
// is readable by anybody else: the mode is passed to the create, not applied
// after it.
func writeOwned(path string, body []byte) error {
	tmp := path + ".writing"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(body); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadResult reads a finished child's own account of itself.
//
// Three answers, not two. A missing file is ErrNoResult — the ordinary state of
// work in progress. A file that will not parse is an error naming that, because
// a child that wrote something unreadable has not delivered and must not be
// recorded as having failed for a reason nobody can read.
func (r Root) ReadResult(id string) (Result, []byte, error) {
	return r.readResult(id, "result.json")
}

func (r Root) ReadReport(id string, round int) (Result, []byte, error) {
	return r.readResult(id, reportFileName(round))
}

func (r Root) readResult(id, name string) (Result, []byte, error) {
	path := filepath.Join(r.Path(id), name)
	body, err := readBounded(path, resultLimit)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{}, nil, ErrNoResult
		}
		return Result{}, nil, err
	}
	var out Result
	if err := decodeResult(body, &out); err != nil {
		return Result{}, body, err
	}
	return out, body, nil
}

// ReadReady answers whether a child validated a result and then stopped before
// renaming it.
//
// The marker is only believed when it names this task and when the bytes still
// on disk hash to what it recorded. Anything else — a stale marker, an edited
// tmp file — is no marker at all: age is not consent, and this is the clause
// that says so.
func (r Root) ReadReady(id string) (Result, []byte, bool) {
	dir := r.Path(id)
	markerBody, err := readBounded(filepath.Join(dir, "result.json.ready"), noteLimit)
	if err != nil {
		return Result{}, nil, false
	}
	var m ready
	if json.Unmarshal(markerBody, &m) != nil || !m.Ready || m.TaskID != id || m.SHA256 == "" {
		return Result{}, nil, false
	}
	body, err := readBounded(filepath.Join(dir, "result.json.tmp"), resultLimit)
	if err != nil {
		return Result{}, nil, false
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != m.SHA256 {
		return Result{}, nil, false
	}
	var out Result
	if decodeResult(body, &out) != nil {
		return Result{}, nil, false
	}
	return out, body, true
}

// AdoptReady publishes a validated result its child never renamed: body is
// the exact bytes the marker bound (ReadReady), and result.json is created
// only if it is absent (docs/design-decisions.md D16).
//
// The first version renamed result.json.tmp over result.json, and a rename
// replaces whatever is there — so a child that renamed its own result between
// the broker's look and the broker's rename had it overwritten by the older
// validated copy. Now the bytes go to a file of the broker's own and are
// linked into place, and a link fails rather than replaces: whichever of the
// two arrives second finds the name taken. The bytes are written apart from
// the child's tmp so that the published file never shares an inode with a
// file the child may still be writing.
//
// There is deliberately no waiting window before adoption. The Swift app's
// thirty seconds and two observations have no written reason and recovered
// nothing in thirty-one days; the marker's SHA-256 already binds the bytes.
func (r Root) AdoptReady(id string, body []byte) error {
	dir := r.Path(id)
	final := filepath.Join(dir, "result.json")
	staged := filepath.Join(dir, "result.json.adopting")
	if err := os.WriteFile(staged, body, 0o600); err != nil {
		return err
	}
	defer os.Remove(staged)
	if err := os.Link(staged, final); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrResultExists
		}
		return err
	}
	_ = os.Remove(filepath.Join(dir, "result.json.tmp"))
	return os.Remove(filepath.Join(dir, "result.json.ready"))
}

// ReadProgress reads the file a child writes when it cannot reach the broker
// over loopback. It carries the task secret, which the caller verifies: this
// reader does not, because a file under a directory the child owns proves only
// that somebody who can write there wrote it.
func (r Root) ReadProgress(id string) (Progress, os.FileInfo, bool) {
	path := filepath.Join(r.Path(id), "progress.json")
	info, err := os.Stat(path)
	if err != nil {
		return Progress{}, nil, false
	}
	body, err := readBounded(path, noteLimit)
	if err != nil {
		return Progress{}, nil, false
	}
	var out Progress
	if json.Unmarshal(body, &out) != nil {
		return Progress{}, nil, false
	}
	return out, info, true
}

// ReadAccepted reads the receipt a child writes when it cannot reach the
// broker over loopback: accepted.json, `{"task_secret": …}`, the shape of
// progress.json. The caller verifies the secret, for the reason ReadProgress
// gives.
func (r Root) ReadAccepted(id string) (Progress, bool) {
	body, err := readBounded(filepath.Join(r.Path(id), "accepted.json"), noteLimit)
	if err != nil {
		return Progress{}, false
	}
	var out Progress
	if json.Unmarshal(body, &out) != nil || out.Secret == "" {
		return Progress{}, false
	}
	return out, true
}

// Artifacts is where a child puts what it wants kept.
func (r Root) Artifacts(id string) string { return filepath.Join(r.Path(id), "artifacts") }

// Modified is when the directory last changed, for a reader deciding whether
// anything has happened.
func (r Root) Modified(id string) (time.Time, bool) {
	info, err := os.Stat(r.Path(id))
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime(), true
}

// WriteInvestigationEvidence publishes the one bounded, read-only attachment
// before dispatch. A crash/retry accepts only identical bytes, never an edit.
func (r Root) WriteInvestigationEvidence(id string, body []byte) (string, error) {
	if len(body) > schedulewebhook.MaxInvestigationBundleBytes {
		return "", schedulewebhook.ErrInvestigationInvalid
	}
	dir := r.Path(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "investigation-evidence.json")
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o222 != 0 || info.Size() != int64(len(body)) {
			return "", schedulewebhook.ErrInvestigationInvalid
		}
		old, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		if !bytes.Equal(old, body) {
			return "", schedulewebhook.ErrInvestigationInvalid
		}
		return path, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".investigation-evidence-")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0o400); err != nil {
		_ = f.Close()
		return "", err
	}
	if _, err = f.Write(body); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err = os.Rename(tmp, path); err != nil {
		return "", err
	}
	if err = syncDir(dir); err != nil {
		return "", err
	}
	return path, nil
}

// MatchesScheduledBrief permits a pre-admission replay only for the identical
// template. The normal task-file bound also applies to an abandoned brief.
func (r Root) MatchesScheduledBrief(id string, brief map[string]any) bool {
	raw, err := readBounded(filepath.Join(r.Path(id), "task.json"), resultLimit)
	if err != nil {
		return false
	}
	var old map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&old) != nil {
		return false
	}
	var tail any
	if decoder.Decode(&tail) != io.EOF {
		return false
	}
	a, err := json.Marshal(old)
	if err != nil {
		return false
	}
	b, err := json.Marshal(brief)
	return err == nil && bytes.Equal(a, b)
}
