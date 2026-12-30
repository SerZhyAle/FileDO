package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type thinVerbRow struct {
	token             string
	subverb           string
	canonical         string
	targetFirst       bool
	checkReadTextSize bool
}

type thinFlagRule struct {
	flag             string
	matchValuePrefix bool
}

type parsedThinHeader struct {
	readTextMaxBytes uint64
	verbs            []thinVerbRow
	allowedWrappers  []string
	disallowedFlags  []thinFlagRule
	stdinFlags       []thinFlagRule
}

type catalogParityFile struct {
	Commands []struct {
		Name    string            `json:"name"`
		Aliases []json.RawMessage `json:"aliases"`
	} `json:"commands"`
}

func parseThinVerbsHeader(t *testing.T, src string) parsedThinHeader {
	t.Helper()
	var out parsedThinHeader

	maxRe := regexp.MustCompile(`inline\s+constexpr\s+std::uint64_t\s+kReadTextFastPathMaxBytes\s*=\s*(\d+)ULL\s*;`)
	m := maxRe.FindStringSubmatch(src)
	if m == nil {
		t.Fatal("thin_verbs_gen.h missing kReadTextFastPathMaxBytes")
	}
	v, err := strconv.ParseUint(m[1], 10, 64)
	if err != nil {
		t.Fatalf("parse kReadTextFastPathMaxBytes %q: %v", m[1], err)
	}
	out.readTextMaxBytes = v

	verbBlock := extractCppArrayBlock(t, src, "kEligibleVerbs")
	verbRowRe := regexp.MustCompile(`\{\s*"([^"]*)"\s*,\s*"([^"]*)"\s*,\s*"([^"]*)"\s*,\s*(true|false)\s*,\s*(true|false)\s*\}`)
	for _, rm := range verbRowRe.FindAllStringSubmatch(verbBlock, -1) {
		out.verbs = append(out.verbs, thinVerbRow{
			token:             rm[1],
			subverb:           rm[2],
			canonical:         rm[3],
			targetFirst:       rm[4] == "true",
			checkReadTextSize: rm[5] == "true",
		})
	}
	if len(out.verbs) == 0 {
		t.Fatal("thin_verbs_gen.h kEligibleVerbs parsed empty")
	}

	wrapperBlock := extractCppArrayBlock(t, src, "kAllowedWrapperFlags")
	strRe := regexp.MustCompile(`"([^"]*)"`)
	for _, sm := range strRe.FindAllStringSubmatch(wrapperBlock, -1) {
		out.allowedWrappers = append(out.allowedWrappers, sm[1])
	}
	if len(out.allowedWrappers) == 0 {
		t.Fatal("thin_verbs_gen.h kAllowedWrapperFlags parsed empty")
	}

	out.disallowedFlags = parseThinFlagRules(t, extractCppArrayBlock(t, src, "kDisallowedFlags"), "kDisallowedFlags")
	out.stdinFlags = parseThinFlagRules(t, extractCppArrayBlock(t, src, "kStdinFlags"), "kStdinFlags")
	return out
}

func extractCppArrayBlock(t *testing.T, src, name string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)\b` + regexp.QuoteMeta(name) + `\[\]\s*=\s*\{(.*?)\};`)
	m := re.FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("thin_verbs_gen.h missing array %s", name)
	}
	return m[1]
}

func parseThinFlagRules(t *testing.T, block, name string) []thinFlagRule {
	t.Helper()
	re := regexp.MustCompile(`\{\s*"([^"]*)"\s*,\s*(true|false)\s*\}`)
	var rules []thinFlagRule
	for _, m := range re.FindAllStringSubmatch(block, -1) {
		rules = append(rules, thinFlagRule{flag: m[1], matchValuePrefix: m[2] == "true"})
	}
	if len(rules) == 0 {
		t.Fatalf("thin_verbs_gen.h %s parsed empty", name)
	}
	return rules
}

func loadCatalogAliases(t *testing.T, root string) map[string]map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "catalog", "commands.json"))
	if err != nil {
		t.Fatalf("read catalog/commands.json: %v", err)
	}
	var cat catalogParityFile
	if err := json.Unmarshal(raw, &cat); err != nil {
		t.Fatalf("parse catalog/commands.json: %v", err)
	}
	out := make(map[string]map[string]bool, len(cat.Commands))
	for _, cmd := range cat.Commands {
		aliases := make(map[string]bool)
		for _, rawAlias := range cmd.Aliases {
			var s string
			if err := json.Unmarshal(rawAlias, &s); err == nil && s != "" && !strings.HasPrefix(s, "-") {
				aliases[strings.ToLower(s)] = true
				continue
			}
			var obj struct {
				Spelling string `json:"spelling"`
			}
			if err := json.Unmarshal(rawAlias, &obj); err == nil && obj.Spelling != "" && !strings.HasPrefix(obj.Spelling, "-") {
				aliases[strings.ToLower(obj.Spelling)] = true
			}
		}
		out[cmd.Name] = aliases
	}
	return out
}

