//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFindTextTypes_AllBuiltInPresetsAndAliases(t *testing.T) {
	cases := []struct {
		typeName string
		match    []string
		miss     []string
	}{
		{"go", []string{"main.go", "MAIN.GO"}, []string{"go.mod", "main.go.txt"}},
		{"py", []string{"app.py", "types.pyi", "gui.pyw"}, []string{"app.pyc"}},
		{"python", []string{"app.py"}, []string{"app.js"}},
		{"js", []string{"a.js", "a.mjs", "a.cjs", "a.jsx", "App.vue"}, []string{"a.json", "a.ts"}},
		{"ts", []string{"a.ts", "a.mts", "a.cts", "a.tsx"}, []string{"a.jsx", "a.js"}},
		{"jsx", []string{"Comp.jsx"}, []string{"Comp.tsx"}},
		{"tsx", []string{"Comp.tsx"}, []string{"Comp.jsx"}},
		{"rust", []string{"lib.rs"}, []string{"lib.go"}},
		{"rs", []string{"main.rs"}, []string{"main.py"}},
		{"c", []string{"a.c", "a.h", "config.h.in", "a.cats"}, []string{"a.cpp", "a.in"}},
		{"cpp", []string{"a.cpp", "a.cc", "a.cxx", "a.hpp", "a.hh", "a.hxx", "a.inl", "a.ipp", "a.h", "a.hpp.in"}, []string{"a.c", "a.in"}},
		{"h", []string{"a.h", "a.hh", "a.hpp", "a.hxx"}, []string{"a.c"}},
		{"cs", []string{"Program.cs", "script.csx"}, []string{"Program.vb"}},
		{"csharp", []string{"Program.cs"}, []string{"Program.java"}},
		{"vb", []string{"Main.vb", "run.vbs", "mod.bas", "cls.cls"}, []string{"Main.cs"}},
		{"java", []string{"Main.java", "page.jsp", "app.properties"}, []string{"Main.kt"}},
		{"kt", []string{"Main.kt", "build.kts"}, []string{"Main.java"}},
		{"kotlin", []string{"Main.kt"}, []string{"Main.swift"}},
		{"swift", []string{"App.swift"}, []string{"App.kt"}},
		{"rb", []string{"app.rb", "task.rake", "pkg.gemspec", "Gemfile", "Rakefile", "config.ru", ".irbrc"}, []string{"app.py"}},
		{"ruby", []string{"app.rb"}, []string{"app.php"}},
		{"php", []string{"index.php", "view.phtml", "old.php5"}, []string{"index.html"}},
		{"sh", []string{"run.sh", "env.bash", "rc.zsh", "s.ksh", "f.fish", ".bashrc", ".env", "dev.env", ".profile"}, []string{"run.ps1", "my.profile"}},
		{"shell", []string{"run.sh"}, []string{"run.bat"}},
		{"ps", []string{"a.ps1", "a.psm1", "a.psd1", "a.ps1xml"}, []string{"a.sh"}},
		{"ps1", []string{"a.ps1"}, []string{"a.bat"}},
		{"powershell", []string{"a.psd1"}, []string{"a.cmd"}},
		{"bat", []string{"build.bat", "run.cmd"}, []string{"build.ps1"}},
		{"cmd", []string{"run.cmd"}, []string{"run.sh"}},
		{"sql", []string{"schema.sql"}, []string{"schema.json"}},
		{"html", []string{"index.html", "old.htm", "doc.xhtml", "view.ejs"}, []string{"index.xml"}},
		{"css", []string{"site.css", "site.scss"}, []string{"site.sass"}},
		{"scss", []string{"site.scss", "old.sass"}, []string{"site.css"}},
		{"xml", []string{"a.xml", "a.xsd", "a.xsl", "a.xslt", "a.svg", "a.vbproj", "a.csproj", "a.appxmanifest", "a.dtd", "phpunit.xml.dist"}, []string{"a.json", "a.dist"}},
		{"json", []string{"a.json", "a.jsonc", "a.json5", "scan.sarif", "composer.lock"}, []string{"a.yaml"}},
		{"yaml", []string{"a.yaml", "a.yml"}, []string{"a.toml"}},
		{"yml", []string{"a.yaml", "a.yml"}, []string{"a.json"}},
		{"toml", []string{"Cargo.toml", "Cargo.lock"}, []string{"yarn.lock"}},
		{"ini", []string{"app.ini", "app.cfg", "app.conf"}, []string{"app.toml"}},
		{"md", []string{"README.md", "doc.markdown", "a.mdown", "b.mkd", "page.mdx"}, []string{"README.txt"}},
		{"markdown", []string{"README.MD"}, []string{"README.rst"}},
		{"txt", []string{"notes.txt"}, []string{"notes.log"}},
		{"proto", []string{"api.proto"}, []string{"api.json"}},
		{"docker", []string{"Dockerfile", "Dockerfile.dev", "app.dockerfile", "Containerfile", "Containerfile.prod", "my-Dockerfile-old"}, []string{"docker-compose.yml"}},
		{"dockerfile", []string{"Dockerfile"}, []string{"Makefile"}},
		{"make", []string{"Makefile", "Makefile.inc", "GNUmakefile", "makefile", "rules.mk", "win.mak"}, []string{"CMakeLists.txt"}},
		{"cmake", []string{"CMakeLists.txt", "toolchain.cmake"}, []string{"Makefile"}},
		{"gradle", []string{"build.gradle", "build.gradle.kts", "gradlew", "gradlew.bat"}, []string{"pom.xml"}},
		{"wix", []string{"FileDO.wxs", "defs.wxi", "en.wxl"}, []string{"FileDO.xml"}},
		{"xaml", []string{"Main.xaml", "View.axaml"}, []string{"Main.xml"}},
		{"csv", []string{"data.csv"}, []string{"data.txt"}},
		{"log", []string{"app.log"}, []string{"app.txt"}},
	}
	for _, tc := range cases {
		f, err := buildFindTextTypeFilter([]string{tc.typeName})
		if err != nil {
			t.Fatalf("buildFindTextTypeFilter(%q): %v", tc.typeName, err)
		}
		fUpper, err := buildFindTextTypeFilter([]string{strings.ToUpper(tc.typeName)})
		if err != nil {
			t.Fatalf("buildFindTextTypeFilter(%q upper): %v", tc.typeName, err)
		}
		for _, m := range tc.match {
			if !f.matches(m) || !fUpper.matches(m) {
				t.Errorf("type %q did not match %q", tc.typeName, m)
			}
		}
		for _, miss := range tc.miss {
			if f.matches(miss) {
				t.Errorf("type %q unexpectedly matched %q", tc.typeName, miss)
			}
		}
	}
}

