package daemon

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// An ordinary shell is not an Agent Session, on any route under
// /v1/sessions/{id}/. The list never showed one (sessions.go), but every route
// below it resolved its id against the whole inventory, so a device that may
// send could type a command into a person's bash, and a read-only one could
// read the diff of whatever directory that bash sat in.

// touchPane is a pane that also records the writes the receipts pane does
// not: an interrupt, a typed line, a reveal and a screen read for a person.
type intSessTouchPane struct{ *intSessPane }

func (p intSessTouchPane) Interrupt(ctx context.Context, s session.Session) error {
	p.intSessAct("interrupt")
	return nil
}
func (p intSessTouchPane) Type(ctx context.Context, s session.Session, text string) error {
	p.intSessAct("type:" + text)
	return nil
}
func (p intSessTouchPane) Reveal(ctx context.Context, s session.Session, activate bool) error {
	p.intSessAct("reveal")
	return nil
}
func (p intSessTouchPane) Screen(ctx context.Context, s session.Session, lines int) (string, bool) {
	p.intSessAct("screen")
	return p.intSessPane.Screen(ctx, s, lines)
}

// shellPane is tmux pane %0 running bash: no assistant in it.
func intSessShellPane(cwd string) intSessTouchPane {
	return intSessTouchPane{&intSessPane{s: session.Session{ID: "%0", Backend: session.BackendTmux, CWD: cwd,
		State: session.StateIdle}, screen: "bash-3.2$ "}}
}

// wholeServer is a daemon behind its real gate, with one pane on it, and this
// machine's own token and machine token.
func intSessWholeServer(t *testing.T, host ports.TerminalHost, screen ports.ScreenHost) (*Server, http.Handler, string, string) {
	t.Helper()
	s := intSessNew(t)
	s.intSessConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{host}, Screen: screen})
	handler := s.Handler()
	local, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	return s, handler, local, machine
}

