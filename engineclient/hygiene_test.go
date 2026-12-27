package engineclient

import (
	"errors"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func hasCGOBuildConstraint(src []byte) (string, bool) {
	for _, rawLine := range strings.Split(string(src), "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "//go:build") && !strings.HasPrefix(line, "// +build") {
			continue
		}
		expr := strings.TrimPrefix(line, "//go:build")
		expr = strings.TrimPrefix(expr, "// +build")
		fields := strings.FieldsFunc(expr, func(r rune) bool {
			return r == ' ' || r == '\t' || r == ',' || r == '(' || r == ')' || r == '!' || r == '&' || r == '|'
		})
		for _, tok := range fields {
			if tok == "cgo" {
				return line, true
			}
		}
	}
	return "", false
}

// TestPackageHygiene_E6 asserts that engineclient/ is pure Go (zero CGO),
// imports zero internal filedo/* packages, and uses no non-stdlib dependencies
// beyond golang.org/x/sys (WINDOWS-FILE-ENGINE rule 12, E6).
func TestPackageHygiene_E6(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	checkedProd := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		if !strings.HasSuffix(name, "_test.go") {
			checkedProd++
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("invalid import literal %s in %s: %v", imp.Path.Value, name, err)
			}
			if p == "C" {
				t.Errorf("%s imports cgo package %q; engineclient must stay CGO_ENABLED=0", name, p)
			}
			if p == "filedo" || strings.HasPrefix(p, "filedo/") {
				t.Errorf("%s imports internal package %q; engineclient must be self-contained for vendoring", name, p)
			}
			first := p
			if slash := strings.IndexByte(p, '/'); slash >= 0 {
				first = p[:slash]
			}
			if strings.Contains(first, ".") && p != "golang.org/x/sys" && !strings.HasPrefix(p, "golang.org/x/sys/") {
				t.Errorf("%s imports disallowed third-party package %q; only golang.org/x/sys is allowed", name, p)
			}
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", name, err)
		}
		if line, ok := hasCGOBuildConstraint(src); ok {
			t.Errorf("%s contains disallowed cgo build constraint %q", name, line)
		}
		// Guard against accidental *token*/*secret* filenames caught by repo .gitignore.
		lower := strings.ToLower(filepath.Base(name))
		if strings.Contains(lower, "token") || strings.Contains(lower, "secret") {
			t.Errorf("filename %s matches repo .gitignore *token*/*secret* pattern", name)
		}
	}
	if checkedProd == 0 {
		t.Fatalf("expected at least one non-test .go file in engineclient/")
	}

	ctx := build.Default
	ctx.GOOS = "windows"
	ctx.GOARCH = "amd64"
	ctx.CgoEnabled = false
	pkg, err := ctx.ImportDir(".", 0)
	if err != nil {
		t.Fatalf("go/build ImportDir(windows/amd64, CGO_ENABLED=0): %v", err)
	}
	if len(pkg.GoFiles) == 0 {
		t.Fatalf("expected non-empty pkg.GoFiles for windows/amd64")
	}
	if len(pkg.CgoFiles) != 0 {
		t.Fatalf("unexpected CgoFiles in engineclient/: %v", pkg.CgoFiles)
	}
}

// TestPackageBuildCGOZero_E6 verifies engineclient/ compiles cleanly with
// GOOS=windows GOARCH=amd64 CGO_ENABLED=0 (WINDOWS-FILE-ENGINE rule 12, E6).
func TestPackageBuildCGOZero_E6(t *testing.T) {
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go.exe")
	if _, err := os.Stat(goBin); err != nil {
		alt := filepath.Join(runtime.GOROOT(), "bin", "go")
		if _, err2 := os.Stat(alt); err2 == nil {
			goBin = alt
		} else {
			found, lookErr := exec.LookPath("go")
			if lookErr != nil {
				t.Fatalf("cannot locate go binary: %v", lookErr)
			}
			goBin = found
		}
	}

	env := make([]string, 0, len(os.Environ())+3)
	for _, entry := range os.Environ() {
		key := entry
		if idx := strings.IndexByte(entry, '='); idx >= 0 {
			key = entry[:idx]
		}
		if strings.EqualFold(key, "GOOS") || strings.EqualFold(key, "GOARCH") || strings.EqualFold(key, "CGO_ENABLED") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")

	cmd := exec.Command(goBin, "build", ".")
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build . (windows/amd64 CGO_ENABLED=0) failed: %v\n%s", err, string(out))
	}
}

func envLookup(env []string, key string) (string, bool) {
	for _, entry := range env {
		idx := strings.IndexByte(entry, '=')
		if idx < 0 {
			continue
		}
		if strings.EqualFold(entry[:idx], key) {
			return entry[idx+1:], true
		}
	}
	return "", false
}

