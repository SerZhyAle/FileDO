package engineclient

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeManifestJSON(ver string, copyOpts ...string) []byte {
	if len(copyOpts) == 0 {
		copyOpts = []string{`"--json"`, `"nohist"`}
	} else {
		quoted := make([]string, len(copyOpts))
		for i, o := range copyOpts {
			quoted[i] = fmt.Sprintf("%q", o)
		}
		copyOpts = quoted
	}
	return []byte(fmt.Sprintf(`{
		"schemaVersion": 1,
		"product": "FileDO",
		"exe": "filedo.exe",
		"cliVersion": %q,
		"families": [{
			"name": "target-first",
			"exe": "filedo.exe",
			"operations": [
				{ "name": "copy", "options": [%s], "supportsJson": true }
			]
		}]
	}`, ver, strings.Join(copyOpts, ",")))
}

func writeFakeExe(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte("fake"), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	// The resolver answers with the long path; TEMP may hold a short one (RUNNER~1).
	if long, err := filepath.EvalSymlinks(path); err == nil {
		return long
	}
	return path
}

func writeCarriedMarker(t *testing.T, exe string) {
	t.Helper()
	marker := strings.TrimSuffix(exe, filepath.Ext(exe)) + ".carried"
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatalf("write marker %s: %v", marker, err)
	}
}

