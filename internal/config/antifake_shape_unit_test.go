package config_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func parseAntiFakeTestFile(t *testing.T, name, src string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return f
}

func TestForwardingShellGuardClosesBypassShapesAtBoundary(t *testing.T) {
	const pkg = "internal/sample"
	subFile := parseAntiFakeTestFile(t, "sub.go", `package subpkg
func Run(sub any, n int) int { return n }
`)

	variants := []struct {
		name      string
		setup     string
		methodFmt string
	}{
		{
			name:      "direct",
			methodFmt: "func (s *Shell) F%d(n int) int { return s.sub.Do(n) }\n",
		},
		{
			name:      "method-value",
			methodFmt: "func (s *Shell) F%d(n int) int { step := s.sub.Do; return step(n) }\n",
		},
		{
			name:      "var-method-value",
			methodFmt: "func (s *Shell) F%d(n int) int { var step = s.sub.Do; return step(n) }\n",
		},
		{
			name:      "package-helper-recv",
			setup:     "func run(s *Shell, n int) int { return s.sub.Do(n) }\n",
			methodFmt: "func (s *Shell) F%d(n int) int { return run(s, n) }\n",
		},
		{
			name:      "package-helper-field",
			setup:     "func runField(sub any, n int) int { return n }\n",
			methodFmt: "func (s *Shell) F%d(n int) int { return runField(s.sub, n) }\n",
		},
		{
			name:      "internal-pkg-helper-field",
			methodFmt: "func (s *Shell) F%d(n int) int { return subpkg.Run(s.sub, n) }\n",
		},
		{
			name:      "internal-pkg-helper-recv",
			methodFmt: "func (s *Shell) F%d(n int) int { return subpkg.Run(s, n) }\n",
		},
		{
			name: "multi-guard-multi-alias-method-value",
			methodFmt: `func (s *Shell) F%d(n int) int {
	if s == nil { return 0 }
	if s.sub == nil { return 0 }
	sub := s.sub
	if sub == nil { return 0 }
	fn := sub.Do
	if fn == nil { return 0 }
	return fn(n)
}
`,
		},
	}

	for _, tc := range variants {
		for _, count := range []int{maxForwardingMethods, maxForwardingMethods + 1} {
			name := fmt.Sprintf("%s/%d", tc.name, count)
			t.Run(name, func(t *testing.T) {
				var src strings.Builder
				src.WriteString(`package sample
import "example.com/repo/internal/subpkg"
type Shell struct { sub interface{ Do(int) int } }
`)
				src.WriteString(tc.setup)
				for i := range count {
					fmt.Fprintf(&src, tc.methodFmt, i)
				}
				col := newAntiFakeCollector("example.com/repo")
				col.addFile("internal/subpkg", subFile)
				col.addFile(pkg, parseAntiFakeTestFile(t, "sample.go", src.String()))
				fwd, _ := col.finalize(nil)
				got := fwd[pkg+"\tShell"]
				if got != count {
					t.Fatalf("recognized forwarding methods = %d, want %d (methods=%v)", got, count, col.forwarding[pkg+"\tShell"])
				}
				problems, _, _, _ := forwardingProblems(fwd, nil)
				wantViolations := 0
				if count > maxForwardingMethods {
					wantViolations = 1
				}
				if len(problems) != wantViolations {
					t.Fatalf("violations = %d (%v), want %d", len(problems), problems, wantViolations)
				}
			})
		}
	}
}

