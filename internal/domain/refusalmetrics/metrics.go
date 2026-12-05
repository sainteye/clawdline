// Package refusalmetrics keeps bounded owner-local aggregates and recent rows
// of permission denials and error codes on the machine that observed them.
// Nothing here is uploaded to Cloud; inputs are sanitized route shapes,
// machine-readable codes, and fixed rule/field tags — never request bodies,
// credentials, user messages, or file paths.
package refusalmetrics

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	MaxQueue            = 1024
	MaxFieldBytes       = 128
	MaxTargetBytes      = 256
	MaxHours            = 721 // 30 full days plus current partial hour
	MaxRetentionSeconds = MaxHours * 60 * 60
	MaxBucketRows       = 50000
	MaxRecentRows       = 2000
	MaxQueryRows        = 200
	MaxReaders          = 2
	MaxQueryBytes       = 2 << 20
	MaxQuerySeconds     = 2
	MaxStoreBytes       = 32 << 20

	flushInterval  = 2 * time.Second
	flushBatchSize = 64
	topLimit       = 50
)

const (
	SourceHTTP    = "http"
	SourceBotTool = "bot_tool"
	SourceCloud   = "cloud"

	KindPermissionDenied = "permission_denied"
	KindError            = "error"
)

var (
	ErrUnavailable = errors.New("refusal_stats_unavailable")
	ErrBusy        = errors.New("refusal_stats_busy")
	ErrQuery       = errors.New("refusal_stats_bad_query")
)

// HardLimits names the capacity rows. A caller may lower any bound.
func HardLimits() map[string]int64 {
	return map[string]int64{
		"queue":         MaxQueue,
		"field_bytes":   MaxFieldBytes,
		"target_bytes":  MaxTargetBytes,
		"hours":         MaxHours,
		"retention":     MaxRetentionSeconds,
		"bucket_rows":   MaxBucketRows,
		"recent_rows":   MaxRecentRows,
		"query_rows":    MaxQueryRows,
		"readers":       MaxReaders,
		"query_bytes":   MaxQueryBytes,
		"query_seconds": MaxQuerySeconds,
		"store":         MaxStoreBytes,
	}
}

// Event is one observed refusal or error occurrence.
type Event struct {
	At      time.Time
	Source  string // http | bot_tool | cloud
	Kind    string // permission_denied | error (auto-classified when empty)
	Status  int
	Code    string
	Target  string // sanitized route shape, bot tool name, or cloud operation
	Caller  string // local | orchestrator | device | device_readonly | cloud | task | bot | anonymous
	Rule    string // fixed rule tag, detail_key, or failure field
	Subject string // optional safe short label (e.g., bot_id for bot_tool)
}

// Filter narrows a Query reading.
type Filter struct {
	Hours       int    // 1, 6, 24, 168, 720 (default 24)
	Source      string // "", "http", "bot_tool", "cloud"
	Kind        string // "", "permission_denied", "error"
	RecentLimit int    // 1..MaxQueryRows (default 50)
}

// Totals summarizes occurrences inside the queried window.
type Totals struct {
	Total            int64            `json:"total"`
	PermissionDenied int64            `json:"permission_denied"`
	Error            int64            `json:"error"`
	BySource         map[string]int64 `json:"by_source"`
}

// GroupRow is one aggregated bucket across the queried window.
type GroupRow struct {
	Source   string `json:"source"`
	Kind     string `json:"kind"`
	Status   int    `json:"status"`
	Code     string `json:"code"`
	Target   string `json:"target"`
	Caller   string `json:"caller"`
	Rule     string `json:"rule"`
	Count    int64  `json:"count"`
	LastAtMS int64  `json:"last_at_ms"`
}

// CodeRow aggregates occurrences by error/refusal code and kind.
type CodeRow struct {
	Code     string `json:"code"`
	Kind     string `json:"kind"`
	Source   string `json:"source"`
	Count    int64  `json:"count"`
	LastAtMS int64  `json:"last_at_ms"`
}