func TestPrepareTierAInvocation_E4StateIsolationAndVDOptOut(t *testing.T) {
	mWithNohist, err := ParseManifest([]byte(sampleManifestJSON))
	if err != nil {
		t.Fatal(err)
	}
	copyWithNohist := ResolvedCopy{
		Exe:      `C:\Tools\FileDO\filedo.exe`,
		Source:   SourceSharedPath,
		Manifest: mWithNohist,
	}
	cfg := Config{StateDir: `C:\Users\Test\AppData\Local\MyApp\filedo-state`}

	// Non-vd operation isolates FILEDO_STATE_DIR and appends nohist when advertised.
	inv, err := PrepareTierAInvocation(cfg, copyWithNohist, RunRequest{
		Verb:                  "copy",
		Args:                  []string{"copy", `C:\a`, `C:\b`},
		ShareDiskManagerState: true, // ignored for non-vd calls
		BaseEnv:               []string{"filedo_state_dir=" + `C:\Personal\FileDO`, "PATH=C:\\Windows"},
	}, `C:\Temp\ev.jsonl`, `C:\Temp\stop.flag`)
	if err != nil {
		t.Fatalf("PrepareTierAInvocation(copy) failed: %v", err)
	}
	if !inv.IsolatedState || !inv.NohistAdded {
		t.Fatalf("expected IsolatedState=true NohistAdded=true, got %+v", inv)
	}
	if got, ok := envLookup(inv.Env, "FILEDO_STATE_DIR"); !ok || got != `C:\Users\Test\AppData\Local\MyApp\filedo-state` {
		t.Fatalf("FILEDO_STATE_DIR = (%q, %v), want isolated state dir", got, ok)
	}
	for _, want := range []string{"--json", "nohist", "--events", `C:\Temp\ev.jsonl`, "--stop-file", `C:\Temp\stop.flag`} {
		if !slices.Contains(inv.Args, want) {
			t.Errorf("args %v missing %q", inv.Args, want)
		}
	}

	// Non-vd operation without advertised nohist skips nohist.
	invNoHist, err := PrepareTierAInvocation(cfg, copyWithNohist, RunRequest{
		Verb:    "exists",
		Args:    []string{"exists", `C:\a`},
		BaseEnv: []string{"PATH=C:\\Windows"},
	}, "", "")
	if err != nil {
		t.Fatalf("PrepareTierAInvocation(exists) failed: %v", err)
	}
	if invNoHist.NohistAdded || slices.Contains(invNoHist.Args, "nohist") {
		t.Fatalf("exists does not advertise nohist; args=%v", invNoHist.Args)
	}

	// vd operation with ShareDiskManagerState strips FILEDO_STATE_DIR and skips nohist.
	invVDShared, err := PrepareTierAInvocation(cfg, copyWithNohist, RunRequest{
		Verb:                  "vd info",
		Args:                  []string{"vd", "info", `C:\disk.fdd`},
		ShareDiskManagerState: true,
		BaseEnv:               []string{"FILEDO_STATE_DIR=" + `C:\Old\State`, "PATH=C:\\Windows"},
	}, "", "")
	if err != nil {
		t.Fatalf("PrepareTierAInvocation(vd shared) failed: %v", err)
	}
	if invVDShared.IsolatedState || invVDShared.NohistAdded {
		t.Fatalf("expected shared vd to omit isolation and nohist, got %+v", invVDShared)
	}
	if _, ok := envLookup(invVDShared.Env, "FILEDO_STATE_DIR"); ok {
		t.Fatalf("expected FILEDO_STATE_DIR stripped for Disk Manager vd call")
	}

	// vd operation without ShareDiskManagerState keeps private FILEDO_STATE_DIR.
	invVDIsolated, err := PrepareTierAInvocation(cfg, copyWithNohist, RunRequest{
		Verb:    "vd info",
		Args:    []string{"vd", "info", `C:\disk.fdd`},
		BaseEnv: []string{"PATH=C:\\Windows"},
	}, "", "")
	if err != nil {
		t.Fatalf("PrepareTierAInvocation(vd isolated) failed: %v", err)
	}
	if !invVDIsolated.IsolatedState {
		t.Fatalf("expected isolated vd call to set FILEDO_STATE_DIR")
	}
	if got, ok := envLookup(invVDIsolated.Env, "FILEDO_STATE_DIR"); !ok || got != cfg.StateDir {
		t.Fatalf("FILEDO_STATE_DIR = (%q, %v), want %q", got, ok, cfg.StateDir)
	}
}

