//go:build windows

package main

import (
	"path"
	"strings"
)

// Built-in file type presets for `find-text --type` (FILEDO-1891). A name ripgrep
// also knows holds at least every pattern of ripgrep 16 (`rg --type-list`), so no
// file is missed in silence; some hold more. The one exception is "*.C" of cpp:
// all patterns are lowercased for Windows, and there it would mean every C file.
var findTextTypeDefs = map[string][]string{
	"go":         {"*.go"},
	"py":         {"*.py", "*.pyi", "*.pyw"},
	"python":     {"*.py", "*.pyi", "*.pyw"},
	"js":         {"*.js", "*.mjs", "*.cjs", "*.jsx", "*.vue"},
	"ts":         {"*.ts", "*.mts", "*.cts", "*.tsx"},
	"jsx":        {"*.jsx"},
	"tsx":        {"*.tsx"},
	"rust":       {"*.rs"},
	"rs":         {"*.rs"},
	"c":          {"*.c", "*.h", "*.c.in", "*.h.in", "*.cats"},
	"cpp":        {"*.cpp", "*.cc", "*.cxx", "*.h", "*.hpp", "*.hh", "*.hxx", "*.inl", "*.ipp", "*.cpp.in", "*.cc.in", "*.cxx.in", "*.h.in", "*.hpp.in", "*.hh.in", "*.hxx.in"},
	"h":          {"*.h", "*.hh", "*.hpp", "*.hxx"},
	"cs":         {"*.cs", "*.csx"},
	"csharp":     {"*.cs", "*.csx"},
	"vb":         {"*.vb", "*.vbs", "*.bas", "*.cls"},
	"java":       {"*.java", "*.jsp", "*.jspx", "*.properties"},
	"kt":         {"*.kt", "*.kts"},
	"kotlin":     {"*.kt", "*.kts"},
	"swift":      {"*.swift"},
	"rb":         {"*.rb", "*.rake", "*.gemspec", "gemfile", "rakefile", "*.rbw", ".irbrc", "config.ru"},
	"ruby":       {"*.rb", "*.rake", "*.gemspec", "gemfile", "rakefile", "*.rbw", ".irbrc", "config.ru"},
	"php":        {"*.php", "*.phtml", "*.php3", "*.php4", "*.php5", "*.php7", "*.php8", "*.pht"},
	"sh":         findTextShellPatterns,
	"shell":      findTextShellPatterns,
	"ps":         {"*.ps1", "*.psm1", "*.psd1", "*.cdxml", "*.ps1xml", "*.psc1", "*.psr", "*.psrc", "*.pssc", "*.psxml"},
	"ps1":        {"*.ps1", "*.psm1", "*.psd1", "*.cdxml", "*.ps1xml", "*.psc1", "*.psr", "*.psrc", "*.pssc", "*.psxml"},
	"powershell": {"*.ps1", "*.psm1", "*.psd1", "*.cdxml", "*.ps1xml", "*.psc1", "*.psr", "*.psrc", "*.pssc", "*.psxml"},
	"bat":        {"*.bat", "*.cmd"},
	"cmd":        {"*.bat", "*.cmd"},
	"sql":        {"*.sql", "*.psql"},
	"html":       {"*.html", "*.htm", "*.xhtml", "*.ejs"},
	"css":        {"*.css", "*.scss"},
	"scss":       {"*.scss", "*.sass"},
	"xml":        {"*.xml", "*.xsd", "*.xsl", "*.xslt", "*.svg", "*.csproj", "*.vbproj", "*.fsproj", "*.props", "*.targets", "*.nuspec", "*.config", "*.resx", "*.appxmanifest", "*.dtd", "*.rng", "*.sch", "*.xhtml", "*.xjb", "*.xml.dist"},
	"json":       {"*.json", "*.jsonc", "*.json5", "*.sarif", "composer.lock"},
	"yaml":       {"*.yaml", "*.yml"},
	"yml":        {"*.yaml", "*.yml"},
	"toml":       {"*.toml", "cargo.lock"},
	"ini":        {"*.ini", "*.cfg", "*.conf"},
	"md":         {"*.md", "*.markdown", "*.mdown", "*.mkd", "*.mdwn", "*.mdx", "*.mkdn"},
	"markdown":   {"*.md", "*.markdown", "*.mdown", "*.mkd", "*.mdwn", "*.mdx", "*.mkdn"},
	"txt":        {"*.txt"},
	"proto":      {"*.proto"},
	"docker":     {"*dockerfile*", "containerfile", "containerfile.*"},
	"dockerfile": {"*dockerfile*", "containerfile", "containerfile.*"},
	"make":       {"makefile", "makefile.*", "gnumakefile", "gnumakefile.*", "*.mk", "*.mak"},
	"cmake":      {"cmakelists.txt", "*.cmake"},
	"gradle":     {"*.gradle", "*.gradle.kts", "gradle-wrapper.*", "gradle.properties", "gradlew", "gradlew.bat"},
	"wix":        {"*.wxs", "*.wxi", "*.wxl"},
	"xaml":       {"*.xaml", "*.axaml"},
	"csv":        {"*.csv"},
	"log":        {"*.log"},
}

