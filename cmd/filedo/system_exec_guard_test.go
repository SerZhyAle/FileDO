package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoBareWindowsExecCommands ensures non-test Go code in the main module
// never starts Windows system programs by bare name via exec.Command or
// exec.CommandContext. Programs must be resolved from windows.GetSystemDirectory()
// so a planted binary earlier on PATH or in the current folder is never run.
func TestNoBareWindowsExecCommands(t *testing.T) {
	bareWindowsPrograms := map[string]bool{
		"cmd":        true,
		"cmd.exe":    true,
		"powershell": true,
		"powershell.exe": true,
		"chkdsk":     true,
		"chkdsk.exe": true,
		"format":     true,
		"format.com": true,
		"format.exe": true,
		"schtasks":   true,
		"schtasks.exe": true,
		"wevtutil":   true,
		"wevtutil.exe": true,
		"diskpart":   true,
		"diskpart.exe": true,
		"net":        true,
		"net.exe":    true,
		"sc":         true,
		"sc.exe":     true,
		"reg":        true,
		"reg.exe":    true,
		"icacls":     true,
		"icacls.exe": true,
		"robocopy":   true,
		"robocopy.exe": true,
	}

	allowList := map[string]bool{}

	repoRoot := filepath.Join("..", "..")
	fset := token.NewFileSet()

	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "temp" || name == "PLAN" || name == "tests" || name == "vendor" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(repoRoot, path)
		rel = filepath.ToSlash(rel)
		if allowList[rel] {
			return nil
		}

		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return nil
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok || ident.Name != "exec" {
				return true
			}
			argIdx := -1
			switch sel.Sel.Name {
			case "Command":
				argIdx = 0
			case "CommandContext":
				argIdx = 1
			default:
				return true
			}
			if len(call.Args) <= argIdx {
				return true
			}
			lit, ok := call.Args[argIdx].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			prog, unqErr := strconv.Unquote(lit.Value)
			if unqErr != nil {
				return true
			}
			if bareWindowsPrograms[strings.ToLower(prog)] {
				pos := fset.Position(call.Pos())
				t.Errorf("%s:%d: bare Windows program %q passed to exec.%s; resolve from windows.GetSystemDirectory()", rel, pos.Line, prog, sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk failed: %v", err)
	}
}