// TimelinePoint is one hourly point in the queried window.
type TimelinePoint struct {
	HourMS           int64 `json:"hour_ms"`
	PermissionDenied int64 `json:"permission_denied"`
	Error            int64 `json:"error"`
}

// RecentRow is one individual recent occurrence.
type RecentRow struct {
	AtMS    int64  `json:"at_ms"`
	Source  string `json:"source"`
	Kind    string `json:"kind"`
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Target  string `json:"target"`
	Caller  string `json:"caller"`
	Rule    string `json:"rule"`
	Subject string `json:"subject,omitempty"`
}

// Summary is the JSON wire shape answered by GET /v1/refusal-stats.
type Summary struct {
	Schema         int             `json:"schema"`
	GeneratedAtMS  int64           `json:"generated_at_ms"`
	FromMS         int64           `json:"from_ms"`
	UntilMS        int64           `json:"until_ms"`
	Hours          int             `json:"hours"`
	Build          string          `json:"build"`
	RetentionHours int             `json:"retention_hours"`
	Dropped        uint64          `json:"dropped"`
	StorageState   string          `json:"storage_state"`
	StoreFailures  uint64          `json:"store_failures"`
	Totals         Totals          `json:"totals"`
	TopPermissions []GroupRow      `json:"top_permissions"`
	TopErrors      []GroupRow      `json:"top_errors"`
	TopCodes       []CodeRow       `json:"top_codes"`
	Timeline       []TimelinePoint `json:"timeline"`
	Recent         []RecentRow     `json:"recent"`
}

var permissionCodes = map[string]bool{
	"forbidden":                        true,
	"unauthorized":                     true,
	"wrong_code":                       true,
	"expired":                          true,
	"api_performance_owner_local":      true,
	"refusal_stats_owner_local":        true,
	"browser_resume_person_only":       true,
	"browser_auto_disabled":            true,
	"browser_stopped":                  true,
	"ops_resolve_agent_only":           true,
	"session_unresolved":               true,
	"pa_scope_denied":                  true,
	"pa_read_only":                     true,
	"pa_revoked":                       true,
	"pa_unpaired":                      true,
	"pa_disabled":                      true,
	"pa_resume_forbidden_after_forget": true,
	"webhook_unauthorized":             true,
	"webhook_disabled":                 true,
	"read_only_channel":                true,
	"cloud_commands_disabled":          true,
	"invited_browser_machine_word":     true,
	"read_transcript_required":         true,
}

// ClassifyKind decides whether an observation is a permission denial or a
// general error based on HTTP status and machine-readable code.
func ClassifyKind(source string, status int, code string) string {
	if status == 401 || status == 403 {
		return KindPermissionDenied
	}
	if permissionCodes[strings.TrimSpace(code)] {
		return KindPermissionDenied
	}
	return KindError
}

// ValidHours reports whether hours is an allowed query window.
func ValidHours(hours int) bool {
	switch hours {
	case 1, 6, 24, 168, 720:
		return true
	}
	return false
}

// Options configures a Runtime.
type Options struct {
	Dir       string
	Build     string
	Now       func() time.Time
	Limit     func(string) int64
	OpenStore StoreOpener
}

type queryReq struct {
	ctx    context.Context
	filter Filter
	answer chan queryResp
}

type queryResp struct {
	summary Summary
	err     error
}

// Runtime owns the SQLite connection on one worker goroutine. Callers record
// events non-blockingly through a bounded channel.
type Runtime struct {
	events        chan Event
	queries       chan queryReq
	readers       chan struct{}
	stop          chan struct{}
	done          chan struct{}
	closing       atomic.Bool
	admission     sync.RWMutex
	dropped       atomic.Uint64
	queueUsed     atomic.Int64
	bucketRows    atomic.Int64
	recentRows    atomic.Int64
	storeBytes    atomic.Int64
	storeFailures atomic.Uint64
	storeState    atomic.Pointer[string]
	build         string
	now           func() time.Time
	limits        map[string]int64
	openStore     StoreOpener
}