func TestFindText_TypeUnionNameIntersectionArchiveAndRefusals(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"main.go":       "needle go main",
		"main_test.go":  "needle go test",
		"script.py":     "needle python",
		"other_test.py": "needle python test",
		"notes.txt":     "needle txt",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	gotFiles := func(ans machineAnswer) []string {
		raw, _ := ans.Data["files"].([]interface{})
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			out = append(out, filepath.Base(item.(string)))
		}
		slices.Sort(out)
		return out
	}

	// Single type aliases (-t, --file-type, -file-type, -type).
	for _, flag := range []string{"--type", "-type", "--file-type", "-file-type", "-t"} {
		ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "needle", flag, "GO", "--files-only", "--json")
		if code != 0 {
			t.Fatalf("%s GO: code=%d raw=%s", flag, code, raw)
		}
		if got, want := gotFiles(ans), []string{"main.go", "main_test.go"}; !slices.Equal(got, want) {
			t.Fatalf("%s GO files=%v want %v", flag, got, want)
		}
	}

	// Multiple --type values union.
	ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "-t", "go", "--file-type", "python", "--files-only", "--json")
	if code != 0 {
		t.Fatalf("union: code=%d raw=%s", code, raw)
	}
	if got, want := gotFiles(ans), []string{"main.go", "main_test.go", "other_test.py", "script.py"}; !slices.Equal(got, want) {
		t.Fatalf("union files=%v want %v", got, want)
	}

	// Combining --type with --name intersects.
	ans, raw, code = runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "-t", "go", "-t", "py", "--name", "*_test.*", "--files-only", "--json")
	if code != 0 {
		t.Fatalf("intersect: code=%d raw=%s", code, raw)
	}
	if got, want := gotFiles(ans), []string{"main_test.go", "other_test.py"}; !slices.Equal(got, want) {
		t.Fatalf("intersect files=%v want %v", got, want)
	}

	// Unknown and empty --type values refuse with exit 10 naming the invalid type and hinting --name <glob>.
	for _, bad := range []string{"bogustype", ""} {
		_, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "--type", bad, "--json")
		if code != 10 {
			t.Fatalf("bad --type %q: code=%d want 10 raw=%s", bad, code, raw)
		}
		if !strings.Contains(raw, "--name <glob>") {
			t.Fatalf("bad --type %q missing --name <glob> hint: %s", bad, raw)
		}
		if bad != "" && !strings.Contains(raw, bad) {
			t.Fatalf("bad --type %q missing invalid type name: %s", bad, raw)
		}
	}

	// Archive --type filtering and --gitignore refusal.
	zipPath := filepath.Join(dir, "bundle.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range []struct{ name, body string }{
		{"src/main.go", "needle archive go"},
		{"src/main_test.go", "needle archive go test"},
		{"src/notes.txt", "needle archive txt"},
		{"other/lib.go", "needle archive other go"},
	} {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code = runJSONDispatch(t, "find-text", zipPath, "--in-archive", "--pattern", "needle", "-t", "go", "--name", "src/*", "--files-only", "--json")
	if code != 0 {
		t.Fatalf("archive type+name: code=%d raw=%s", code, raw)
	}
	rawFiles, _ := ans.Data["files"].([]interface{})
	if len(rawFiles) != 2 || !strings.HasSuffix(rawFiles[0].(string), "!src/main.go") || !strings.HasSuffix(rawFiles[1].(string), "!src/main_test.go") {
		t.Fatalf("archive type+name files=%v raw=%s", rawFiles, raw)
	}

	if _, raw, code = runJSONDispatch(t, "find-text", zipPath, "--in-archive", "--gitignore", "--pattern", "needle", "--json"); code != 10 {
		t.Fatalf("archive + gitignore: code=%d want 10 raw=%s", code, raw)
	}
}