// sessionRouteShapes is every `/v1/sessions/{id}/…` shape this package's own
// code recognises, read out of the code rather than typed here: the verbs
// handed to sessionVerbIs, the cases of a `switch verb`, and every segment a
// path reader compares at a fixed index (`parts[1] == "documents"`,
// `parts[2] != "diff"`) in a function that names `/v1/sessions/`. A route
// added later in any of those shapes is in this list without anybody
// remembering to put it here.
func intSessSessionRouteShapes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../transport/http/*.go")
	if err != nil {
		t.Fatal(err)
	}
	module, err := filepath.Glob("sessions/*.go")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, module...)
	lifecycle, err := filepath.Glob("sessionlifecycle/*.go")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, lifecycle...)
	assembly, err := filepath.Glob("assembly_*.go")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, assembly...)
	files = append(files, "projectsops/service.go", "projectsops/git.go")
	fset := token.NewFileSet()
	shapes := map[string]bool{"git/diff": true}
	literal := func(e ast.Expr) (string, bool) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(lit.Value)
		return v, err == nil && v != ""
	}
	for _, name := range files {
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			namesSessions := false
			positional := map[int]string{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if v, ok := literal(n); ok && v == "/v1/sessions/" {
						namesSessions = true
					}
				case *ast.CallExpr:
					if intSessIsSessionVerbCheck(n.Fun) && len(n.Args) > 1 {
						if v, ok := literal(n.Args[1]); ok {
							shapes[v] = true
						}
					}
				case *ast.SwitchStmt:
					if tag, ok := n.Tag.(*ast.Ident); ok && tag.Name == "verb" {
						for _, stmt := range n.Body.List {
							for _, e := range stmt.(*ast.CaseClause).List {
								if v, ok := literal(e); ok {
									shapes[v] = true
								}
							}
						}
					}
				case *ast.BinaryExpr:
					if n.Op != token.EQL && n.Op != token.NEQ {
						return true
					}
					if name, ok := n.X.(*ast.Ident); ok && name.Name == "name" {
						if v, ok := literal(n.Y); ok && (v == "git" || v == "links") {
							shapes[v] = true
						}
					}
					index, ok := n.X.(*ast.IndexExpr)
					if !ok {
						return true
					}
					at, ok := index.Index.(*ast.BasicLit)
					if !ok || at.Kind != token.INT {
						return true
					}
					k, _ := strconv.Atoi(at.Value)
					if v, ok := literal(n.Y); ok && k > 0 {
						positional[k] = v
					}
				}
				return true
			})
			if !namesSessions || len(positional) == 0 {
				continue
			}
			last := 0
			for k := range positional {
				last = max(last, k)
			}
			segments := make([]string, last)
			for k := 1; k <= last; k++ {
				segments[k-1] = "x"
				if v, ok := positional[k]; ok {
					segments[k-1] = v
				}
			}
			shapes[strings.Join(segments, "/")] = true
		}
	}
	out := make([]string, 0, len(shapes))
	for shape := range shapes {
		out = append(out, shape)
	}
	sort.Strings(out)
	return out
}

func intSessIsSessionVerbCheck(expr ast.Expr) bool {
	switch fn := expr.(type) {
	case *ast.Ident:
		return fn.Name == "sessionVerbIs"
	case *ast.SelectorExpr:
		return fn.Sel.Name == "SessionVerbIs"
	default:
		return false
	}
}

// TestEverySessionRouteRefusesAnOrdinaryShell asks every shape, one level
// deeper as well, by every method a route here answers, through the real
// handler and gate with this machine's own token, about a pane running bash.
// Each answer is 409 not_an_agent_session, and nothing reaches the pane.
func TestIntSessEverySessionRouteRefusesAnOrdinaryShell(t *testing.T) {
	shapes := intSessSessionRouteShapes(t)
	// A floor, not the table: the reader above has to keep finding the
	// routes it was written against, or it has quietly stopped reading.
	for _, known := range []string{"send", "key", "interrupt", "close", "archive", "smart-title", "title",
		"screen", "info", "git", "git/diff", "focus", "todos", "skills", "links", "agents", "shells", "documents"} {
		found := false
		for _, shape := range shapes {
			found = found || shape == known
		}
		if !found {
			t.Fatalf("the route reader no longer finds %q; it found %q", known, shapes)
		}
	}
	repo := t.TempDir()
	p := intSessShellPane(repo)
	s, _, local, _ := intSessWholeServer(t, p, p)
	handler := s.Handler()
	asked := 0
	for _, shape := range shapes {
		for _, path := range []string{shape, shape + "/x"} {
			for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
				var req *http.Request
				if method == http.MethodPost {
					req = httptest.NewRequest(method, "/v1/sessions/%250/"+path, strings.NewReader(`{"text":"echo PWNED","key":"1"}`))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Idempotency-Key", "probe-"+path)
				} else {
					req = httptest.NewRequest(method, "/v1/sessions/%250/"+path, nil)
				}
				req.Host = "127.0.0.1:7757"
				req.Header.Set("Authorization", "Bearer "+local)
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				asked++
				if rec.Code != http.StatusConflict {
					t.Errorf("%s /v1/sessions/%%0/%s answered %d, not 409: %s", method, path, rec.Code, rec.Body)
					continue
				}
				if method != http.MethodHead && intSessCodeOf(t, rec) != "not_an_agent_session" {
					t.Errorf("%s /v1/sessions/%%0/%s answered %s", method, path, rec.Body)
				}
			}
		}
	}
	if got := p.intSessDone(); len(got) != 0 {
		t.Fatalf("the shell was touched: %q", got)
	}
	t.Logf("%d shapes, %d requests: %q", len(shapes), asked, shapes)
}

func TestAnAgentSessionIsStillTypedThroughTheWholeHandler(t *testing.T) {
	pane := intSessTouchPane{intSessWaitingPane("%4", "")}
	_, handler, local, _ := intSessWholeServer(t, pane, pane)
	req := intSessRequest(http.MethodPost, "/v1/sessions/%254/send", `{"text":"hello"}`, "agent-send")
	req.Header.Set("Authorization", "Bearer "+local)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("send to an Agent Session: %d %s", rec.Code, rec.Body)
	}
	if got := pane.intSessDone(); len(got) != 1 || got[0] != "send:hello" {
		t.Fatalf("Agent Session received %q", got)
	}
}

// The broker types a briefing into a child's pane through Actions, and in the
// child's first seconds that pane's command is still the shell that is
// starting claude. The refusal is on the routes only; this path still types.
func TestIntSessABriefingStillReachesAPaneThatIsNotYetClaude(t *testing.T) {
	p := intSessShellPane("")
	s, _, _, _ := intSessWholeServer(t, p, p)
	if err := s.broker.Host.TerminalIO.Type(context.Background(), "%0", "read CHILD.md"); err != nil {
		t.Fatalf("the briefing was refused: %v", err)
	}
	if got := p.intSessDone(); len(got) != 1 || got[0] != "send:read CHILD.md" {
		t.Fatalf("typed %q", got)
	}
}