func TestCredentialEnvHygieneAndStderrMatching(t *testing.T) {
	arg, err := CredentialArg("FD_SECRET_PW")
	if err != nil || arg != "pe:FD_SECRET_PW" {
		t.Fatalf("CredentialArg = (%q, %v), want (pe:FD_SECRET_PW, nil)", arg, err)
	}
	if _, err := CredentialArg("bad-name"); !errors.Is(err, ErrCredentialOnCommandLine) {
		t.Fatalf("expected ErrCredentialOnCommandLine for invalid env name, got %v", err)
	}

	m, _ := ParseManifest([]byte(sampleManifestJSON))
	copy := ResolvedCopy{Exe: `C:\Tools\FileDO\filedo.exe`, Source: SourceSharedPath, Manifest: m}
	cfg := Config{StateDir: `C:\State`}

	// Valid pe:<VAR> + SecretEnv places secret only in Env, never Args.
	inv, err := PrepareTierAInvocation(cfg, copy, RunRequest{
		Verb:      "copy",
		Args:      []string{"secure", `C:\a.txt`, arg},
		SecretEnv: map[string]string{"FD_SECRET_PW": "SuperSecretValue123"},
		BaseEnv:   []string{"PATH=C:\\Windows"},
	}, "", "")
	if err != nil {
		t.Fatalf("valid credential env rejected: %v", err)
	}
	for _, a := range inv.Args {
		if strings.Contains(a, "SuperSecretValue123") {
			t.Fatalf("secret leaked into argv: %v", inv.Args)
		}
	}
	if got, ok := envLookup(inv.Env, "FD_SECRET_PW"); !ok || got != "SuperSecretValue123" {
		t.Fatalf("SecretEnv missing from child env: (%q, %v)", got, ok)
	}

	// Reject p:, --password, and literal secret value in argv.
	badArgs := [][]string{
		{"secure", "p:hunter2"},
		{"secure", "--password=hunter2"},
		{"secure", "--passphrase", "hunter2"},
		{"secure", "prefix-SuperSecretValue123"},
	}
	for _, args := range badArgs {
		err := ValidateArgsHygiene(args, map[string]string{"FD_SECRET_PW": "SuperSecretValue123"})
		if !errors.Is(err, ErrCredentialOnCommandLine) {
			t.Errorf("ValidateArgsHygiene(%v) = %v, want ErrCredentialOnCommandLine", args, err)
		}
		if err != nil && (strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "SuperSecretValue123")) {
			t.Errorf("error leaked secret: %q", err.Error())
		}
	}

	// Closed stderr line matcher discards raw prose and returns only matching tokens.
	rawStderr := "Error: failed opening C:\\Users\\Secret\\sealed.fd-sec\r\nreason=destination-name\r\nreason=destination-name\r\nnoisy extra line\n"
	matched := MatchStderrLines([]byte(rawStderr), []StderrLineRule{DestinationNameStderrRule})
	if !slices.Equal(matched, []string{"destination-name"}) {
		t.Fatalf("MatchStderrLines = %v, want [destination-name]", matched)
	}
}