func TestThinVerbsParity(t *testing.T) {
	root := repoRoot(t)
	thinDir := filepath.Join(root, "thinclient")

	entries, err := os.ReadDir(thinDir)
	if err != nil {
		t.Fatalf("read thinclient dir: %v", err)
	}
	for _, e := range entries {
		low := strings.ToLower(e.Name())
		if strings.Contains(low, "secret") || strings.Contains(low, "token") {
			t.Errorf("thinclient filename %q must not contain 'secret' or 'token' (.gitignore guard)", e.Name())
		}
	}

	headerBytes, err := os.ReadFile(filepath.Join(thinDir, "thin_verbs_gen.h"))
	if err != nil {
		t.Fatalf("read thinclient/thin_verbs_gen.h: %v", err)
	}
	h := parseThinVerbsHeader(t, string(headerBytes))

	if h.readTextMaxBytes != uint64(sessionMaxFile) {
		t.Errorf("kReadTextFastPathMaxBytes = %d, want sessionMaxFile = %d", h.readTextMaxBytes, sessionMaxFile)
	}

	// Ordering, uniqueness, and disjointness of generated tables.
	verbSet := make(map[string]thinVerbRow, len(h.verbs))
	for i, row := range h.verbs {
		key := row.token + "\x00" + row.subverb
		if i > 0 {
			prevKey := h.verbs[i-1].token + "\x00" + h.verbs[i-1].subverb
			if prevKey >= key {
				t.Errorf("kEligibleVerbs not strictly sorted at index %d: %q >= %q", i, prevKey, key)
			}
		}
		if _, dup := verbSet[key]; dup {
			t.Errorf("kEligibleVerbs duplicate entry (%q, %q)", row.token, row.subverb)
		}
		verbSet[key] = row
	}

	allowedSet := make(map[string]bool, len(h.allowedWrappers))
	for i, f := range h.allowedWrappers {
		if i > 0 && h.allowedWrappers[i-1] >= f {
			t.Errorf("kAllowedWrapperFlags not strictly sorted at index %d: %q >= %q", i, h.allowedWrappers[i-1], f)
		}
		allowedSet[f] = true
	}

	disallowedMap := make(map[string]thinFlagRule, len(h.disallowedFlags))
	for i, r := range h.disallowedFlags {
		if i > 0 && h.disallowedFlags[i-1].flag >= r.flag {
			t.Errorf("kDisallowedFlags not strictly sorted at index %d: %q >= %q", i, h.disallowedFlags[i-1].flag, r.flag)
		}
		if allowedSet[r.flag] {
			t.Errorf("flag %q appears in both kAllowedWrapperFlags and kDisallowedFlags", r.flag)
		}
		disallowedMap[r.flag] = r
	}

	stdinMap := make(map[string]thinFlagRule, len(h.stdinFlags))
	for i, r := range h.stdinFlags {
		if i > 0 && h.stdinFlags[i-1].flag >= r.flag {
			t.Errorf("kStdinFlags not strictly sorted at index %d: %q >= %q", i, h.stdinFlags[i-1].flag, r.flag)
		}
		if allowedSet[r.flag] {
			t.Errorf("flag %q appears in both kAllowedWrapperFlags and kStdinFlags", r.flag)
		}
		stdinMap[r.flag] = r
	}

	// Catalog parity.
	catalog := loadCatalogAliases(t, root)
	for _, row := range h.verbs {
		aliases, ok := catalog[row.canonical]
		if !ok {
			t.Errorf("kEligibleVerbs canonical %q missing from catalog/commands.json", row.canonical)
			continue
		}
		if row.subverb != "" {
			wantCanonical := row.token + " " + row.subverb
			if row.canonical != wantCanonical {
				t.Errorf("kEligibleVerbs subcommand (%q, %q) has canonical %q, want %q", row.token, row.subverb, row.canonical, wantCanonical)
			}
		} else {
			if row.token != strings.ToLower(row.canonical) && !aliases[row.token] {
				t.Errorf("kEligibleVerbs token %q is neither canonical %q nor a catalog alias", row.token, row.canonical)
			}
		}
		if wantCheck := (row.canonical == "read-text"); row.checkReadTextSize != wantCheck {
			t.Errorf("kEligibleVerbs (%q, %q) checkReadTextSize=%v, want %v", row.token, row.subverb, row.checkReadTextSize, wantCheck)
		}
		if wantTargetFirst := (row.canonical == "info"); row.targetFirst != wantTargetFirst {
			t.Errorf("kEligibleVerbs (%q, %q) targetFirst=%v, want %v", row.token, row.subverb, row.targetFirst, wantTargetFirst)
		}
	}

	// Parse engine_serve.go to check bidirectional parity with tryInProcess and stripInProcessWrapperFlags.
	fset := token.NewFileSet()
	enginePath := filepath.Join(root, "cmd", "filedo", "engine_serve.go")
	engineFile, err := parser.ParseFile(fset, enginePath, nil, 0)
	if err != nil {
		t.Fatalf("parse engine_serve.go: %v", err)
	}

	tryFn := findFuncDecl(t, engineFile, "tryInProcess")
	sawFindTextCheck, caseLiterals, sawQueryProcesses, sawSessionInfo := inspectTryInProcess(t, tryFn)
	if !sawFindTextCheck {
		t.Fatal("tryInProcess no longer contains contains(list_of_flags_for_find_text, verb)")
	}
	if !sawQueryProcesses {
		t.Fatal("tryInProcess query branch no longer checks \"processes\"")
	}
	if !sawSessionInfo {
		t.Fatal("tryInProcess no longer falls through to sessionInfo")
	}

	// Every catalog-declared spelling of find-text must exist in both list_of_flags_for_find_text and kEligibleVerbs.
	expectedVerbs := make(map[string]bool)
	findTextAliases, ok := catalog["find-text"]
	if !ok {
		t.Fatal("catalog/commands.json missing find-text")
	}
	findSpellings := []string{"find-text"}
	for a := range findTextAliases {
		findSpellings = append(findSpellings, a)
	}
	for _, s := range findSpellings {
		if !slices.Contains(list_of_flags_for_find_text, s) {
			t.Errorf("catalog find-text spelling %q missing from list_of_flags_for_find_text", s)
		}
		expectedVerbs[s+"\x00"] = true
	}

	for _, lit := range caseLiterals {
		switch lit {
		case "query":
			expectedVerbs["query\x00processes"] = true
		case "archive":
			expectedVerbs["archive\x00extract"] = true
		default:
			expectedVerbs[lit+"\x00"] = true
		}
	}
	expectedVerbs["info\x00"] = true

	for key := range expectedVerbs {
		if _, ok := verbSet[key]; !ok {
			parts := strings.SplitN(key, "\x00", 2)
			t.Errorf("tryInProcess verb (%q, %q) missing from thin_verbs_gen.h kEligibleVerbs", parts[0], parts[1])
		}
	}
	for key, row := range verbSet {
		if !expectedVerbs[key] {
			t.Errorf("thin_verbs_gen.h kEligibleVerbs has unexpected entry (%q, %q) (canonical %q) not matched by tryInProcess", row.token, row.subverb, row.canonical)
		}
	}

	// Allowed wrapper flags must all be stripped by stripInProcessWrapperFlags.
	for _, f := range h.allowedWrappers {
		rest, ok := stripInProcessWrapperFlags([]string{f, "exists", "x"})
		if !ok || !slices.Equal(rest, []string{"exists", "x"}) {
			t.Errorf("stripInProcessWrapperFlags([%q, exists, x]) = (%v, %v), want ([exists x], true)", f, rest, ok)
		}
	}

	// Disallowed flags extracted from stripInProcessWrapperFlags must be present and rejected live.
	stripFn := findFuncDecl(t, engineFile, "stripInProcessWrapperFlags")
	exactRejects, prefixRejects := inspectStripRejectFlags(t, stripFn)
	if len(exactRejects) == 0 && len(prefixRejects) == 0 {
		t.Fatal("failed to extract any rejected flags from stripInProcessWrapperFlags")
	}
	for _, flag := range exactRejects {
		if _, ok := disallowedMap[flag]; !ok {
			t.Errorf("stripInProcessWrapperFlags rejects %q, missing from thin_verbs_gen.h kDisallowedFlags", flag)
		}
		if _, ok := stripInProcessWrapperFlags([]string{flag, "exists", "x"}); ok {
			t.Errorf("stripInProcessWrapperFlags([%q, exists, x]) returned ok=true, want false", flag)
		}
	}
	for _, pref := range prefixRejects {
		if pref == "--json=" {
			if _, ok := disallowedMap["--json=false"]; !ok {
				t.Errorf("stripInProcessWrapperFlags checks prefix %q, expected --json=false in kDisallowedFlags", pref)
			}
			if _, ok := stripInProcessWrapperFlags([]string{"--json=invalid", "exists", "x"}); ok {
				t.Error("stripInProcessWrapperFlags([--json=invalid, exists, x]) returned ok=true, want false")
			}
			continue
		}
		base := strings.TrimSuffix(pref, "=")
		rule, ok := disallowedMap[base]
		if !ok {
			t.Errorf("stripInProcessWrapperFlags rejects prefix %q, missing %q from thin_verbs_gen.h kDisallowedFlags", pref, base)
		} else if !rule.matchValuePrefix {
			t.Errorf("kDisallowedFlags entry %q has matchValuePrefix=false, want true (stripInProcessWrapperFlags checks HasPrefix %q)", base, pref)
		}
		if _, ok := stripInProcessWrapperFlags([]string{pref + "x", "exists", "x"}); ok {
			t.Errorf("stripInProcessWrapperFlags([%sx, exists, x]) returned ok=true, want false", pref)
		}
	}

	for _, reqStdin := range []string{"--stdin", "-stdin", "--ranges-stdin", "-ranges-stdin"} {
		if _, ok := stdinMap[reqStdin]; !ok {
			t.Errorf("kStdinFlags missing required stdin-consuming flag %q", reqStdin)
		}
	}
}