func testDeps(env map[string]string, reg map[string]string, manifests map[string][]byte, probes *int) discoveryDeps {
	return discoveryDeps{
		getenv: func(key string) string { return env[key] },
		stat:   os.Stat,
		lstat:  os.Lstat,
		evalSymlinks: func(p string) (string, error) {
			if r, err := filepath.EvalSymlinks(p); err == nil {
				return r, nil
			}
			return p, nil
		},
		sameFile: func(a, b string) bool {
			sa, errA := os.Stat(a)
			sb, errB := os.Stat(b)
			return errA == nil && errB == nil && os.SameFile(sa, sb)
		},
		readRegistry: func(hive regHive, keyPath, valueName string, wow64 bool) string {
			prefix := "HKCU"
			if hive == regHKLM {
				prefix = "HKLM"
			}
			return reg[prefix+`\`+keyPath+`#`+valueName]
		},
		probeManifest: func(ctx context.Context, exe string) ([]byte, error) {
			if probes != nil {
				*probes++
			}
			data, ok := manifests[strings.ToLower(filepath.Clean(exe))]
			if !ok {
				return nil, &FallbackError{Kind: FallbackStartFailed, Verb: "commands", Code: "unmapped"}
			}
			return data, nil
		},
		probeTimeout: 2 * time.Second,
	}
}

func setManifest(m map[string][]byte, exe string, raw []byte) {
	m[strings.ToLower(filepath.Clean(exe))] = raw
}

func TestResolve_E2DisableSwitchShortCircuits(t *testing.T) {
	for _, val := range []string{"1", "true", "TRUE", " 1 "} {
		t.Run(val, func(t *testing.T) {
			probes := 0
			deps := testDeps(
				map[string]string{"D2HTML_FILEDO_DISABLE": val, "D2HTML_FILEDO_EXE": `C:\fake\filedo.exe`},
				nil, nil, &probes,
			)
			rc := resolve(context.Background(), Config{AppEnvPrefix: "D2HTML"}, NewManifestCache(), deps, ResolveRequest{})
			if rc.Available() || rc.Source != SourceDisabled || rc.Fallback != FallbackMissingExecutable {
				t.Fatalf("got %+v, want disabled MissingExecutable", rc)
			}
			if probes != 0 {
				t.Fatalf("expected 0 probes when disabled, got %d", probes)
			}
		})
	}
}

func TestResolve_E2OverrideAndLegacyAlias(t *testing.T) {
	tmp := t.TempDir()
	primary := writeFakeExe(t, filepath.Join(tmp, "primary", "filedo.exe"))
	legacy := writeFakeExe(t, filepath.Join(tmp, "legacy", "filedo.exe"))
	shared := writeFakeExe(t, filepath.Join(tmp, "shared", "filedo.exe"))

	manifests := map[string][]byte{}
	setManifest(manifests, primary, makeManifestJSON("1.2"))
	setManifest(manifests, legacy, makeManifestJSON("1.3"))
	setManifest(manifests, shared, makeManifestJSON("1.9"))

	cfg := Config{AppEnvPrefix: "D2HTML", LegacyExeEnvNames: []string{"DOCHT_FILEDO"}}

	// Primary override beats legacy and shared.
	deps := testDeps(
		map[string]string{"D2HTML_FILEDO_EXE": primary, "DOCHT_FILEDO": legacy, "PATH": filepath.Dir(shared)},
		nil, manifests, nil,
	)
	rc := resolve(context.Background(), cfg, NewManifestCache(), deps, ResolveRequest{})
	if !rc.Available() || rc.Source != SourceEnvOverride || !strings.EqualFold(rc.Exe, primary) {
		t.Fatalf("primary override got %+v, want %s", rc, primary)
	}

	// Legacy override wins when primary is unset.
	deps = testDeps(
		map[string]string{"DOCHT_FILEDO": legacy, "PATH": filepath.Dir(shared)},
		nil, manifests, nil,
	)
	rc = resolve(context.Background(), cfg, NewManifestCache(), deps, ResolveRequest{})
	if !rc.Available() || rc.Source != SourceLegacyOverride || !strings.EqualFold(rc.Exe, legacy) {
		t.Fatalf("legacy override got %+v, want %s", rc, legacy)
	}

	// Relative override is rejected and does NOT escape to shared.
	deps = testDeps(
		map[string]string{"DOCHT_FILEDO": `.\filedo.exe`, "PATH": filepath.Dir(shared)},
		nil, manifests, nil,
	)
	rc = resolve(context.Background(), cfg, NewManifestCache(), deps, ResolveRequest{})
	if rc.Available() || rc.Source != SourceLegacyOverride || rc.Fallback != FallbackMissingExecutable {
		t.Fatalf("relative override got %+v, want rejected MissingExecutable", rc)
	}
}

func TestResolve_E2SharedSourcesAndRelativePathSkipped(t *testing.T) {
	tmp := t.TempDir()
	regExe := writeFakeExe(t, filepath.Join(tmp, "reg", "filedo.exe"))
	appCmdExe := writeFakeExe(t, filepath.Join(tmp, "appcmd", "filedo.exe"))
	pathExe := writeFakeExe(t, filepath.Join(tmp, "path", "filedo.exe"))
	setupExe := writeFakeExe(t, filepath.Join(tmp, "pf", "FileDO", "filedo.exe"))
	wingetExe := writeFakeExe(t, filepath.Join(tmp, "local", "Microsoft", "WinGet", "Links", "filedo.exe"))
	storeExe := writeFakeExe(t, filepath.Join(tmp, "local", "Microsoft", "WindowsApps", "filedo.exe"))

	cases := []struct {
		name string
		env  map[string]string
		reg  map[string]string
		exe  string
		want CopySource
	}{
		{
			name: "registry record",
			reg:  map[string]string{`HKCU\Software\SZA\Programs\SerZhyAle.FileDO#Exe`: regExe},
			exe:  regExe,
			want: SourceSharedRegistry,
		},
		{
			name: "Applications shell open command",
			reg:  map[string]string{`HKCU\Software\Classes\Applications\filedo.exe\shell\open\command#`: `"` + appCmdExe + `" "%1"`},
			exe:  appCmdExe,
			want: SourceSharedAppCmd,
		},
		{
			name: "PATH absolute",
			env:  map[string]string{"PATH": `.;relative\dir;` + filepath.Dir(pathExe)},
			exe:  pathExe,
			want: SourceSharedPath,
		},
		{
			name: "ProgramFiles setup folder",
			env:  map[string]string{"ProgramFiles": filepath.Join(tmp, "pf")},
			exe:  setupExe,
			want: SourceSharedSetup,
		},
		{
			name: "WinGet Links",
			env:  map[string]string{"LOCALAPPDATA": filepath.Join(tmp, "local")},
			exe:  wingetExe,
			want: SourceSharedWinGet,
		},
		{
			name: "WindowsApps alias",
			env:  map[string]string{"LOCALAPPDATA": filepath.Join(tmp, "local")},
			exe:  storeExe,
			want: SourceSharedStore,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Ensure WindowsApps alias test doesn't collide with WinGet link in same tmp dir.
			if tc.name == "WindowsApps alias" {
				_ = os.Remove(wingetExe)
			}
			manifests := map[string][]byte{}
			setManifest(manifests, tc.exe, makeManifestJSON("1.2"))
			deps := testDeps(tc.env, tc.reg, manifests, nil)
			rc := resolve(context.Background(), Config{AppEnvPrefix: "APP"}, NewManifestCache(), deps, ResolveRequest{})
			if !rc.Available() || rc.Source != tc.want || rc.Carried {
				t.Fatalf("got %+v, want source=%s carried=false", rc, tc.want)
			}
		})
	}
}