func TestValidateArgsHygiene_AllowsPDrivePaths(t *testing.T) {
	allowedArgs := []string{
		`P:\Work\file.txt`,
		`p:/Work/file.txt`,
		`P:\`,
		`  P:\DevCaches\temp\sample.epub  `,
	}
	for _, arg := range allowedArgs {
		if err := ValidateArgsHygiene([]string{"copy", arg}, nil); err != nil {
			t.Errorf("ValidateArgsHygiene(%q) = %v, want nil", arg, err)
		}
	}

	rejectedArgs := []string{
		`p:hunter2`,
		`P:hunter2`,
		`P:`,
		`p:relative.txt`,
	}
	for _, arg := range rejectedArgs {
		if err := ValidateArgsHygiene([]string{"secure", arg}, nil); !errors.Is(err, ErrCredentialOnCommandLine) {
			t.Errorf("ValidateArgsHygiene(%q) = %v, want ErrCredentialOnCommandLine", arg, err)
		}
	}

	secretEnv := map[string]string{"FD_SECRET_PW": "SuperSecretValue123"}
	if err := ValidateArgsHygiene([]string{"copy", `P:\Work\SuperSecretValue123\file.txt`}, secretEnv); !errors.Is(err, ErrCredentialOnCommandLine) {
		t.Errorf("ValidateArgsHygiene with secret in P: path = %v, want ErrCredentialOnCommandLine", err)
	}

	m, err := ParseManifest([]byte(sampleManifestJSON))
	if err != nil {
		t.Fatal(err)
	}
	copy := ResolvedCopy{Exe: `C:\Tools\FileDO\filedo.exe`, Source: SourceSharedPath, Manifest: m}
	cfg := Config{StateDir: `C:\State`}
	if _, err := PrepareTierAInvocation(cfg, copy, RunRequest{
		Verb:    "copy",
		Args:    []string{"copy", `P:\Work\file.txt`, `P:\Out\file.txt`},
		BaseEnv: []string{"PATH=C:\\Windows"},
	}, "", ""); err != nil {
		t.Fatalf("PrepareTierAInvocation with P: drive paths failed: %v", err)
	}
}

func TestValidateArgsHygiene_AllowsBareEmptyPCred(t *testing.T) {
	allowedCalls := [][]string{
		{"unsecure", `C:\a.fd-sec`, "p:"},
		{"secure", `P:\Work\a.txt`, "p:"},
	}
	for _, args := range allowedCalls {
		if err := ValidateArgsHygiene(args, nil); err != nil {
			t.Errorf("ValidateArgsHygiene(%v) = %v, want nil", args, err)
		}
	}

	rejectedArgs := []string{
		"p:x",
		"p:hunter2",
		"P:hunter2",
		"p: ",
		" p:",
		"P:",
		"--password=x",
		"--passphrase=x",
	}
	for _, arg := range rejectedArgs {
		if err := ValidateArgsHygiene([]string{"unsecure", `C:\a.fd-sec`, arg}, nil); !errors.Is(err, ErrCredentialOnCommandLine) {
			t.Errorf("ValidateArgsHygiene(%q) = %v, want ErrCredentialOnCommandLine", arg, err)
		}
	}

	if err := ValidateArgsHygiene(
		[]string{"unsecure", `C:\a.fd-sec`, "p:", "SuperSecretValue123"},
		map[string]string{"FD_SECRET_PW": "SuperSecretValue123"},
	); !errors.Is(err, ErrCredentialOnCommandLine) {
		t.Errorf("ValidateArgsHygiene with literal SecretEnv value = %v, want ErrCredentialOnCommandLine", err)
	}
	if err := ValidateArgsHygiene(
		[]string{"unsecure", `C:\a.fd-sec`, "p:"},
		map[string]string{"FD_SECRET_PW": "p:"},
	); !errors.Is(err, ErrCredentialOnCommandLine) {
		t.Errorf("ValidateArgsHygiene with SecretEnv equal to p: = %v, want ErrCredentialOnCommandLine", err)
	}

	m, err := ParseManifest([]byte(sampleManifestJSON))
	if err != nil {
		t.Fatal(err)
	}
	copy := ResolvedCopy{Exe: `C:\Tools\FileDO\filedo.exe`, Source: SourceSharedPath, Manifest: m}
	cfg := Config{StateDir: `C:\State`}
	req := RunRequest{
		Verb:    "unsecure",
		Args:    []string{"unsecure", `C:\a.fd-sec`, "p:"},
		BaseEnv: []string{"PATH=C:\\Windows"},
	}

	inv, err := PrepareTierAInvocation(cfg, copy, req, "", "")
	if err != nil {
		t.Fatalf("PrepareTierAInvocation with bare p: failed: %v", err)
	}
	if !slices.Contains(inv.Args, "p:") {
		t.Errorf("PrepareTierAInvocation args %v missing bare %q", inv.Args, "p:")
	}

	tierBArgs, _, err := PrepareTierBArgv(copy, req)
	if err != nil {
		t.Fatalf("PrepareTierBArgv with bare p: failed: %v", err)
	}
	if !slices.Contains(tierBArgs, "p:") {
		t.Errorf("PrepareTierBArgv args %v missing bare %q", tierBArgs, "p:")
	}
}

func TestMatchStderrLines_ExactLineMatch(t *testing.T) {
	rules := []StderrLineRule{DestinationNameStderrRule}

	matching := []struct {
		name string
		raw  string
	}{
		{"crlf", "reason=destination-name\r\n"},
		{"lf", "reason=destination-name\n"},
		{"eof", "reason=destination-name"},
		{"embedded-crlf", "Error: failed\r\nreason=destination-name\r\nextra\n"},
	}
	for _, tc := range matching {
		got := MatchStderrLines([]byte(tc.raw), rules)
		if !slices.Equal(got, []string{"destination-name"}) {
			t.Errorf("%s: MatchStderrLines(%q) = %v, want [destination-name]", tc.name, tc.raw, got)
		}
	}

	nonMatching := []struct {
		name string
		raw  string
	}{
		{"trailing-space", "reason=destination-name "},
		{"trailing-space-crlf", "reason=destination-name \r\n"},
		{"leading-space", " reason=destination-name"},
		{"leading-space-lf", " reason=destination-name\n"},
		{"leading-tab-crlf", "\treason=destination-name\r\n"},
		{"trailing-tab-lf", "reason=destination-name\t\n"},
		{"double-cr-crlf", "reason=destination-name\r\r\n"},
		{"extra-prefix", "prefix reason=destination-name\n"},
	}
	for _, tc := range nonMatching {
		got := MatchStderrLines([]byte(tc.raw), rules)
		if len(got) != 0 {
			t.Errorf("%s: MatchStderrLines(%q) = %v, want empty", tc.name, tc.raw, got)
		}
	}
}
