//go:build windows

package privops

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func scratchPolicyKey(t *testing.T) (string, PolicySource) {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatal(err)
	}
	subKey := fmt.Sprintf(`Software\FileDO_Test_PrivOps_%d_%s`, os.Getpid(), hex.EncodeToString(buf[:]))
	t.Cleanup(func() {
		deleteTree(registry.CURRENT_USER, subKey)
	})
	return subKey, PolicySource{
		Hive:   registry.CURRENT_USER,
		SubKey: subKey,
	}
}

func deleteTree(hive registry.Key, path string) {
	k, err := registry.OpenKey(hive, path, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err == nil {
		names, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, n := range names {
			deleteTree(hive, path+`\`+n)
		}
	}
	_ = registry.DeleteKey(hive, path)
}

func mustCreateKey(t *testing.T, hive registry.Key, path string) registry.Key {
	t.Helper()
	k, _, err := registry.CreateKey(hive, path, registry.SET_VALUE|registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		t.Fatalf("CreateKey(%s): %v", path, err)
	}
	t.Cleanup(func() { _ = k.Close() })
	return k
}

func TestPolicyDefaultsAllOffAndPerSIDIsolation(t *testing.T) {
	subKey, src := scratchPolicyKey(t)
	sidA := "S-1-5-21-1000-2000-3000-1001"
	sidB := "S-1-5-21-1000-2000-3000-1002"

	// Absent policy key -> all 6 switches read as OFF.
	p := src.ReadUser(sidA)
	if p.AnyEnabled() {
		t.Fatalf("expected all switches off when key absent, got %+v", p.Categories)
	}
	for _, c := range AllCategories() {
		if _, err := src.CheckCategory(sidA, c); err == nil {
			t.Errorf("CheckCategory(%s) succeeded when absent, want refusal", c)
		} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalSwitchedOff || !strings.Contains(re.Error(), sidA) {
			t.Errorf("CheckCategory(%s) unexpected refusal: %v", c, err)
		}
	}

	// Turn on only services for sidA; write non-1 DWORD / wrong type for others.
	kA := mustCreateKey(t, registry.CURRENT_USER, subKey+`\Users\`+sidA)
	if err := kA.SetDWordValue("CategoryServices", 1); err != nil {
		t.Fatal(err)
	}
	if err := kA.SetDWordValue("CategoryEnv", 2); err != nil {
		t.Fatal(err)
	}
	if err := kA.SetStringValue("CategoryFirewall", "1"); err != nil {
		t.Fatal(err)
	}
	if err := kA.SetQWordValue("CategoryHosts", 1); err != nil {
		t.Fatal(err)
	}

	pA := src.ReadUser(sidA)
	if !pA.CategoryEnabled(CategoryServices) {
		t.Fatalf("expected services ON for sidA")
	}
	for _, offCat := range []Category{CategoryEnv, CategoryFirewall, CategoryHosts, CategoryInstaller, CategoryElevatedRun} {
		if pA.CategoryEnabled(offCat) {
			t.Errorf("expected %s OFF for sidA (non-1/wrong-type/absent)", offCat)
		}
	}

	// sidB must remain completely isolated and OFF.
	pB := src.ReadUser(sidB)
	if pB.AnyEnabled() {
		t.Fatalf("expected sidB all OFF, got %+v", pB.Categories)
	}

	// Invalid SID fails closed even if key existed.
	if src.ReadUser(`S-1-5-21\..\1001`).AnyEnabled() {
		t.Fatalf("expected invalid SID to fail closed")
	}

	// Master NoAdminQueries overrides per-SID switches.
	masterOff := src
	masterOff.NoAdminQueries = true
	if masterOff.ReadUser(sidA).CategoryEnabled(CategoryServices) {
		t.Fatalf("expected NoAdminQueries=true to disable services")
	}
	if _, err := masterOff.CheckCategory(sidA, CategoryServices); err == nil {
		t.Fatalf("expected CheckCategory refusal when NoAdminQueries=true")
	} else if re, ok := AsRefusal(err); !ok || re.SwitchName != "NoAdminQueries" {
		t.Fatalf("expected NoAdminQueries refusal, got %v", err)
	}
}

func TestPolicyElevatedAllowListParsing(t *testing.T) {
	subKey, src := scratchPolicyKey(t)
	sid := "S-1-5-21-1000-2000-3000-1005"
	shaUpper := strings.Repeat("A1", 32)

	base := subKey + `\Users\` + sid + `\ElevatedAllowList`
	good := mustCreateKey(t, registry.CURRENT_USER, base+`\beta-tool`)
	if err := good.SetStringValue("Program", `C:\Tools\beta.exe`); err != nil {
		t.Fatal(err)
	}
	if err := good.SetStringValue("SHA256", shaUpper); err != nil {
		t.Fatal(err)
	}
	if err := good.SetStringsValue("Folders", []string{`C:\Work\one`, `C:\Work\two`}); err != nil {
		t.Fatal(err)
	}
	if err := good.SetDWordValue("TimeoutSeconds", 9999); err != nil {
		t.Fatal(err)
	}

	def := mustCreateKey(t, registry.CURRENT_USER, base+`\alpha-tool`)
	if err := def.SetStringValue("Program", `C:\Tools\alpha.exe`); err != nil {
		t.Fatal(err)
	}

	noArgs := mustCreateKey(t, registry.CURRENT_USER, base+`\gamma-tool`)
	if err := noArgs.SetStringValue("Program", `C:\Tools\gamma.exe`); err != nil {
		t.Fatal(err)
	}
	if err := noArgs.SetDWordValue("AllowArgs", 0); err != nil {
		t.Fatal(err)
	}

	// Malformed entries must be skipped fail-closed.
	badSHA := mustCreateKey(t, registry.CURRENT_USER, base+`\bad-sha`)
	_ = badSHA.SetStringValue("Program", `C:\Tools\bad.exe`)
	_ = badSHA.SetStringValue("SHA256", "not-hex")

	badPath := mustCreateKey(t, registry.CURRENT_USER, base+`\bad-path`)
	_ = badPath.SetStringValue("Program", `\\server\share\bad.exe`)

	badFolder := mustCreateKey(t, registry.CURRENT_USER, base+`\bad-folder`)
	_ = badFolder.SetStringValue("Program", `C:\Tools\bad2.exe`)
	_ = badFolder.SetStringsValue("Folders", []string{`C:\Work\..\escape`})

	badType := mustCreateKey(t, registry.CURRENT_USER, base+`\bad-type`)
	_ = badType.SetStringValue("Program", `C:\Tools\bad3.exe`)
	_ = badType.SetDWordValue("SHA256", 1)

	p := src.ReadUser(sid)
	if len(p.ElevatedAllowList) != 3 {
		t.Fatalf("expected 3 valid entries, got %d: %+v", len(p.ElevatedAllowList), p.ElevatedAllowList)
	}
	if p.ElevatedAllowList[0].Name != "alpha-tool" || !p.ElevatedAllowList[0].AllowArgs {
		t.Errorf("alpha-tool = %+v, want AllowArgs=true default", p.ElevatedAllowList[0])
	}
	beta := p.ElevatedAllowList[1]
	if beta.Name != "beta-tool" || beta.SHA256 != strings.ToLower(shaUpper) || len(beta.Folders) != 2 || beta.TimeoutSeconds != MaxElevatedTimeoutSeconds {
		t.Errorf("beta-tool = %+v, unexpected fields", beta)
	}
	if p.ElevatedAllowList[2].Name != "gamma-tool" || p.ElevatedAllowList[2].AllowArgs {
		t.Errorf("gamma-tool = %+v, want AllowArgs=false", p.ElevatedAllowList[2])
	}
}

func TestDefaultPolicySourceAndZeroRegistryWrites(t *testing.T) {
	def := DefaultPolicySource(false)
	if def.Hive != registry.LOCAL_MACHINE || def.SubKey != `Software\FileDO\PrivilegedOps` {
		t.Fatalf("unexpected default source: %+v", def)
	}

	forbiddenAll := map[string]bool{
		"CreateKey":            true,
		"DeleteKey":            true,
		"DeleteValue":          true,
		"SetBinaryValue":       true,
		"SetDWordValue":        true,
		"SetExpandStringValue": true,
		"SetQWordValue":        true,
		"SetStringValue":       true,
		"SetStringsValue":      true,
	}
	forbiddenInEnv := map[string]bool{
		"CreateKey":       true,
		"DeleteKey":       true,
		"SetBinaryValue":  true,
		"SetDWordValue":   true,
		"SetQWordValue":   true,
		"SetStringsValue": true,
	}
	forbiddenPolicyRefs := map[string]bool{
		"DefaultPolicyHive":    true,
		"DefaultPolicyKeyPath": true,
		"PolicyKeyPathDisplay": true,
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Clean(name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		if name == "env_windows.go" {
			ast.Inspect(file, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.SelectorExpr:
					if forbiddenInEnv[node.Sel.Name] {
						t.Errorf("%s calls forbidden registry method %s", name, node.Sel.Name)
					}
					if forbiddenPolicyRefs[node.Sel.Name] {
						t.Errorf("%s references forbidden policy symbol %s", name, node.Sel.Name)
					}
				case *ast.Ident:
					if forbiddenPolicyRefs[node.Name] {
						t.Errorf("%s references forbidden policy symbol %s", name, node.Name)
					}
				case *ast.BasicLit:
					if node.Kind == token.STRING && strings.Contains(node.Value, "PrivilegedOps") {
						t.Errorf("%s contains forbidden policy key string literal %s", name, node.Value)
					}
				}
				return true
			})
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if forbiddenAll[sel.Sel.Name] {
				t.Errorf("%s calls forbidden registry write method %s", name, sel.Sel.Name)
			}
			return true
		})
	}
}