func TestResolve_E2CarriedMarkerAndTieBreak(t *testing.T) {
	layouts := []struct {
		name string
		rel  string
	}{
		{name: "nested", rel: filepath.Join("filedo", "filedo.exe")},
		{name: "flat", rel: "filedo.exe"},
	}

	for _, layout := range layouts {
		t.Run(layout.name, func(t *testing.T) {
			tmp := t.TempDir()
			appDir := filepath.Join(tmp, "app")
			shared := writeFakeExe(t, filepath.Join(tmp, "shared", "filedo.exe"))
			carried := writeFakeExe(t, filepath.Join(appDir, layout.rel))
			writeCarriedMarker(t, carried)

			cfg := Config{AppEnvPrefix: "APP", AppDir: appDir, MinCLIVersion: "1.2"}
			env := map[string]string{"PATH": filepath.Dir(shared)}

			// Carried discovered alone.
			manifests := map[string][]byte{}
			setManifest(manifests, carried, makeManifestJSON("1.2"))
			rc := resolve(context.Background(), cfg, NewManifestCache(), testDeps(nil, nil, manifests, nil), ResolveRequest{})
			if !rc.Available() || !rc.Carried || rc.Source != SourceCarried || !strings.EqualFold(rc.Exe, carried) {
				t.Fatalf("alone got %+v, want carried %s", rc, carried)
			}

			// Tie (1.2 vs 1.2): shared wins.
			setManifest(manifests, shared, makeManifestJSON("1.2"))
			setManifest(manifests, carried, makeManifestJSON("1.2"))
			rc = resolve(context.Background(), cfg, NewManifestCache(), testDeps(env, nil, manifests, nil), ResolveRequest{})
			if !rc.Available() || rc.Carried || rc.Source != SourceSharedPath {
				t.Fatalf("tie got %+v, want shared", rc)
			}

			// Shared newer (1.3 vs 1.2): shared wins.
			setManifest(manifests, shared, makeManifestJSON("1.3"))
			rc = resolve(context.Background(), cfg, NewManifestCache(), testDeps(env, nil, manifests, nil), ResolveRequest{})
			if !rc.Available() || rc.Carried {
				t.Fatalf("shared newer got %+v, want shared", rc)
			}

			// Carried newer (1.2 vs 1.3): carried wins.
			setManifest(manifests, shared, makeManifestJSON("1.2"))
			setManifest(manifests, carried, makeManifestJSON("1.3"))
			rc = resolve(context.Background(), cfg, NewManifestCache(), testDeps(env, nil, manifests, nil), ResolveRequest{})
			if !rc.Available() || !rc.Carried || rc.Source != SourceCarried || !strings.EqualFold(rc.Exe, carried) {
				t.Fatalf("carried newer got %+v, want carried %s", rc, carried)
			}

			// Shared below MinCLIVersion: carried wins.
			setManifest(manifests, shared, makeManifestJSON("1.0"))
			setManifest(manifests, carried, makeManifestJSON("1.2"))
			rc = resolve(context.Background(), cfg, NewManifestCache(), testDeps(env, nil, manifests, nil), ResolveRequest{})
			if !rc.Available() || !rc.Carried || !strings.EqualFold(rc.Exe, carried) {
				t.Fatalf("shared below min got %+v, want carried %s", rc, carried)
			}

			// Carried directory on PATH must be skipped in step 3 and resolved as carried.
			setManifest(manifests, carried, makeManifestJSON("1.2"))
			rc = resolve(context.Background(), cfg, NewManifestCache(), testDeps(map[string]string{"PATH": filepath.Dir(carried)}, nil, manifests, nil), ResolveRequest{})
			if !rc.Available() || !rc.Carried || rc.Source != SourceCarried || !strings.EqualFold(rc.Exe, carried) {
				t.Fatalf("carried on PATH got %+v, want carried %s", rc, carried)
			}

			// Shared carrying filedo.carried marker must be skipped in step 3.
			writeCarriedMarker(t, shared)
			setManifest(manifests, shared, makeManifestJSON("9.9"))
			setManifest(manifests, carried, makeManifestJSON("1.2"))
			rc = resolve(context.Background(), cfg, NewManifestCache(), testDeps(env, nil, manifests, nil), ResolveRequest{})
			if !rc.Available() || !rc.Carried || !strings.EqualFold(rc.Exe, carried) {
				t.Fatalf("carried-marked shared copy was not skipped: got %+v", rc)
			}
		})
	}
}