func findFuncDecl(t *testing.T, file *ast.File, name string) *ast.FuncDecl {
	t.Helper()
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == name {
			return fn
		}
	}
	t.Fatalf("function %s not found in engine_serve.go", name)
	return nil
}

func inspectTryInProcess(t *testing.T, fn *ast.FuncDecl) (sawFindText bool, caseLits []string, sawQueryProcesses bool, sawSessionInfo bool) {
	t.Helper()
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if ident, ok := x.Fun.(*ast.Ident); ok && ident.Name == "contains" && len(x.Args) == 2 {
				if arg0, ok := x.Args[0].(*ast.Ident); ok && arg0.Name == "list_of_flags_for_find_text" {
					sawFindText = true
				}
			}
			if ident, ok := x.Fun.(*ast.Ident); ok && ident.Name == "engineSessionCall" && len(x.Args) >= 3 {
				if fnArg, ok := x.Args[2].(*ast.Ident); ok && fnArg.Name == "sessionInfo" {
					sawSessionInfo = true
				}
			}
		case *ast.SwitchStmt:
			if tag, ok := x.Tag.(*ast.Ident); ok && tag.Name == "verb" {
				for _, stmt := range x.Body.List {
					cc, ok := stmt.(*ast.CaseClause)
					if !ok {
						continue
					}
					for _, expr := range cc.List {
						lit, ok := expr.(*ast.BasicLit)
						if !ok || lit.Kind != token.STRING {
							continue
						}
						val, err := strconv.Unquote(lit.Value)
						if err != nil {
							t.Fatalf("unquote case literal %s: %v", lit.Value, err)
						}
						caseLits = append(caseLits, val)
						if val == "query" {
							for _, qs := range cc.Body {
								ast.Inspect(qs, func(qn ast.Node) bool {
									if ql, ok := qn.(*ast.BasicLit); ok && ql.Kind == token.STRING && ql.Value == `"processes"` {
										sawQueryProcesses = true
									}
									return true
								})
							}
						}
					}
				}
			}
		}
		return true
	})
	return sawFindText, caseLits, sawQueryProcesses, sawSessionInfo
}

