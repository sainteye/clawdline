// Package http is an inbound adapter: it decodes requests, authenticates them
// and calls application commands. It owns no domain state, and nothing in
// internal/domain may import it.
package http

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
	"github.com/sainteye/clawdline/internal/transport/cloud"
)

type Server struct {
	ext                 *serverExtensions
	cfg                 config.Config
	gateOptions         GateOptions
	routeStats          *routeStats
	routeStatsOnce      sync.Once
	version             string
	screenBus           *screenBus
	apiPerfStore        apiperformance.StoreOpener
	refusalMetricsStore refusalmetrics.StoreOpener
}

// servedBy names which implementation answered. It is how a reader tells this
// daemon from the Swift app that held the same port until 2026-09-19, in a
// transcript, a log or a capture taken while both existed.
const servedBy = "clawdline-go"

func New(cfg config.Config, opts ...Option) *Server {
	srv := &Server{cfg: cfg, screenBus: newScreenBus()}
	for _, opt := range opts {
		if opt != nil {
			opt(srv)
		}
	}
	return srv
}

func (s *Server) Handler() http.Handler {
	// Every route is behind the gate, with no exception for loopback: see gate.go.
	// Outside it, every call is counted by route and caller (route_stats.go).
	gate := s.gate()
	mux := http.NewServeMux()
	stats := s.routeStatsTable()
	table := s.routeTable()
	policies := buildRoutePolicyTable(table)
	wrap := func() http.Handler {
		return stats.countRoutes(mux, gate.wrapWithPolicies(policies, noteCaller(withRawModulePaths(boundBodies(mux), s.routeModules()))))
	}
	for _, rt := range table {
		mux.HandleFunc(rt.Pattern, rt.handle)
	}
	// A route this daemon does not own answers by name (notImplemented).
	if root := WebRoot(); root != "" {
		mux.Handle("/app/", newPage(root))
		// The home-screen shell in front of the console (pwa.go): the
		// launch images are drawn, and everything else there is a file in
		// the bundle that `page` already serves.
		mux.Handle("/", s.withPWA(&fallback{page: newPage(root), miss: s.notImplemented}))
		return wrap()
	}
	// No web root is not a route this daemon has yet to write: `/` is its
	// own, and it was not told where the files are. The page says that by
	// name (no_web_root); an unowned /v1 route still says not_implemented.
	mux.Handle("/", &fallback{page: newPage(""), miss: s.notImplemented})
	return wrap()
}

// health is the first route this daemon owns. It answers for itself and says so,
// so that a reader can tell which of the two daemons replied.
//
// It is on the gate's open list, so it says nothing but that: no path, no
// port, nothing about the work. What a person diagnosing this machine wants is
// at /v1/diagnostics, behind this machine's own token.
//
// Two answers are about the door rather than the machine, and the Swift page
// reads both (net/live.js `check`): `authed`, whether the credential this
// request carried is one this machine lets in — the one way a page can tell
// "not let in" from "not running", since an event stream fails without a
// reason — and `password`, whether there is a password door to offer. Both
// come from the gate that judged this very request.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a := accessOf(r)
	h := contract.Health{
		OK:         true,
		ServedBy:   servedBy,
		At:         time.Now().Unix(),
		Authed:     a.verdict.Allowed,
		LocalOwner: a.verdict.Allowed && a.verdict.Local && !cloud.ViaCloud(r.Context()),
		Password:   a.gate != nil && a.gate.auth != nil && a.gate.auth.HasPassword(),
		Version:    s.version,
		APILevel:   APILevel,
	}
	if s.ext != nil {
		for _, fn := range s.ext.healthHooks {
			fn(&h)
		}
	}
	writeJSON(w, h)
}

// StartScheduler starts the daemon's background maintenance loops and every
// registered background hook (the schedule clock is one, in
// internal/daemon/schedules). It is started by the daemon rather than by the
// first request, because a schedule nobody happens to visit is still due.
func (s *Server) StartScheduler(ctx context.Context) {
	if s.ext != nil {
		for _, fn := range s.ext.backgroundHooks {
			go fn(ctx)
		}
	}
}

// schedulerTick is the clock's period: a minute, or CLAWDLINE_NEXT_TICK. The
// capacity beat keeps the same one (docs/limits.md §4.6).
func schedulerTick() time.Duration {
	if v := os.Getenv("CLAWDLINE_NEXT_TICK"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return time.Minute
}

func newID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// fallback serves the console where it can and names what it cannot, so the
// list of unimplemented routes is produced by running the real client rather
// than by guessing at it.
type fallback struct {
	page *page
	miss http.HandlerFunc
}

func (f *fallback) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(routePath(r), "/v1/") {
		f.miss(w, r)
		return
	}
	f.page.ServeHTTP(w, r)
}

// notImplemented answers a route this daemon does not own yet, by name.
//
// The list of these is exactly what P4 costs, and it is measured rather than
// estimated: run the console against this daemon with nothing behind it and
// read what it asks for.
func (s *Server) notImplemented(w http.ResponseWriter, r *http.Request) { writeNoSuchRoute(w, r) }

// Listen binds the daemon's address, and is the first thing `serve` does.
//
// Binding used to be the last. Everything before it had already run: the
// broker's beat, the cloud line, and a `listening` line in the shared log from a daemon that was
// about to fail to listen. On 2026-09-21 that line was written at 10:52:13 by a
// daemon that never held the port. A daemon that cannot have the port now
// finds out before it has done anything else.
func Listen(cfg config.Config) (net.Listener, error) {
	return net.Listen("tcp", fmt.Sprintf("%s:%d", cfg.Host, cfg.Port))
}

// Serve answers on a listener Listen bound.
func (s *Server) Serve(ln net.Listener) error {
	addr := ln.Addr().String()
	if s.cfg.Host != "127.0.0.1" && s.cfg.Host != "localhost" {
		// Said out loud, once, in the log a person reads when something is
		// wrong: this daemon is reachable from outside this machine.
		log.Printf("WARNING: binding to %s, which is not loopback", s.cfg.Host)
	}
	log.Printf("clawdline-go listening on http://%s (an unowned route answers 501 not_implemented and names itself)", addr)
	// Directly under `listening`, because that is the line somebody reads
	// after a restart, and whether this address shows a page is the thing
	// they restarted it for.
	log.Print(consoleLogLine(consoleReading(WebRoot())))
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return srv.Serve(ln)
}

// PopulateDiagnostics fills the diagnostics owned by the HTTP transport.
func (s *Server) PopulateDiagnostics(ctx context.Context, out *contract.Diagnostics) {
	out.Console = consoleReading(WebRoot())
	out.Routes = s.routeStatsTable().reading()
	out.ServedBy = servedBy
	out.Port = int64(s.cfg.Port)
	if s.ext != nil {
		for _, fn := range s.ext.diagnosticsHooks {
			fn(ctx, out)
		}
	}
}