func New(o Options) *Runtime {
	limits := HardLimits()
	for name, bound := range limits {
		if o.Limit != nil {
			if n := o.Limit(name); n > 0 && n < bound {
				limits[name] = n
			}
		}
	}
	nowFn := o.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	build := clipUTF8(o.Build, int(limits["field_bytes"]))
	queue := int(limits["queue"])
	readers := int(limits["readers"])
	r := &Runtime{
		events:    make(chan Event, queue),
		queries:   make(chan queryReq, 1),
		readers:   make(chan struct{}, readers),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
		build:     build,
		now:       nowFn,
		limits:    limits,
		openStore: o.OpenStore,
	}
	r.setStoreState("opening")
	go r.run(o.Dir)
	return r
}

func (r *Runtime) setStoreState(s string) { r.storeState.Store(&s) }

func (r *Runtime) storeStateText() string {
	if p := r.storeState.Load(); p != nil {
		return *p
	}
	return "unknown"
}

func (r *Runtime) Limit(name string) int64 { return r.limits[name] }

func (r *Runtime) Done() <-chan struct{} { return r.done }

// Record enqueues one sanitized observation without ever blocking the caller.
func (r *Runtime) Record(e Event) {
	if r == nil {
		return
	}
	e = r.normalize(e)
	if !r.admission.TryRLock() {
		r.dropped.Add(1)
		return
	}
	defer r.admission.RUnlock()
	if r.closing.Load() {
		r.dropped.Add(1)
		return
	}
	select {
	case r.events <- e:
		r.queueUsed.Store(int64(len(r.events)))
	default:
		r.dropped.Add(1)
	}
}

func (r *Runtime) normalize(e Event) Event {
	if e.At.IsZero() {
		e.At = r.now()
	}
	switch e.Source {
	case SourceHTTP, SourceBotTool, SourceCloud:
	default:
		e.Source = SourceHTTP
	}
	fieldCap := int(r.limits["field_bytes"])
	targetCap := int(r.limits["target_bytes"])
	e.Code = clipUTF8(strings.TrimSpace(e.Code), fieldCap)
	if e.Code == "" {
		if e.Status > 0 {
			e.Code = "http_" + itoa(e.Status)
		} else {
			e.Code = "unknown"
		}
	}
	if e.Kind != KindPermissionDenied && e.Kind != KindError {
		e.Kind = ClassifyKind(e.Source, e.Status, e.Code)
	}
	e.Target = clipUTF8(strings.TrimSpace(e.Target), targetCap)
	if e.Target == "" {
		e.Target = "(unknown)"
	}
	e.Caller = clipUTF8(strings.TrimSpace(e.Caller), fieldCap)
	if e.Caller == "" {
		e.Caller = "anonymous"
	}
	e.Rule = clipUTF8(strings.TrimSpace(e.Rule), fieldCap)
	e.Subject = clipUTF8(strings.TrimSpace(e.Subject), fieldCap)
	return e
}

// Query flushes pending queued events and reads a bounded Summary.
func (r *Runtime) Query(ctx context.Context, f Filter) (Summary, error) {
	if r == nil {
		return Summary{}, ErrUnavailable
	}
	if f.Hours == 0 {
		f.Hours = 24
	}
	if !ValidHours(f.Hours) {
		return Summary{}, ErrQuery
	}
	if f.Source != "" && f.Source != SourceHTTP && f.Source != SourceBotTool && f.Source != SourceCloud {
		return Summary{}, ErrQuery
	}
	if f.Kind != "" && f.Kind != KindPermissionDenied && f.Kind != KindError {
		return Summary{}, ErrQuery
	}
	maxRows := int(r.limits["query_rows"])
	if f.RecentLimit == 0 {
		f.RecentLimit = 50
	}
	if f.RecentLimit < 1 || f.RecentLimit > maxRows {
		return Summary{}, ErrQuery
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.limits["query_seconds"])*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	select {
	case r.readers <- struct{}{}:
		defer func() { <-r.readers }()
	default:
		return Summary{}, ErrBusy
	}
	select {
	case <-r.stop:
		return Summary{}, ErrUnavailable
	default:
	}
	req := queryReq{ctx: ctx, filter: f, answer: make(chan queryResp, 1)}
	select {
	case r.queries <- req:
	default:
		return Summary{}, ErrBusy
	}
	select {
	case res := <-req.answer:
		return res.summary, res.err
	case <-ctx.Done():
		return Summary{}, ctx.Err()
	case <-r.done:
		return Summary{}, ErrUnavailable
	}
}

