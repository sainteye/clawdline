package computerbridge

import (
	"bufio"
	"bytes"
	"encoding/json"
	"path/filepath"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

const auditFile = "computer-audit.jsonl"

// AuditRow is one recorded action. It never holds typed text, key values,
// set values, secrets or pictures: private input keeps only its length.
type AuditRow struct {
	Time        time.Time            `json:"time"`
	ActorKind   computer.ActorKind   `json:"actor_kind,omitempty"`
	ActorID     string               `json:"actor_id,omitempty"`
	Person      bool                 `json:"person,omitempty"`
	Op          string               `json:"op"`
	App         string               `json:"app,omitempty"`
	TextLength  int                  `json:"text_length,omitempty"`
	Outcome     string               `json:"outcome"`
	RefusalCode computer.RefusalCode `json:"refusal_code,omitempty"`
	LockEpoch   uint64               `json:"lock_epoch,omitempty"`
}

type auditRow = AuditRow

type auditLog struct {
	fsys        FileSystem
	path        string
	now         func() time.Time
	mu          sync.Mutex
	rows        []AuditRow
	fileRows    int
	pruned      int
	writeFailed bool
}

func openAudit(fsys FileSystem, dir string) *auditLog {
	a := &auditLog{fsys: fsys, path: filepath.Join(dir, auditFile), now: time.Now}
	raw, err := fsys.ReadFile(a.path)
	if err != nil {
		return a
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, MaxAuditRowBytes), MaxAuditRowBytes+1)
	for sc.Scan() {
		var r AuditRow
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			a.rows = append(a.rows, r)
			a.fileRows++
		}
	}
	if len(a.rows) > MaxAuditRows {
		a.pruned += len(a.rows) - MaxAuditRows
		a.rows = a.rows[len(a.rows)-MaxAuditRows:]
	}
	return a
}

func (a *auditLog) healthy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.writeFailed
}

func (a *auditLog) stats() (rows, pruned int, failed bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.rows), a.pruned, a.writeFailed
}

func encodeRow(r AuditRow) []byte {
	line, _ := json.Marshal(r)
	for len(line) >= MaxAuditRowBytes && len(r.App) > 0 {
		r.App = r.App[:len(r.App)/2]
		line, _ = json.Marshal(r)
	}
	return append(line, '\n')
}

// append records a row. A failed write marks the audit broken; agent writes
// then refuse computer_audit_unavailable until a write succeeds again.
func (a *auditLog) append(r AuditRow) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.Time.IsZero() {
		r.Time = a.now().UTC()
	}
	a.rows = append(a.rows, r)
	if len(a.rows) > MaxAuditRows {
		a.pruned += len(a.rows) - MaxAuditRows
		a.rows = a.rows[len(a.rows)-MaxAuditRows:]
	}
	var err error
	if a.fileRows+1 > 2*MaxAuditRows {
		var buf bytes.Buffer
		for _, row := range a.rows {
			buf.Write(encodeRow(row))
		}
		if err = a.fsys.WriteFileAtomic(a.path, buf.Bytes()); err == nil {
			a.fileRows = len(a.rows)
		}
	} else if err = a.fsys.AppendFile(a.path, encodeRow(r)); err == nil {
		a.fileRows++
	}
	a.writeFailed = err != nil
	return err
}

// query returns the newest rows first, at most limit, filtered to actor
// when one is given.
func (a *auditLog) query(actor *computer.Actor, limit int) []AuditRow {
	if limit <= 0 || limit > MaxAuditPageRows {
		limit = MaxAuditPageRows
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []AuditRow{}
	for i := len(a.rows) - 1; i >= 0 && len(out) < limit; i-- {
		r := a.rows[i]
		if actor != nil && (r.Person || r.ActorKind != actor.Kind || r.ActorID != actor.ID) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// Audit returns recorded actions: all of them for the person (actor nil),
// only the agent's own for an agent.
func (b *Bridge) Audit(actor *computer.Actor, limit int) []AuditRow {
	return b.audit.query(actor, limit)
}