func TestForwardingShellGuardExcludesLegitimateMethods(t *testing.T) {
	const pkg = "internal/sample"
	subFile := parseAntiFakeTestFile(t, "sub.go", `package subpkg
type Wrapper string
func Run(sub any, args ...any) int { return 0 }
`)
	src := `package sample
import (
	"context"
	"fmt"
	"strings"
	"example.com/repo/internal/subpkg"
)

type LocalType string
type Req struct { N int }
type OwnRunner interface { Run(any, int) int }
type dbLike interface { Tx(context.Context, func() error) error }
type subLike interface {
	Do(int) int
	DoExtra(int, any) int
	DoReq(Req) int
	DoPtr(*int) int
	DoWithID(string, int) int
}

type Shell struct {
	sub   subLike
	db    dbLike
	id    string
	w, h  int
	items []int
}

func helper(args ...any) int { return 0 }
func multiply(w, h int) int  { return w * h }

// Same-receiver overloads and same-receiver method values must not count.
func (s *Shell) SameRecv(n int) int              { return s.other(n) }
func (s *Shell) SameRecvExtra(n int) int         { return s.otherExtra(n, true) }
func (s *Shell) SameRecvAlias(n int) int         { self := s; return self.other(n) }
func (s *Shell) SameRecvMethodValue(n int) int   { fn := s.other; return fn(n) }
func (s *Shell) other(n int) int                 { return n + 1 }
func (s *Shell) otherExtra(n int, b bool) int    { return n }

// Collaborator calls adding closures, composite literals, constants, derived args, or field injection must not count.
func (s *Shell) WithClosure(ctx context.Context) error {
	return s.db.Tx(ctx, func() error { return nil })
}
func (s *Shell) WithCompositeLit(n int) int      { return s.sub.DoReq(Req{N: n}) }
func (s *Shell) WithConstArg(n int) int          { return s.sub.DoExtra(n, "const") }
func (s *Shell) WithBoolArg(n int) int           { return s.sub.DoExtra(n, true) }
func (s *Shell) WithDerivedArg(n int) int        { return s.sub.Do(n + 1) }
func (s *Shell) WithAddrArg(n int) int           { return s.sub.DoPtr(&n) }
func (s *Shell) WithInjectedField(n int) int     { return s.sub.DoWithID(s.id, n) }
func (s *Shell) MethodValueWithConst(n int) int  { fn := s.sub.DoExtra; return fn(n, "const") }

// Helpers adding constant/derived/address/closure/composite args or multi-field computation must not count.
func (s *Shell) HelperConst(n int) int           { return helper(s, n, "const") }
func (s *Shell) HelperDerived(n int) int         { return helper(s, n+1) }
func (s *Shell) HelperAddr(n int) int            { return helper(s, &n) }
func (s *Shell) HelperFuncLit(n int) int         { return helper(s, func() {}) }
func (s *Shell) HelperCompositeLit(n int) int    { return helper(s, Req{N: n}) }
func (s *Shell) HelperMultiField() int           { return multiply(s.w, s.h) }
func (s *Shell) InternalHelperConst(n int) int   { return subpkg.Run(s.sub, n, "const") }

// Builtins, stdlib calls, and type conversions must not count.
func (s *Shell) LenItems() int                   { return len(s.items) }
func (s *Shell) TrimID() string                  { return strings.TrimSpace(s.id) }
func (s *Shell) FormatID() string                { return fmt.Sprintf("%s", s.id) }
func (s *Shell) LocalConv() LocalType            { return LocalType(s.id) }
func (s *Shell) InternalConv() subpkg.Wrapper    { return subpkg.Wrapper(s.id) }

// Shadowed parameters / locals and real validation guards must not count.
func (s *Shell) ShadowSamePkgParam(helper func(*Shell, int) int, n int) int { return helper(s, n) }
func (s *Shell) ShadowInternalParam(subpkg OwnRunner, n int) int            { return subpkg.Run(s, n) }
func (s *Shell) ParamNilCheck(p *int) int {
	if p == nil {
		return 0
	}
	return s.sub.DoPtr(p)
}
func (s *Shell) GuardWithSideEffect(n int) int {
	if s == nil {
		_ = n
	}
	return s.sub.Do(n)
}
`
	col := newAntiFakeCollector("example.com/repo")
	col.addFile("internal/subpkg", subFile)
	col.addFile(pkg, parseAntiFakeTestFile(t, "sample.go", src))
	fwd, _ := col.finalize(nil)
	if got := fwd[pkg+"\tShell"]; got != 0 {
		t.Fatalf("legitimate methods miscounted as forwarding = %d (methods=%v)", got, col.forwarding[pkg+"\tShell"])
	}
}