// Usage reports live consumption for the capacity register.
func (r *Runtime) Usage(name string) (int64, bool) {
	if r == nil {
		return 0, false
	}
	switch name {
	case "queue":
		return r.queueUsed.Load(), true
	case "bucket_rows":
		return r.bucketRows.Load(), r.storeStateText() == "ok"
	case "recent_rows":
		return r.recentRows.Load(), r.storeStateText() == "ok"
	case "store":
		return r.storeBytes.Load(), r.storeStateText() == "ok"
	case "readers":
		return int64(len(r.readers)), true
	case "field_bytes", "target_bytes", "hours", "retention", "query_rows", "query_bytes", "query_seconds":
		return 0, true
	default:
		return 0, false
	}
}

// Close flushes pending events and closes the SQLite handle within ctx.
func (r *Runtime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if r.closing.CompareAndSwap(false, true) {
		close(r.stop)
	}
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runtime) run(dir string) {
	defer close(r.done)
	var st Store
	if dir != "" && r.openStore != nil {
		opened, err := r.openStore(dir, cloneLimits(r.limits))
		if err != nil {
			r.storeFailures.Add(1)
			r.setStoreState("unavailable")
		} else {
			st = opened
			r.setStoreState("ok")
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(r.limits["query_seconds"])*time.Second)
			if counts, err := st.Counts(ctx); err == nil {
				r.applyCounts(counts)
			}
			cancel()
		}
	} else {
		r.setStoreState("unavailable")
	}
	defer func() {
		if st != nil {
			_ = st.Close()
		}
	}()

	pending := make([]Event, 0, flushBatchSize)
	flush := func() {
		if len(pending) == 0 {
			return
		}
		if st != nil {
			nowMS := r.now().UnixMilli()
			for _, e := range pending {
				if atMS := e.At.UnixMilli(); atMS > nowMS {
					nowMS = atMS
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(r.limits["query_seconds"])*time.Second)
			counts, err := st.Flush(ctx, pending, nowMS)
			cancel()
			if err != nil {
				r.storeFailures.Add(1)
				r.setStoreState("degraded")
			} else {
				r.setStoreState("ok")
				r.applyCounts(counts)
			}
		}
		pending = pending[:0]
	}

	drainEvents := func() {
		for {
			select {
			case e := <-r.events:
				pending = append(pending, e)
				if len(pending) >= flushBatchSize {
					flush()
				}
			default:
				r.queueUsed.Store(int64(len(r.events)))
				return
			}
		}
	}

	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	for {
		select {
		case e := <-r.events:
			pending = append(pending, e)
			r.queueUsed.Store(int64(len(r.events)))
			if len(pending) >= flushBatchSize {
				flush()
			}
		case <-ticker.C:
			drainEvents()
			flush()
		case q := <-r.queries:
			drainEvents()
			flush()
			if st == nil {
				q.answer <- queryResp{err: ErrUnavailable}
				continue
			}
			summary, err := r.executeQuery(q.ctx, st, q.filter)
			q.answer <- queryResp{summary: summary, err: err}
		case <-r.stop:
			r.admission.Lock()
			drainEvents()
			r.admission.Unlock()
			flush()
			return
		}
	}
}

func clipUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	b := s[:maxBytes]
	for len(b) > 0 && !utf8.ValidString(b) {
		b = b[:len(b)-1]
	}
	return b
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
