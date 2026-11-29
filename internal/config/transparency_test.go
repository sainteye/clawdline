package config_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type transparencyCatalog struct {
	Schema int `json:"schema"`
	Cards  []struct {
		ID      string `json:"id"`
		Sources []struct {
			Path string `json:"path"`
		} `json:"sources"`
	} `json:"cards"`
	SourceChecks map[string]string `json:"sourceChecks"`
	CopyChecks   map[string]string `json:"copyChecks"`
}

// These are provider injection sinks, not every mention of a guide. A new
// producer in any Go package must enter the reviewed inventory. Task-message
// composers and guides are pinned separately through the catalog's sources.
func transparencyInjectionSources(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			found := false
			ast.Inspect(file, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if selector, ok := call.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "PreInvocationResponse" {
						found = true
					}
				}
				literal, ok := n.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				text, err := strconv.Unquote(literal.Value)
				if err != nil {
					return true
				}
				for _, marker := range []string{"developer_instructions", "--append-system-prompt", "injectSteps", "session/prompt"} {
					if strings.Contains(text, marker) {
						found = true
					}
				}
				return true
			})
			if found {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				paths = append(paths, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

func readTransparency(t *testing.T) (string, transparencyCatalog, map[string]map[string]string) {
	t.Helper()
	root := repoRoot(t)
	var catalog transparencyCatalog
	if err := json.Unmarshal(readRepoFile(t, root, "web/console/src/pages/transparency/catalog.json"), &catalog); err != nil {
		t.Fatal(err)
	}
	if catalog.Schema != 1 || len(catalog.Cards) == 0 {
		t.Fatal("transparency inventory is absent or unsupported")
	}
	words := map[string]map[string]string{}
	for _, lang := range []string{"en", "zh-Hant"} {
		var catalogWords map[string]string
		if err := json.Unmarshal(readRepoFile(t, root, "web/console/public/catalogs/"+lang+".json"), &catalogWords); err != nil {
			t.Fatal(err)
		}
		words[lang] = catalogWords
	}
	return root, catalog, words
}

func readRepoFile(t *testing.T, root, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The structure is checked on every change; whether the explanations still
// match the code is reviewed once per release (TestTransparencyReceiptIsCurrent).
func TestTransparencyCardsAreCompleteInBothLanguages(t *testing.T) {
	root, catalog, words := readTransparency(t)
	seen := map[string]bool{}
	for _, card := range catalog.Cards {
		if seen[card.ID] || card.ID == "" {
			t.Errorf("duplicate or empty transparency id %q", card.ID)
		}
		seen[card.ID] = true
		if len(card.Sources) == 0 {
			t.Errorf("%s has no source", card.ID)
		}
		for _, source := range card.Sources {
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(source.Path))); err != nil {
				t.Errorf("%s cites a missing source %s", card.ID, source.Path)
			}
		}
		for lang, catalogWords := range words {
			for _, field := range []string{"title", "condition", "summary", "how", "effect"} {
				if strings.TrimSpace(catalogWords["transparency.card."+card.ID+"."+field]) == "" {
					t.Errorf("%s: %s lacks %s", lang, card.ID, field)
				}
			}
		}
	}
}

// The release workflow sets CLAWDLINE_RELEASE_TRANSPARENCY=1. Between
// releases the receipt is allowed to lag; `node tools/refresh-transparency.mjs
// --pending` lists what the next release review must read.
func TestTransparencyReceiptIsCurrent(t *testing.T) {
	if os.Getenv("CLAWDLINE_RELEASE_TRANSPARENCY") != "1" {
		t.Skip("the transparency receipt is reviewed at release; set CLAWDLINE_RELEASE_TRANSPARENCY=1")
	}
	root, catalog, words := readTransparency(t)
	if len(catalog.SourceChecks) == 0 {
		t.Fatal("transparency receipt has no source checks")
	}
	digest := func(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
	for path, expected := range catalog.SourceChecks {
		if digest(readRepoFile(t, root, path)) != expected {
			t.Errorf("%s changed: review the transparency explanation and both languages, then refresh its source receipt", path)
		}
	}
	for _, path := range transparencyInjectionSources(t, root) {
		if _, ok := catalog.SourceChecks[path]; !ok {
			t.Errorf("unregistered provider instruction producer: %s", path)
		}
	}
	for _, card := range catalog.Cards {
		for _, source := range card.Sources {
			if _, ok := catalog.SourceChecks[source.Path]; !ok {
				t.Errorf("%s has unreviewed source %s", card.ID, source.Path)
			}
		}
	}
	for _, lang := range []string{"en", "zh-Hant"} {
		reviewed := map[string]string{}
		for key, value := range words[lang] {
			if strings.HasPrefix(key, "transparency.") || key == "codegraphView.sessionInstructions" {
				reviewed[key] = value
			}
		}
		encoded, err := json.Marshal(reviewed)
		if err != nil {
			t.Fatal(err)
		}
		if digest(encoded) != catalog.CopyChecks[lang] {
			t.Errorf("%s transparency copy differs from its review receipt; verify both languages and refresh", lang)
		}
	}
}

func TestTransparencyDiscoversNativeInjectionAndIndirectResponses(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"internal/sample", "cmd"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"acp.go":       `package sample; const prompt = "session/prompt"`,
		"native.go":    `package sample; const response = "injectSteps"`,
		"indirect.go":  `package sample; func invoke(){ owner.PreInvocationResponse(ctx,binding) }`,
		"unrelated.go": `package sample; const event = "PreInvocation" // injectSteps is only mentioned in a comment`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, "internal/sample", name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got := transparencyInjectionSources(t, root)
	want := []string{"internal/sample/acp.go", "internal/sample/indirect.go", "internal/sample/native.go"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("native instruction sources=%v, want %v", got, want)
	}
}
