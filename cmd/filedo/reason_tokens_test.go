package main

// FILEDO-1314: every reason token written in the source is listed once in
// catalog/commands.json (reasonCatalog). The test reads the sources only, uses
// the standard library alone and runs by itself:
//
//	go test ./cmd/filedo/reason_tokens_test.go

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var (
	reasonTokenShape = regexp.MustCompile(`^[a-z][a-z0-9]*([-_][a-z0-9]+)*$`)
	// Names that hold a reason token: ...reason..., the vdisk "why" words and
	// the backup left-out words.
	reasonHolder = regexp.MustCompile(`(?i:reason)|^vdWhy|^LeftOut`)
)

// reasonCarriers are calls whose argument at the given index is a reason token.
var reasonCarriers = map[string]int{
	"runDefect":  0, // the finding type becomes the reason of a "defect" answer
	"withReason": 1,
	"refuse":     2, // appcmd: refuse(status, exit, reason, message)
}

// isReasonName tells whether a name holds a reason token. The Windows thread wait
// reason ("executive", "suspended") is a fact of a thread, not a FileDO answer.
func isReasonName(name string) bool {
	return reasonHolder.MatchString(name) && !strings.Contains(name, "WaitReason")
}

func exprName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.IndexExpr:
		if s, ok := stringLit(x.Index); ok {
			return s
		}
		return exprName(x.X)
	case *ast.BasicLit:
		s, _ := stringLit(x)
		return s
	}
	return ""
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// sourceReasonTokens returns every reason token of the product sources with the
// first place it was seen at.
func sourceReasonTokens(t *testing.T, root string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	found := map[string]string{}
	var files []*ast.File
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "temp", "PLAN", "vendor", "node_modules", "bin", "obj":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		files = append(files, file)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	add := func(e ast.Expr) {
		if s, ok := stringLit(e); ok && reasonTokenShape.MatchString(s) {
			if _, seen := found[s]; !seen {
				p := fset.Position(e.Pos())
				rel, _ := filepath.Rel(root, p.Filename)
				found[s] = filepath.ToSlash(rel) + ":" + strconv.Itoa(p.Line)
			}
		}
	}
	holds := func(e ast.Expr) bool { return isReasonName(exprName(e)) }
	takes, gives := reasonFlows(files, holds)

	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.ValueSpec:
				for i, name := range x.Names {
					if i < len(x.Values) && isReasonName(name.Name) {
						add(x.Values[i])
					}
				}
			case *ast.AssignStmt:
				for i, lhs := range x.Lhs {
					if i < len(x.Rhs) && holds(lhs) {
						add(x.Rhs[i])
					}
				}
			case *ast.KeyValueExpr:
				if holds(x.Key) {
					add(x.Value)
				}
			case *ast.BinaryExpr:
				if (x.Op == token.EQL || x.Op == token.NEQ) && holds(x.X) {
					add(x.Y)
				}
			case *ast.CallExpr:
				if i, ok := reasonCarriers[exprName(x.Fun)]; ok && i < len(x.Args) {
					add(x.Args[i])
				}
				for i := range takes[exprName(x.Fun)] {
					if i < len(x.Args) {
						add(x.Args[i])
					}
				}
			case *ast.FuncDecl:
				// A function whose result lands in a reason name returns tokens.
				if results := gives[x.Name.Name]; x.Body != nil && results != nil {
					ast.Inspect(x.Body, func(m ast.Node) bool {
						if ret, ok := m.(*ast.ReturnStmt); ok {
							for i := range results {
								if i < len(ret.Results) {
									add(ret.Results[i])
								}
							}
						}
						return true
					})
				}
				// A function named after the reason returns tokens.
				if x.Body != nil && isReasonName(x.Name.Name) {
					ast.Inspect(x.Body, func(m ast.Node) bool {
						if ret, ok := m.(*ast.ReturnStmt); ok {
							// (status, reason): the last result is the reason.
							if len(ret.Results) > 0 {
								add(ret.Results[len(ret.Results)-1])
							}
						}
						return true
					})
				}
			}
			return true
		})
	}
	return found
}

// reasonFlows finds, by function name, the parameters that receive a reason token
// (they are named after it) and the results that are assigned to a reason name.
func reasonFlows(files []*ast.File, holds func(ast.Expr) bool) (takes, gives map[string]map[int]bool) {
	takes, gives = map[string]map[int]bool{}, map[string]map[int]bool{}
	mark := func(m map[string]map[int]bool, name string, i int) {
		if m[name] == nil {
			m[name] = map[int]bool{}
		}
		m[name][i] = true
	}
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				i := 0
				for _, field := range x.Type.Params.List {
					for _, name := range field.Names {
						if isReasonName(name.Name) {
							mark(takes, x.Name.Name, i)
						}
						i++
					}
				}
			case *ast.AssignStmt:
				if len(x.Rhs) != 1 {
					return true
				}
				if call, ok := x.Rhs[0].(*ast.CallExpr); ok {
					for i, lhs := range x.Lhs {
						if holds(lhs) {
							mark(gives, exprName(call.Fun), i)
						}
					}
				}
			}
			return true
		})
	}
	return takes, gives
}

func TestEveryReasonTokenIsListed(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repository root not found from the test directory: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "catalog", "commands.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cat struct {
		ReasonCatalog []struct {
			Token   string `json:"token"`
			Meaning string `json:"meaning"`
		} `json:"reasonCatalog"`
	}
	if err := json.Unmarshal(raw, &cat); err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	previous := ""
	for _, r := range cat.ReasonCatalog {
		if !reasonTokenShape.MatchString(r.Token) || !strings.HasSuffix(r.Meaning, ".") {
			t.Errorf("reasonCatalog entry %q needs a token and one sentence ending in a period", r.Token)
		}
		if r.Token <= previous {
			t.Errorf("reasonCatalog is not sorted or repeats a token at %q", r.Token)
		}
		previous = r.Token
		listed[r.Token] = true
	}

	found := sourceReasonTokens(t, root)
	// The scanner itself: one token per way of writing it.
	for _, want := range []string{"bad-argument", "fake-capacity", "volume-full", "not-running", "io-error", "within-age",
		// a parameter named reason, and a result assigned to a reason name
		"already_exists", "destination_exists"} {
		if found[want] == "" {
			t.Errorf("the source scan no longer finds %q", want)
		}
	}
	var missing []string
	for tok, at := range found {
		if !listed[tok] {
			missing = append(missing, tok+" ("+at+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("%d reason tokens are not in catalog/commands.json reasonCatalog:\n%s", len(missing), strings.Join(missing, "\n"))
	}
}