func TestResolve_E2MissingCarriedMarkerAndMissingExe(t *testing.T) {
	t.Run("nested missing marker ignores flat marker", func(t *testing.T) {
		tmp := t.TempDir()
		appDir := filepath.Join(tmp, "app")
		writeFakeExe(t, filepath.Join(appDir, "filedo", "filedo.exe"))
		// Stray flat marker must not satisfy nested exe.
		if err := os.WriteFile(filepath.Join(appDir, "filedo.carried"), nil, 0o644); err != nil {
			t.Fatalf("write stray flat marker: %v", err)
		}
		rc := resolve(context.Background(), Config{AppEnvPrefix: "APP", AppDir: appDir}, NewManifestCache(), testDeps(nil, nil, nil, nil), ResolveRequest{})
		if rc.Available() || rc.Fallback != FallbackMissingCarriedMarker {
			t.Fatalf("got %+v, want MissingCarriedMarker", rc)
		}
	})

	t.Run("flat missing marker ignores nested marker", func(t *testing.T) {
		tmp := t.TempDir()
		appDir := filepath.Join(tmp, "app")
		writeFakeExe(t, filepath.Join(appDir, "filedo.exe"))
		// Stray nested marker must not satisfy flat exe.
		nestedDir := filepath.Join(appDir, "filedo")
		if err := os.MkdirAll(nestedDir, 0o755); err != nil {
			t.Fatalf("mkdir nested dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(nestedDir, "filedo.carried"), nil, 0o644); err != nil {
			t.Fatalf("write stray nested marker: %v", err)
		}
		rc := resolve(context.Background(), Config{AppEnvPrefix: "APP", AppDir: appDir}, NewManifestCache(), testDeps(nil, nil, nil, nil), ResolveRequest{})
		if rc.Available() || rc.Fallback != FallbackMissingCarriedMarker {
			t.Fatalf("got %+v, want MissingCarriedMarker", rc)
		}
	})

	t.Run("empty appDir", func(t *testing.T) {
		tmp := t.TempDir()
		emptyDir := filepath.Join(tmp, "empty")
		rc := resolve(context.Background(), Config{AppEnvPrefix: "APP", AppDir: emptyDir}, NewManifestCache(), testDeps(nil, nil, nil, nil), ResolveRequest{})
		if rc.Available() || rc.Fallback != FallbackMissingExecutable {
			t.Fatalf("got %+v, want MissingExecutable", rc)
		}
	})
}

func TestResolve_E2NestedAndFlatCarriedCoexistence(t *testing.T) {
	t.Run("equal version prefers nested", func(t *testing.T) {
		tmp := t.TempDir()
		appDir := filepath.Join(tmp, "app")
		nested := writeFakeExe(t, filepath.Join(appDir, "filedo", "filedo.exe"))
		flat := writeFakeExe(t, filepath.Join(appDir, "filedo.exe"))
		writeCarriedMarker(t, nested)
		writeCarriedMarker(t, flat)

		manifests := map[string][]byte{}
		setManifest(manifests, nested, makeManifestJSON("1.2"))
		setManifest(manifests, flat, makeManifestJSON("1.2"))
		rc := resolve(context.Background(), Config{AppEnvPrefix: "APP", AppDir: appDir}, NewManifestCache(), testDeps(nil, nil, manifests, nil), ResolveRequest{})
		if !rc.Available() || !rc.Carried || rc.Source != SourceCarried || !strings.EqualFold(rc.Exe, nested) {
			t.Fatalf("equal version got %+v, want nested %s", rc, nested)
		}
	})

	t.Run("newer flat wins", func(t *testing.T) {
		tmp := t.TempDir()
		appDir := filepath.Join(tmp, "app")
		nested := writeFakeExe(t, filepath.Join(appDir, "filedo", "filedo.exe"))
		flat := writeFakeExe(t, filepath.Join(appDir, "filedo.exe"))
		writeCarriedMarker(t, nested)
		writeCarriedMarker(t, flat)

		manifests := map[string][]byte{}
		setManifest(manifests, nested, makeManifestJSON("1.2"))
		setManifest(manifests, flat, makeManifestJSON("1.3"))
		rc := resolve(context.Background(), Config{AppEnvPrefix: "APP", AppDir: appDir}, NewManifestCache(), testDeps(nil, nil, manifests, nil), ResolveRequest{})
		if !rc.Available() || !rc.Carried || rc.Source != SourceCarried || !strings.EqualFold(rc.Exe, flat) {
			t.Fatalf("newer flat got %+v, want flat %s", rc, flat)
		}
	})

	t.Run("nested missing marker falls through to valid flat", func(t *testing.T) {
		tmp := t.TempDir()
		appDir := filepath.Join(tmp, "app")
		writeFakeExe(t, filepath.Join(appDir, "filedo", "filedo.exe"))
		flat := writeFakeExe(t, filepath.Join(appDir, "filedo.exe"))
		writeCarriedMarker(t, flat)

		manifests := map[string][]byte{}
		setManifest(manifests, flat, makeManifestJSON("1.2"))
		rc := resolve(context.Background(), Config{AppEnvPrefix: "APP", AppDir: appDir}, NewManifestCache(), testDeps(nil, nil, manifests, nil), ResolveRequest{})
		if !rc.Available() || !rc.Carried || rc.Source != SourceCarried || !strings.EqualFold(rc.Exe, flat) {
			t.Fatalf("nested unmarked got %+v, want flat %s", rc, flat)
		}
	})

	t.Run("flat missing marker keeps valid nested", func(t *testing.T) {
		tmp := t.TempDir()
		appDir := filepath.Join(tmp, "app")
		nested := writeFakeExe(t, filepath.Join(appDir, "filedo", "filedo.exe"))
		writeCarriedMarker(t, nested)
		writeFakeExe(t, filepath.Join(appDir, "filedo.exe"))

		manifests := map[string][]byte{}
		setManifest(manifests, nested, makeManifestJSON("1.2"))
		rc := resolve(context.Background(), Config{AppEnvPrefix: "APP", AppDir: appDir}, NewManifestCache(), testDeps(nil, nil, manifests, nil), ResolveRequest{})
		if !rc.Available() || !rc.Carried || rc.Source != SourceCarried || !strings.EqualFold(rc.Exe, nested) {
			t.Fatalf("flat unmarked got %+v, want nested %s", rc, nested)
		}
	})

	t.Run("both missing markers", func(t *testing.T) {
		tmp := t.TempDir()
		appDir := filepath.Join(tmp, "app")
		writeFakeExe(t, filepath.Join(appDir, "filedo", "filedo.exe"))
		writeFakeExe(t, filepath.Join(appDir, "filedo.exe"))

		rc := resolve(context.Background(), Config{AppEnvPrefix: "APP", AppDir: appDir}, NewManifestCache(), testDeps(nil, nil, nil, nil), ResolveRequest{})
		if rc.Available() || rc.Fallback != FallbackMissingCarriedMarker {
			t.Fatalf("both unmarked got %+v, want MissingCarriedMarker", rc)
		}
	})
}

func TestResolve_E2OperationOptionFilter(t *testing.T) {
	layouts := []struct {
		name string
		rel  string
	}{
		{name: "nested", rel: filepath.Join("filedo", "filedo.exe")},
		{name: "flat", rel: "filedo.exe"},
	}

	for _, layout := range layouts {
		t.Run(layout.name, func(t *testing.T) {
			tmp := t.TempDir()
			appDir := filepath.Join(tmp, "app")
			oldShared := writeFakeExe(t, filepath.Join(tmp, "shared", "filedo.exe"))
			carried := writeFakeExe(t, filepath.Join(appDir, layout.rel))
			writeCarriedMarker(t, carried)

			manifests := map[string][]byte{}
			setManifest(manifests, oldShared, makeManifestJSON("1.3", "--json"))
			setManifest(manifests, carried, makeManifestJSON("1.2", "--json", "nohist"))

			cfg := Config{AppEnvPrefix: "APP", AppDir: appDir}
			env := map[string]string{"PATH": filepath.Dir(oldShared)}
			rc := resolve(context.Background(), cfg, NewManifestCache(), testDeps(env, nil, manifests, nil), ResolveRequest{
				Operation:       "copy",
				RequiredOptions: []string{"nohist"},
			})
			if !rc.Available() || !rc.Carried || !strings.EqualFold(rc.Exe, carried) {
				t.Fatalf("expected carried copy %s advertising nohist, got %+v", carried, rc)
			}
		})
	}
}

func TestParseShellOpenCommand(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`"C:\Program Files\FileDO\filedo.exe" "%1"`, `C:\Program Files\FileDO\filedo.exe`},
		{`"C:\Tools\filedo.exe"`, `C:\Tools\filedo.exe`},
		{`C:\Tools\filedo.exe "%1"`, `C:\Tools\filedo.exe`},
		{`C:\Program Files\FileDO\filedo.exe "%1"`, `C:\Program Files\FileDO\filedo.exe`},
		{`filedo.exe "%1"`, ""},
		{`""`, ""},
	}
	for _, tc := range cases {
		if got := parseShellOpenCommand(tc.raw); got != tc.want {
			t.Errorf("parseShellOpenCommand(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