// The two shell names share one list: scripts plus the start-up files of the shells.
var findTextShellPatterns = []string{
	"*.sh", "*.bash", "*.zsh", "*.ksh", "*.fish", "*.csh", "*.tcsh", "*.env", "*.bashrc", "*.cshrc", "*.kshrc",
	".env", ".profile", ".login", ".logout", ".bashrc", ".bash_login", ".bash_logout", ".bash_profile", ".cshrc", ".kshrc", ".tcshrc",
	".zlogin", ".zlogout", ".zprofile", ".zshenv", ".zshrc",
	"profile", "bashrc", "bash_login", "bash_logout", "bash_profile", "zlogin", "zlogout", "zprofile", "zshenv", "zshrc",
}

// findTextTypeFilter is an immutable, concurrency-safe union of built-in file
// type rules. A nil filter matches every file.
type findTextTypeFilter struct {
	exts     map[string]struct{} // single-dot suffixes like ".go"
	exact    map[string]struct{} // exact lowercased basenames like "makefile"
	suffixes []string            // multi-dot suffixes like ".gradle.kts"
	globs    []string            // fallback path.Match patterns like "dockerfile.*"
}

// parseFindTextType validates one --type value case-insensitively and returns
// its canonical lowercased name.
func parseFindTextType(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", exitClassf(10, "find-text: --type cannot be empty; use --name <glob> for custom file patterns")
	}
	if _, ok := findTextTypeDefs[name]; !ok {
		return "", exitClassf(10, "find-text: unknown --type %q; use --name <glob> for custom file patterns", raw)
	}
	return name, nil
}

// buildFindTextTypeFilter compiles one or more validated type names into an
// immutable union matcher. Returns nil when names is empty.
func buildFindTextTypeFilter(names []string) (*findTextTypeFilter, error) {
	if len(names) == 0 {
		return nil, nil
	}
	f := &findTextTypeFilter{
		exts:  make(map[string]struct{}),
		exact: make(map[string]struct{}),
	}
	seenSuffix := make(map[string]bool)
	seenGlob := make(map[string]bool)
	for _, raw := range names {
		name, err := parseFindTextType(raw)
		if err != nil {
			return nil, err
		}
		for _, pat := range findTextTypeDefs[name] {
			if strings.HasPrefix(pat, "*.") {
				suffix := pat[1:]
				if !strings.ContainsAny(suffix, "*?[") {
					if strings.Count(suffix, ".") == 1 {
						f.exts[suffix] = struct{}{}
					} else if !seenSuffix[suffix] {
						seenSuffix[suffix] = true
						f.suffixes = append(f.suffixes, suffix)
					}
					continue
				}
			}
			if !strings.ContainsAny(pat, "*?[") {
				f.exact[pat] = struct{}{}
				continue
			}
			if !seenGlob[pat] {
				seenGlob[pat] = true
				f.globs = append(f.globs, pat)
			}
		}
	}
	return f, nil
}

// matches reports whether baseName matches any selected file type.
func (f *findTextTypeFilter) matches(baseName string) bool {
	if f == nil {
		return true
	}
	low := strings.ToLower(baseName)
	if _, ok := f.exact[low]; ok {
		return true
	}
	if dot := strings.LastIndexByte(low, '.'); dot >= 0 {
		if _, ok := f.exts[low[dot:]]; ok {
			return true
		}
	}
	for _, suffix := range f.suffixes {
		if strings.HasSuffix(low, suffix) {
			return true
		}
	}
	for _, g := range f.globs {
		if ok, err := path.Match(g, low); err == nil && ok {
			return true
		}
	}
	return false
}