func inspectStripRejectFlags(t *testing.T, fn *ast.FuncDecl) (exact, prefixes []string) {
	t.Helper()
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		cc, ok := n.(*ast.CaseClause)
		if !ok || len(cc.Body) != 1 {
			return true
		}
		ret, ok := cc.Body[0].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 2 {
			return true
		}
		if id, ok := ret.Results[1].(*ast.Ident); !ok || id.Name != "false" {
			return true
		}
		for _, expr := range cc.List {
			ast.Inspect(expr, func(en ast.Node) bool {
				switch node := en.(type) {
				case *ast.BinaryExpr:
					if node.Op == token.EQL {
						if id, ok := node.X.(*ast.Ident); ok && id.Name == "low" {
							if lit, ok := node.Y.(*ast.BasicLit); ok && lit.Kind == token.STRING {
								if val, err := strconv.Unquote(lit.Value); err == nil {
									exact = append(exact, val)
								}
							}
						}
					}
				case *ast.CallExpr:
					sel, ok := node.Fun.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "HasPrefix" || len(node.Args) != 2 {
						return true
					}
					if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "strings" {
						return true
					}
					if arg0, ok := node.Args[0].(*ast.Ident); !ok || arg0.Name != "low" {
						return true
					}
					if lit, ok := node.Args[1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if val, err := strconv.Unquote(lit.Value); err == nil {
							prefixes = append(prefixes, val)
						}
					}
				}
				return true
			})
		}
		return false
	})
	return exact, prefixes
}