func TestReexportGuardIgnoresShadowedImportsAndCountsRealReexports(t *testing.T) {
	const pkg = "internal/sample"
	dep := parseAntiFakeTestFile(t, "dep.go", `package dep
func Run() int { return 0 }
`)
	for _, shadow := range []bool{false, true} {
		var src strings.Builder
		src.WriteString(`package sample
import "example.com/repo/internal/dep"
type OwnRunner interface { Run() int }
var Keep = dep.Run
`)
		for i := range maxPackageReexports {
			if shadow {
				fmt.Fprintf(&src, "func F%d(dep OwnRunner) int { return dep.Run() }\n", i)
			} else {
				fmt.Fprintf(&src, "func F%d() int { return dep.Run() }\n", i)
			}
		}
		col := newAntiFakeCollector("example.com/repo")
		col.addFile("internal/dep", dep)
		col.addFile(pkg, parseAntiFakeTestFile(t, "sample.go", src.String()))
		_, re := col.finalize(nil)
		problems, _, _, _ := reexportProblems(re, nil)
		if shadow {
			if re[pkg] != 1 {
				t.Fatalf("shadowed import count = %d, want 1 (only Keep)", re[pkg])
			}
			if len(problems) != 0 {
				t.Fatalf("shadowed import should produce 0 violations, got %v", problems)
			}
		} else {
			if re[pkg] != maxPackageReexports+1 {
				t.Fatalf("real re-export count = %d, want %d", re[pkg], maxPackageReexports+1)
			}
			if len(problems) != 1 {
				t.Fatalf("real re-exports should produce 1 violation, got %v", problems)
			}
		}
	}
}

func TestReexportGuardClosesBypassesAndEliminatesFalsePositives(t *testing.T) {
	const pkg = "internal/sample"
	dep := parseAntiFakeTestFile(t, "dep.go", `package dep
type Item struct { Field int }
type Box[T any] struct { V T }
type Code string
type Refusal struct{}

func (*Item) Method(x int) int      { return x }
func (*Box[T]) Get() T              { var z T; return z }
func Run(x int) int                 { return x }
func RunZero() int                  { return 0 }
func RunExtra(x int, y any) int     { return x }
func DoReq(it Item) int             { return it.Field }
func Tx(fn func() error) error      { return fn() }
func RefuseWith(status int, code, msg string, meta map[string]any) Refusal { return Refusal{} }

var Global = 1
const C = 1
`)
	dotDep := parseAntiFakeTestFile(t, "dot.go", `package dotdep
func DotFn() int { return 0 }
type DotType struct{}
`)

	src1 := `package sample
import (
	"time"
	"example.com/repo/internal/dep"
	. "example.com/repo/internal/dotdep"
)

type OwnRunner interface { Run() int }
type LocalStruct struct { X int }

// --- REAL RE-EXPORTS (all exported, all must be counted) ---
type AliasDirect = dep.Item                                     // 1
type AliasPtr = *dep.Item                                       // 2
type AliasGeneric = dep.Box[int]                                // 3
type AliasDot = DotType                                         // 4
var FuncLitDirect = func(x int) int { return dep.Run(x) }       // 5
var FuncLitNamed = func(x int) (out int) { out = dep.Run(x); return } // 6
var AddrOfGlobal = &dep.Global                                  // 7
var MethodExprPtr = (*dep.Item).Method                          // 8
var MethodExprVal = (dep.Item).Method                           // 9
var MethodExprGeneric = (*dep.Box[int]).Get                     // 10
func CallMethodExpr(it *dep.Item, x int) int { return (*dep.Item).Method(it, x) } // 11
func LocalAliasInFunc(x int) int { fn := dep.Run; return fn(x) } // 12
func ShortVarUsesImportFirst() int { dep := dep.RunZero(); return dep } // 13

// Unexported hops (NOT counted themselves, propagate to exported declarations in sample2.go).
type hiddenTypeHop = dep.Item
var hiddenValHop = dep.Global
func hiddenFuncHop(x int) int { return dep.Run(x) }
const hiddenConst = dep.C

// --- FALSE POSITIVES (NONE of these may be counted) ---
// Unexported & blank declarations:
type unexportedAlias = dep.Item
var unexportedVar = dep.Global
var _ = dep.Global
const _ = dep.C
func unexportedWrap(x int) int { return dep.Run(x) }

// Non-internal type aliases:
type StdDuration = time.Duration
type LocalTypeAlias = LocalStruct

// Calls with constants, composite literals, closures, or derived args (including beatsvc.Unverified shape):
func Unverified(reason, message string) dep.Refusal {
	return dep.RefuseWith(409, "unverified_landing", message, map[string]any{"reason": reason})
}
func WithConst(x int) int       { return dep.RunExtra(x, "const") }
func WithDerived(x int) int     { return dep.Run(x + 1) }
func WithClosure() error        { return dep.Tx(func() error { return nil }) }
func WithComposite(x int) int   { return dep.DoReq(dep.Item{Field: x}) }
var FuncLitWithConst = func(x int) int { return dep.RunExtra(x, "const") }
var CompositePtr = &dep.Item{Field: 1}
func TypeConversion(s string) dep.Code { return dep.Code(s) }

// Lexical shadowing of internal and dot-imported package names:
func ShadowParam(dep OwnRunner) int                { return dep.Run() }
func ShadowNamedResult() (dep OwnRunner)           { _ = dep.Run(); return }
func ShadowNamedResultDirect() (dep OwnRunner)     { return dep.Run() }
func ShadowDotParam(DotFn func() int) int          { return DotFn() }
func ShadowDotNamedResult() (DotFn func() int)     { return DotFn() }
var FuncLitShadowParam = func(dep OwnRunner) int   { return dep.Run() }
func ShadowLocalVar() int {
	var dep OwnRunner
	return dep.Run()
}
func ShadowShortVar() int {
	dep := makeRunner()
	return dep.Run()
}
func ShadowRangeVar(xs []OwnRunner) {
	for _, dep := range xs {
		dep.Run()
	}
}
func ShadowTypeSwitchVar(v any) int {
	switch dep := v.(type) {
	case OwnRunner:
		return dep.Run()
	}
	return 0
}
func makeRunner() OwnRunner { return nil }
`
	src2 := `package sample
type ExportedTypeViaHop = hiddenTypeHop                                 // 14
var ExportedAddrViaHop = &hiddenValHop                                  // 15
func ExportedFuncViaHop(x int) int { return hiddenFuncHop(x) }          // 16
var ExportedFuncLitViaHop = func(x int) int { return hiddenFuncHop(x) } // 17
`
	col := newAntiFakeCollector("example.com/repo")
	col.addFile("internal/dep", dep)
	col.addFile("internal/dotdep", dotDep)
	col.addFile(pkg, parseAntiFakeTestFile(t, "sample1.go", src1))
	col.addFile(pkg, parseAntiFakeTestFile(t, "sample2.go", src2))
	_, re := col.finalize(nil)
	const want = 17
	if got := re[pkg]; got != want {
		t.Fatalf("reexport count = %d, want %d", got, want)
	}
}

