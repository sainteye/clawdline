package config

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestCloudSubpackagesDoNotImportAdaptersOrRoot enforces that every extracted
// Cloud transport subpackage stays decoupled from internal/adapters/* and the
// root internal/transport/cloud package. cloudport, publish, and terminal are
// guarded in both production and test files; peer and enrollment are guarded in
// all production files (their integration tests exercise real adapter fixtures).
func TestCloudSubpackagesDoNotImportAdaptersOrRoot(t *testing.T) {
	root := filepath.Join("..", "..")
	subpackages := []struct {
		pkg          string
		includeTests bool
	}{
		{pkg: "internal/transport/cloud", includeTests: false},
		{pkg: "internal/transport/cloud/cloudport", includeTests: true},
		{pkg: "internal/transport/cloud/publish", includeTests: true},
		{pkg: "internal/transport/cloud/terminal", includeTests: true},
		{pkg: "internal/transport/cloud/peer", includeTests: false},
		{pkg: "internal/transport/cloud/enrollment", includeTests: false},
	}
	for _, spec := range subpackages {
		dir := filepath.Join(root, filepath.FromSlash(spec.pkg))
		if violations := findForbiddenCloudImports(t, dir, spec.includeTests); len(violations) > 0 {
			t.Errorf("%s has forbidden imports:\n%s", spec.pkg, strings.Join(violations, "\n"))
		}
	}
}

// TestCloudPackagesHaveNoTransitiveAdaptersCloudDep guards against any package
// under internal/transport/cloud/... transitively importing internal/adapters/cloud.
func TestCloudPackagesHaveNoTransitiveAdaptersCloudDep(t *testing.T) {
	cmd := exec.Command("go", "list", "-f", `{{.ImportPath}} {{join .Deps ","}}`, "./internal/transport/cloud/...")
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list deps failed: %v\n%s", err, out)
	}
	forbidden := []string{
		"github.com/sainteye/clawdline/internal/adapters/cloud",
		"github.com/sainteye/clawdline/internal/adapters/cloudkeys",
		"github.com/sainteye/clawdline/internal/adapters/peerstore",
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		pkg, deps, _ := strings.Cut(line, " ")
		for _, dep := range strings.Split(deps, ",") {
			for _, bad := range forbidden {
				if dep == bad || strings.HasPrefix(dep, bad+"/") {
					t.Errorf("%s transitively depends on %s", pkg, bad)
				}
			}
		}
	}
}

// TestCloudBoundaryGuardCatchesForbiddenImport proves the import guard fails on
// both adapter imports and reverse imports of internal/transport/cloud.
func TestCloudBoundaryGuardCatchesForbiddenImport(t *testing.T) {
	cases := []struct {
		name string
		imp  string
		want bool
	}{
		{name: "adapter_cloud", imp: "github.com/sainteye/clawdline/internal/adapters/cloud", want: true},
		{name: "adapter_keys", imp: "github.com/sainteye/clawdline/internal/adapters/cloudkeys", want: true},
		{name: "root_cloud", imp: "github.com/sainteye/clawdline/internal/transport/cloud", want: true},
		{name: "cloudport_allowed", imp: "github.com/sainteye/clawdline/internal/transport/cloud/cloudport", want: false},
		{name: "domain_allowed", imp: "github.com/sainteye/clawdline/internal/domain/cloud", want: false},
	}
	for _, tc := range cases {
		if got := isForbiddenCloudSubpackageImport(tc.imp); got != tc.want {
			t.Errorf("%s: isForbiddenCloudSubpackageImport(%q) = %v, want %v", tc.name, tc.imp, got, tc.want)
		}
	}
}

func isForbiddenCloudSubpackageImport(path string) bool {
	return path == "github.com/sainteye/clawdline/internal/transport/cloud" ||
		strings.HasPrefix(path, "github.com/sainteye/clawdline/internal/adapters/")
}

func findForbiddenCloudImports(t *testing.T, dir string, includeTests bool) []string {
	t.Helper()
	fset := token.NewFileSet()
	var violations []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != dir {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		if !includeTests && strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			if isForbiddenCloudSubpackageImport(imp) {
				violations = append(violations, filepath.Base(path)+": "+imp)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	return violations
}