func TestAntiFakeBaselineParsersRejectWhitespaceKeys(t *testing.T) {
	badForwarding := []string{
		" internal/a\tType\t25",
		"internal/a \tType\t25",
		"internal/a\t Type\t25",
		"internal/a\tType \t25",
		"internal/a\tType\t 25",
		"internal/a\tType\t25 ",
	}
	for _, line := range badForwarding {
		problems, unfixed, _, malformed := forwardingProblems(map[string]int{"internal/a\tType": 25}, []string{line})
		if !malformed {
			t.Errorf("forwardingProblems(%q): malformed = false, want true (problems=%v)", line, problems)
		}
		if len(unfixed) == 0 {
			t.Errorf("forwardingProblems(%q): unfixed empty, want error", line)
		}
		for _, p := range problems {
			if strings.Contains(p, "is gone") {
				t.Errorf("forwardingProblems(%q) reported gone instead of malformed: %s", line, p)
			}
		}
	}

	badReexports := []string{
		" internal/a\t20",
		"internal/a \t20",
		"internal/a\t 20",
		"internal/a\t20 ",
	}
	for _, line := range badReexports {
		problems, unfixed, _, malformed := reexportProblems(map[string]int{"internal/a": 20}, []string{line})
		if !malformed {
			t.Errorf("reexportProblems(%q): malformed = false, want true (problems=%v)", line, problems)
		}
		if len(unfixed) == 0 {
			t.Errorf("reexportProblems(%q): unfixed empty, want error", line)
		}
		for _, p := range problems {
			if strings.Contains(p, "is gone") {
				t.Errorf("reexportProblems(%q) reported gone instead of malformed: %s", line, p)
			}
		}
	}
}
