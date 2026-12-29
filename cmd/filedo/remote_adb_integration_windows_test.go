//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type syncJSONBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncJSONBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncJSONBuf) lines() []map[string]interface{} {
	b.mu.Lock()
	raw := b.buf.String()
	b.mu.Unlock()
	var out []map[string]interface{}
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var doc map[string]interface{}
		if err := json.Unmarshal([]byte(line), &doc); err == nil {
			out = append(out, doc)
		}
	}
	return out
}

func (b *syncJSONBuf) waitForID(t *testing.T, id float64) map[string]interface{} {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, doc := range b.lines() {
			if got, ok := doc["id"].(float64); ok && got == id {
				return doc
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for MCP response id=%v; got=%v", id, b.lines())
	return nil
}

func testAndroidSettingsJSON() string {
	return `{
		"hosts": [
			{"name": "WinBox", "ssh": "winbox-ssh"},
			{"name": "Pixel8", "kind": "android", "serial": "SER-1", "readOnly": ["/sdcard/DCIM"]}
		]
	}`
}

func makeIntegrationADBRunner(t *testing.T, cfg remoteHostsConfig, devicesOut string, files map[string][]byte, opts struct {
	lookPathErr error
	dropOnRm    bool
	blockCh     chan struct{}
	calls       *atomic.Int32
}) *adbRunner {
	t.Helper()
	fileMu := sync.Mutex{}
	normMap := func(p string) string {
		if n, err := normalizeAndroidSharedPath(p); err == nil {
			return n
		}
		return p
	}
	dirExists := func(p string) bool {
		if p == "/storage/emulated/0" || p == "/sdcard" {
			return true
		}
		prefix := p + "/"
		fileMu.Lock()
		defer fileMu.Unlock()
		for k := range files {
			if strings.HasPrefix(normMap(k), prefix) {
				return true
			}
		}
		return false
	}

	return &adbRunner{
		Config: cfg,
		LookPath: func(string) (string, error) {
			if opts.lookPathErr != nil {
				return "", opts.lookPathErr
			}
			return "adb.exe", nil
		},
		Sentinel: func() string { return testADBSentinel },
		Exec: func(ctx context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			if opts.calls != nil {
				opts.calls.Add(1)
			}
			if opts.blockCh != nil && len(args) >= 4 && args[3] == "sh" {
				select {
				case <-opts.blockCh:
				case <-ctx.Done():
					return adbExecResult{}, &adbError{Kind: adbErrTransportDrop, Message: "canceled", Err: ctx.Err()}
				}
			}
			if len(args) == 1 && args[0] == "devices" {
				return adbExecResult{Stdout: []byte(devicesOut), ExitCode: 0}, nil
			}
			if len(args) >= 3 && args[2] == "logcat" {
				if slices.Contains(args, "-c") {
					t.Fatalf("unexpected logcat -c call in integration runner: %v", args)
				}
				return adbExecResult{Stdout: []byte("12-27 18:30:01.001  1234  1234 I App: integration-ready\n"), ExitCode: 0}, nil
			}
			if len(args) >= 4 && args[2] == "push" {
				data, err := os.ReadFile(args[3])
				if err != nil {
					return adbExecResult{Stderr: []byte(err.Error()), ExitCode: 1}, nil
				}
				fileMu.Lock()
				files[normMap(args[4])] = data
				fileMu.Unlock()
				return adbExecResult{ExitCode: 0}, nil
			}
			if len(args) >= 4 && args[2] == "pull" {
				fileMu.Lock()
				data, ok := files[normMap(args[3])]
				fileMu.Unlock()
				if !ok {
					return adbExecResult{Stderr: []byte("remote object does not exist"), ExitCode: 1}, nil
				}
				if err := os.WriteFile(args[4], data, 0o600); err != nil {
					return adbExecResult{Stderr: []byte(err.Error()), ExitCode: 1}, nil
				}
				return adbExecResult{ExitCode: 0}, nil
			}
			if len(args) >= 5 && args[3] == "run-as" && args[5] == "cat" {
				key := "run-as:" + args[4] + "/" + unquotePosixTestArg(args[7])
				fileMu.Lock()
				data, ok := files[key]
				fileMu.Unlock()
				if !ok {
					return adbExecResult{Stderr: []byte("cat: No such file or directory"), ExitCode: 1}, nil
				}
				return adbExecResult{Stdout: data, ExitCode: 0}, nil
			}
			if len(args) >= 5 && args[3] == "cat" {
				key := normMap(unquotePosixTestArg(args[5]))
				fileMu.Lock()
				data, ok := files[key]
				fileMu.Unlock()
				if !ok {
					return adbExecResult{Stderr: []byte("cat: No such file or directory"), ExitCode: 1}, nil
				}
				return adbExecResult{Stdout: data, ExitCode: 0}, nil
			}
			var (
				isShell bool
				pkg     string
				script  string
				posArgs []string
			)
			if len(args) >= 7 && args[3] == "sh" && args[4] == "-c" {
				isShell, script, posArgs = true, unquotePosixTestArg(args[5]), args[7:]
			} else if len(args) >= 9 && args[3] == "run-as" && args[5] == "sh" && args[6] == "-c" {
				isShell, pkg, script, posArgs = true, args[4], unquotePosixTestArg(args[7]), args[9:]
			}
			if isShell {
				keyFor := func(p string) string {
					if pkg != "" {
						return "run-as:" + pkg + "/" + strings.TrimPrefix(strings.TrimPrefix(p, "./"), "/")
					}
					return normMap(p)
				}
				switch {
				case strings.Contains(script, "/proc/$__pid/stat"):
					return wrapSentinel([]byte("1234\tgone\n"), 0), nil
				case strings.Contains(script, "__FD_PS_FMT__:toybox_o"):
					return wrapSentinel([]byte(strings.Join([]string{
						"PID PPID UID USER RSS VSZ S NAME ARGS",
						"1 0 0 root 2048 16384 S init /system/bin/init",
						"1234 1 10123 u0_a123 65536 819200 S com.example.app com.example.app --main",
						"__FD_PS_FMT__:toybox_o",
					}, "\n")), 0), nil
				case strings.Contains(script, "__FD_TH_FMT__:ps_t"):
					return wrapSentinel([]byte(strings.Join([]string{
						"PID TID S NAME",
						"1234 1234 S com.example.app",
						"__FD_TH_FMT__:ps_t",
					}, "\n")), 0), nil
				case strings.Contains(script, "__FD_SEC__:props"):
					return wrapSentinel([]byte(strings.Join([]string{
						"__FD_SEC__:props",
						"model=Pixel 8",
						"manufacturer=Google",
						"device=shiba",
						"serial=SER-1",
						"androidVersion=15",
						"sdkInt=35",
						"abi=arm64-v8a",
						"__FD_SEC__:df_data",
						"Filesystem 1K-blocks Used Available Use% Mounted on",
						"/dev/block/dm-1 1048576 262144 786432 25% /data",
						"__FD_SEC__:df_shared",
						"__FD_SHARED_PATH__:/storage/emulated/0",
						"Filesystem 1K-blocks Used Available Use% Mounted on",
						"/dev/fuse 1048576 262144 786432 25% /storage/emulated/0",
						"__FD_SEC__:battery",
						"  USB powered: true",
						"  status: 2",
						"  health: 2",
						"  level: 90",
						"  temperature: 280",
						"__FD_SEC__:wm_size",
						"Physical size: 1080x2400",
						"__FD_SEC__:wm_density",
						"Physical density: 420",
					}, "\n")), 0), nil
				case strings.Contains(script, "mv -f --") || strings.Contains(script, "mv --"):
					src := normMap(unquotePosixTestArg(posArgs[0]))
					dst := normMap(unquotePosixTestArg(posArgs[1]))
					fileMu.Lock()
					data, ok := files[src]
					if ok {
						files[dst] = data
						delete(files, src)
					}
					fileMu.Unlock()
					if !ok {
						return wrapSentinel([]byte("mv: no such file"), 1), nil
					}
					return wrapSentinel(nil, 0), nil
				case strings.Contains(script, "mkdir -p --"):
					return wrapSentinel(nil, 0), nil
				case strings.Contains(script, "rm -f --"):
					for _, a := range posArgs {
						fileMu.Lock()
						delete(files, normMap(unquotePosixTestArg(a)))
						fileMu.Unlock()
					}
					return wrapSentinel(nil, 0), nil
				case strings.Contains(script, "rm -rf --"):
					if opts.dropOnRm {
						return adbExecResult{}, &adbError{Kind: adbErrTransportDrop, Message: "connection reset by peer"}
					}
					for _, a := range posArgs {
						fileMu.Lock()
						delete(files, normMap(unquotePosixTestArg(a)))
						fileMu.Unlock()
					}
					return wrapSentinel(nil, 0), nil
				case strings.Contains(script, "cp -p --") || strings.Contains(script, "cp -r "):
					src := normMap(unquotePosixTestArg(posArgs[0]))
					dst := normMap(unquotePosixTestArg(posArgs[1]))
					fileMu.Lock()
					data, ok := files[src]
					if ok {
						files[dst] = append([]byte(nil), data...)
					}
					fileMu.Unlock()
					if !ok {
						return wrapSentinel([]byte("cp: no such file"), 1), nil
					}
					return wrapSentinel(nil, 0), nil
				case strings.Contains(script, "NOAPPLET\\0"):
					var parts []string
					for _, a := range posArgs {
						rawP := unquotePosixTestArg(a)
						k := keyFor(rawP)
						fileMu.Lock()
						data, ok := files[k]
						fileMu.Unlock()
						if !ok {
							parts = append(parts, "ERR", "No such file or directory")
							continue
						}
						sum := sha256.Sum256(data)
						parts = append(parts, "OK", strconv.Itoa(len(data)), hex.EncodeToString(sum[:])+"  "+rawP)
					}
					return wrapSentinel(nulJoin(parts...), 0), nil
				case strings.Contains(script, "dangling symlink:"):
					return respondCanonicalProbe(posArgs, func(q string) fakeADBProbeEntry {
						k := normMap(q)
						fileMu.Lock()
						_, isFile := files[k]
						fileMu.Unlock()
						if isFile {
							return fakeADBProbeEntry{Resolved: k, Exists: true, Kind: "file"}
						}
						if dirExists(k) {
							return fakeADBProbeEntry{Resolved: k, Exists: true, Kind: "dir"}
						}
						return fakeADBProbeEntry{Resolved: k, Exists: false, Kind: "none"}
					}), nil
				case strings.Contains(script, "R\\0ok\\0"):
					var parts []string
					for _, a := range posArgs {
						rawP := unquotePosixTestArg(a)
						k := keyFor(rawP)
						fileMu.Lock()
						data, isFile := files[k]
						fileMu.Unlock()
						switch {
						case isFile:
							parts = append(parts, "R", "ok", "file", strconv.Itoa(len(data))+" 1735300000 644", rawP, "")
						case pkg == "" && dirExists(k):
							parts = append(parts, "R", "ok", "dir", "0 1735300000 755", rawP, "")
						default:
							parts = append(parts, "R", "missing", "none", "0 0 0", "", "")
						}
					}
					return wrapSentinel(nulJoin(parts...), 0), nil
				case strings.Contains(script, "S\\0ok\\0"):
					if len(posArgs) == 0 {
						return wrapSentinel(nulJoin("S", "missing", "none", "0 0 0", "", "0"), 0), nil
					}
					rawP := unquotePosixTestArg(posArgs[0])
					k := keyFor(rawP)
					fileMu.Lock()
					data, isFile := files[k]
					fileMu.Unlock()
					if isFile {
						return wrapSentinel(nulJoin("S", "ok", "file", strconv.Itoa(len(data))+" 1735300000 644", "", "0"), 0), nil
					}
					if pkg == "" && dirExists(k) {
						return wrapSentinel(nulJoin("S", "ok", "dir", "0 1735300000 755", "", "0"), 0), nil
					}
					return wrapSentinel(nulJoin("S", "missing", "none", "0 0 0", "", "0"), 0), nil
				case strings.Contains(script, "H\\0dir\\0"):
					rawRoot := unquotePosixTestArg(posArgs[0])
					root := keyFor(rawRoot)
					fileMu.Lock()
					if data, isFile := files[root]; isFile {
						fileMu.Unlock()
						return wrapSentinel(nulJoin("H", "file", strconv.Itoa(len(data))+" 1735300000 644", ""), 0), nil
					}
					fileMu.Unlock()
					var parts []string
					seenDirs := map[string]bool{}
					parts = append(parts, "H", "dir", "0 1735300000 755", "")
					fileMu.Lock()
					for k, data := range files {
						if pkg != "" {
							prefix := "run-as:" + pkg + "/"
							if strings.HasPrefix(k, prefix) {
								rel := strings.TrimPrefix(k, prefix)
								parts = append(parts, "F", rel, strconv.Itoa(len(data))+" 1735300000 644", "")
							}
							continue
						}
						if !strings.HasPrefix(k, root+"/") {
							continue
						}
						rel := strings.TrimPrefix(k, root+"/")
						if slash := strings.LastIndexByte(rel, '/'); slash >= 0 {
							sub := rel[:slash]
							if !seenDirs[sub] {
								seenDirs[sub] = true
								parts = append(parts, "D", sub, "0 1735300000 755", "")
							}
						}
						parts = append(parts, "F", rel, strconv.Itoa(len(data))+" 1735300000 644", "")
					}
					fileMu.Unlock()
					return wrapSentinel(nulJoin(parts...), 0), nil
				}
				return wrapSentinel(nil, 0), nil
			}
			return adbExecResult{ExitCode: 1, Stderr: []byte("unexpected fake adb args: " + strings.Join(args, " "))}, nil
		},
	}
}

func runRemoteCLIDispatchKeepHistory(t *testing.T, asJSON bool, args ...string) (string, string, int) {
	t.Helper()
	savedJSON, savedMode, savedOut, savedQuiet := jsonOutputMode, machineOutputMode, jsonAnswerOut, quietMode
	savedIH := globalInterruptHandler
	savedPending := pendingRunModes
	savedHist := activeHistoryLogger
	savedNoHist := noHistoryFlag
	origStdout := os.Stdout
	defer func() {
		jsonOutputMode, machineOutputMode, jsonAnswerOut, quietMode = savedJSON, savedMode, savedOut, savedQuiet
		globalInterruptHandler = savedIH
		pendingRunModes = savedPending
		activeHistoryLogger = savedHist
		noHistoryFlag = savedNoHist
		os.Stdout = origStdout
		resetRunOutcome()
	}()
	resetRunOutcome()
	globalInterruptHandler = newInterruptHandlerNoSignals()
	pendingRunModes = RunModes{}
	quietMode = false
	noHistoryFlag = false
	var jbuf bytes.Buffer
	if asJSON {
		jsonOutputMode = true
		machineOutputMode = true
		jsonAnswerOut = &jbuf
	} else {
		jsonOutputMode = false
		machineOutputMode = false
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	hl := &HistoryLogger{enabled: true}
	activeHistoryLogger = hl
	_ = dispatchLine(args, hl, false)
	hl.Finish()
	finishRun()
	_ = w.Close()
	os.Stdout = origStdout
	var tbuf bytes.Buffer
	_, _ = tbuf.ReadFrom(r)
	_ = r.Close()
	return strings.TrimSpace(jbuf.String()), tbuf.String(), globalExitCode
}

func TestADBIntegration_CLIAllNineOpsAndAddressing(t *testing.T) {
	stateDir := setupTempStateDir(t)
	writeCLISettings(t, stateDir, testAndroidSettingsJSON())
	cfg, err := loadRemoteHosts()
	if err != nil {
		t.Fatal(err)
	}

	files := map[string][]byte{
		"/storage/emulated/0/Download/hello.txt":       []byte("hello-android"),
		"/storage/emulated/0/aux/keep.txt":             []byte("posix-aux"),
		"run-as:com.example.app/files/note.txt":        []byte("app-private"),
		"/storage/emulated/0/DCIM/protected/photo.jpg": []byte("photo"),
	}
	helloSum := sha256.Sum256(files["/storage/emulated/0/Download/hello.txt"])
	helloHex := hex.EncodeToString(helloSum[:])

	oldFactory := defaultADBRunnerFactory
	defaultADBRunnerFactory = func(c remoteHostsConfig) *adbRunner {
		return makeIntegrationADBRunner(t, c, "List of devices attached\nSER-1\tdevice\n", files, struct {
			lookPathErr error
			dropOnRm    bool
			blockCh     chan struct{}
			calls       *atomic.Int32
		}{})
	}
	t.Cleanup(func() { defaultADBRunnerFactory = oldFactory })

	// Named host, adb:<serial>, and bare adb all work and carry "host".
	for _, selector := range []string{"Pixel8", "adb:SER-1", "adb"} {
		j, _, code := runRemoteCLIDispatch(t, true, "exists", "/sdcard/Download/hello.txt", "--host", selector)
		if code != 0 {
			t.Fatalf("exists --host %s exit=%d json=%s", selector, code, j)
		}
		if !strings.Contains(j, `"host":"`+selector+`"`) {
			t.Fatalf("exists --host %s missing host attribution: %s", selector, j)
		}
	}

	// Human output names the Android device.
	_, human, code := runRemoteCLIDispatch(t, false, "exists", "/sdcard/Download/hello.txt", "--host", "Pixel8")
	if code != 0 || !strings.Contains(human, "Host: Pixel8") {
		t.Fatalf("human exists code=%d out=%q", code, human)
	}

	// list, sizes, info, read-text (including run-as and POSIX aux/), hash + mismatch.
	for _, tc := range []struct {
		name string
		args []string
		want int
		sub  string
	}{
		{"list", []string{"list", "/sdcard/Download", "--host", "Pixel8"}, 0, "hello.txt"},
		{"sizes", []string{"sizes", "/sdcard/Download", "--host", "Pixel8"}, 0, `"host":"Pixel8"`},
		{"info", []string{"info", "/sdcard/Download/hello.txt", "--host", "Pixel8"}, 0, `"sizeBytes":13`},
		{"read-text-runas", []string{"read-text", "run-as:com.example.app/files/note.txt", "--host", "Pixel8"}, 0, "app-private"},
		{"list-posix-aux", []string{"list", "/sdcard/aux", "--host", "Pixel8"}, 0, "keep.txt"},
		{"hash-ok", []string{"hash", "/sdcard/Download/hello.txt", "--expect", helloHex, "--host", "Pixel8"}, 0, `"match":true`},
		{"hash-mismatch", []string{"hash", "/sdcard/Download/hello.txt", "--expect", strings.Repeat("0", 64), "--host", "Pixel8"}, 1, `"checksum-mismatch"`},
	} {
		j, _, c := runRemoteCLIDispatch(t, true, tc.args...)
		if c != tc.want {
			t.Errorf("%s: exit=%d want=%d json=%s", tc.name, c, tc.want, j)
		}
		if !strings.Contains(j, tc.sub) || !strings.Contains(j, `"host":"Pixel8"`) {
			t.Errorf("%s: missing %q or host in %s", tc.name, tc.sub, j)
		}
	}

	// Copy both ways (PC->Android, Android->PC, run-as->PC, Android->Android).
	localDir := t.TempDir()
	localSrc := filepath.Join(localDir, "up.txt")
	if err := os.WriteFile(localSrc, []byte("from-pc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "copy", localSrc, "/sdcard/aux/up.txt", "--host", "Pixel8"); c != 0 {
		t.Fatalf("copy PC->Android exit=%d json=%s", c, j)
	}
	if got := string(files["/storage/emulated/0/aux/up.txt"]); got != "from-pc" {
		t.Fatalf("pushed content = %q, want from-pc", got)
	}

	localDst := filepath.Join(localDir, "down.txt")
	if j, _, c := runRemoteCLIDispatch(t, true, "copy", "/sdcard/Download/hello.txt", localDst, "--host", "Pixel8"); c != 0 {
		t.Fatalf("copy Android->PC exit=%d json=%s", c, j)
	}
	if got, _ := os.ReadFile(localDst); string(got) != "hello-android" {
		t.Fatalf("pulled content = %q, want hello-android", string(got))
	}

	localRunAsDst := filepath.Join(localDir, "runas.txt")
	if j, _, c := runRemoteCLIDispatch(t, true, "copy", "run-as:com.example.app/files/note.txt", localRunAsDst, "--host", "Pixel8"); c != 0 {
		t.Fatalf("copy run-as->PC exit=%d json=%s", c, j)
	}
	if got, _ := os.ReadFile(localRunAsDst); string(got) != "app-private" {
		t.Fatalf("run-as pulled content = %q, want app-private", string(got))
	}

	if j, _, c := runRemoteCLIDispatch(t, true, "copy", "/sdcard/Download/hello.txt", "/sdcard/aux/cloned.txt", "--host", "Pixel8"); c != 0 {
		t.Fatalf("copy Android->Android exit=%d json=%s", c, j)
	}

	// move and delete inside shared storage, with local history attribution.
	if j, _, c := runRemoteCLIDispatchKeepHistory(t, true, "move", "/sdcard/aux/cloned.txt", "/sdcard/aux/moved.txt", "--yes", "--host", "Pixel8"); c != 0 {
		t.Fatalf("move exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatchKeepHistory(t, true, "delete", "/sdcard/aux/moved.txt", "--yes", "--host", "Pixel8"); c != 0 {
		t.Fatalf("delete exit=%d json=%s", c, j)
	}
	entries := readTestHistoryEntries(t, stateDir)
	if len(entries) != 2 || entries[0].Host != "Pixel8" || entries[1].Host != "Pixel8" {
		t.Fatalf("expected 2 history entries attributed to Pixel8, got %+v", entries)
	}
	_ = cfg
}

func TestADBIntegration_CLIGuardsDeviceErrorsAndRefusals(t *testing.T) {
	stateDir := setupTempStateDir(t)
	writeCLISettings(t, stateDir, testAndroidSettingsJSON())
	files := map[string][]byte{
		"/storage/emulated/0/DCIM/photo.jpg": []byte("photo"),
		"/storage/emulated/0/Download/a.txt": []byte("a"),
	}
	var adbCalls atomic.Int32
	oldFactory := defaultADBRunnerFactory
	t.Cleanup(func() { defaultADBRunnerFactory = oldFactory })

	setRunner := func(devicesOut string, lookErr error, dropOnRm bool) {
		defaultADBRunnerFactory = func(c remoteHostsConfig) *adbRunner {
			return makeIntegrationADBRunner(t, c, devicesOut, files, struct {
				lookPathErr error
				dropOnRm    bool
				blockCh     chan struct{}
				calls       *atomic.Int32
			}{lookPathErr: lookErr, dropOnRm: dropOnRm, calls: &adbCalls})
		}
	}

	// Shared-storage boundary and read-only guard (merged even on adb:SER-1).
	setRunner("List of devices attached\nSER-1\tdevice\n", nil, false)
	for _, tc := range []struct {
		name string
		args []string
		sub  string
	}{
		{"delete-root", []string{"delete", "/sdcard", "--yes", "--host", "adb:SER-1"}, "shared-storage"},
		{"delete-system", []string{"delete", "/system/build.prop", "--yes", "--host", "adb:SER-1"}, "shared storage"},
		{"delete-runas", []string{"delete", "run-as:com.example.app/files/a.txt", "--yes", "--host", "adb:SER-1"}, "shared storage"},
		{"delete-readonly", []string{"delete", "/sdcard/DCIM/photo.jpg", "--yes", "--force", "--host", "adb:SER-1"}, `"read-only"`},
		{"move-readonly", []string{"move", "/sdcard/DCIM/photo.jpg", "/sdcard/Download/photo.jpg", "--yes", "--host", "adb:SER-1"}, `"read-only"`},
	} {
		j, _, c := runRemoteCLIDispatch(t, true, tc.args...)
		if c != 10 {
			t.Errorf("%s: exit=%d want 10 json=%s", tc.name, c, j)
		}
		if !strings.Contains(strings.ToLower(j), strings.ToLower(tc.sub)) {
			t.Errorf("%s: missing %q in %s", tc.name, tc.sub, j)
		}
	}

	// Device discovery / missing adb / transport drop exit classes.
	setRunner("", errors.New("not on PATH"), false)
	if j, _, c := runRemoteCLIDispatch(t, true, "exists", "/sdcard/a.txt", "--host", "adb"); c != 11 {
		t.Fatalf("missing adb exit=%d want 11 json=%s", c, j)
	}
	setRunner("List of devices attached\n", nil, false)
	if j, _, c := runRemoteCLIDispatch(t, true, "exists", "/sdcard/a.txt", "--host", "adb"); c != 11 {
		t.Fatalf("no device exit=%d want 11 json=%s", c, j)
	}
	setRunner("List of devices attached\nSER-1\tunauthorized\n", nil, false)
	if j, _, c := runRemoteCLIDispatch(t, true, "exists", "/sdcard/a.txt", "--host", "adb"); c != 12 {
		t.Fatalf("unauthorized exit=%d want 12 json=%s", c, j)
	}
	setRunner("List of devices attached\nSER-1\tdevice\nSER-2\tdevice\n", nil, false)
	if j, _, c := runRemoteCLIDispatch(t, true, "exists", "/sdcard/a.txt", "--host", "adb"); c != 10 || !strings.Contains(j, "SER-1") || !strings.Contains(j, "SER-2") {
		t.Fatalf("two devices exit=%d json=%s", c, j)
	}
	setRunner("List of devices attached\nSER-1\tdevice\n", nil, true)
	if j, _, c := runRemoteCLIDispatch(t, true, "delete", "/sdcard/Download/a.txt", "--yes", "--host", "Pixel8"); c != 15 || !strings.Contains(j, `"status":"unknown"`) || !strings.Contains(j, `"retried":false`) {
		t.Fatalf("drop exit=%d json=%s", c, j)
	}

	// Android system queries: CLI query processes and pathless info over adb.
	setRunner("List of devices attached\nSER-1\tdevice\n", nil, false)
	if j, _, c := runRemoteCLIDispatch(t, true, "query", "processes", "--name", "example", "--details", "--threads", "--host", "adb:SER-1"); c != 0 || !strings.Contains(j, `"host":"adb:SER-1"`) || !strings.Contains(j, "com.example.app") {
		t.Fatalf("query processes exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "query", "processes", "--modules", "--host", "adb:SER-1"); c != 10 || !strings.Contains(j, "adb:SER-1") {
		t.Fatalf("query processes --modules exit=%d want 10 json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "info", "--host", "adb:SER-1"); c != 0 || !strings.Contains(j, `"host":"adb:SER-1"`) || !strings.Contains(j, `"model":"Pixel 8"`) || !strings.Contains(j, `"sdkInt":35`) {
		t.Fatalf("pathless info exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "info", "--hash", "sha256", "--host", "adb:SER-1"); c != 10 || !strings.Contains(j, "adb:SER-1") {
		t.Fatalf("pathless info --hash exit=%d want 10 json=%s", c, j)
	}
	if _, _, c := remoteBuildInfoArgs("info", "WinBox", nil); c == nil {
		t.Fatal("Windows SSH remoteBuildInfoArgs unexpectedly allowed pathless info")
	}

	if j, _, c := runRemoteCLIDispatch(t, true, "wait", "--timeout", "1s", "--host", "adb:SER-1"); c != 0 || !strings.Contains(j, `"host":"adb:SER-1"`) || !strings.Contains(j, `"condition":"host-online"`) {
		t.Fatalf("wait online exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "wait", "--contains", "integration-ready", "--timeout", "1s", "--host", "Pixel8"); c != 0 || !strings.Contains(j, `"host":"Pixel8"`) || !strings.Contains(j, `"condition":"logcat-contains"`) {
		t.Fatalf("wait contains exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "wait", "/sdcard/DCIM/photo.jpg", "--exists", "--timeout", "1s", "--host", "Pixel8"); c != 0 || !strings.Contains(j, `"matchedCondition":"exists"`) {
		t.Fatalf("wait path exists exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "wait", "--pid", "1234", "--allow-missing", "--timeout", "1s", "--host", "Pixel8"); c != 0 || !strings.Contains(j, `"host":"Pixel8"`) || !strings.Contains(j, `"matchedCondition":"pid-exit"`) {
		t.Fatalf("wait pid exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "wait", "--port", "8080", "--timeout", "1s", "--host", "Pixel8"); c != 10 || !strings.Contains(j, "Pixel8") {
		t.Fatalf("wait --port refusal exit=%d want 10 json=%s", c, j)
	}
	// Direct remoteHandleWait path routes Android hosts to the adb backend.
	if err := remoteHandleWait([]string{"--timeout", "1s"}, "adb:SER-1", &HistoryLogger{}, true); err != nil {
		t.Fatalf("remoteHandleWait Android host failed: %v", err)
	}

	// Unsupported CLI commands refused with exit 10 and zero adb calls.
	adbCalls.Store(0)
	refused := [][]string{
		{"find-text", "/sdcard", "--pattern", "x", "--host", "Pixel8"},
		{"archive", "extract", "/sdcard/a.zip", "--entry", "x", "--text", "--host", "Pixel8"},
		{"replace-text", "/sdcard/a.txt", "--old", "a", "--new", "b", "--host", "Pixel8"},
		{"write-text", "/sdcard/a.txt", "--text", "hi", "--host", "Pixel8"},
		{"undo", "--host", "Pixel8"},
		{"query", "past", "processes", "--host", "Pixel8"},
		{"wipe", "/sdcard/a.txt", "--host", "Pixel8"},
		{"fill", "/sdcard", "--host", "Pixel8"},
	}
	for _, argv := range refused {
		j, _, c := runRemoteCLIDispatch(t, true, argv...)
		if c != 10 {
			t.Errorf("refused %v: exit=%d want 10 json=%s", argv, c, j)
		}
		if !strings.Contains(j, "Pixel8") || !strings.Contains(j, "Nothing was run locally") {
			t.Errorf("refused %v: missing device or no-local notice in %s", argv, j)
		}
	}
	if adbCalls.Load() != 0 {
		t.Fatalf("refused Android CLI commands executed %d adb calls", adbCalls.Load())
	}

	// Local behavior and query ports --free --host remain unaffected.
	localFile := filepath.Join(t.TempDir(), "local.txt")
	if err := os.WriteFile(localFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "exists", localFile); c != 0 || strings.Contains(j, `"host"`) {
		t.Fatalf("local exists regression: code=%d json=%s", c, j)
	}
	if !argsTargetQueryPorts([]string{"query", "ports", "--free", "--host", "127.0.0.1"}) {
		t.Fatal("query ports --free --host regression")
	}
}

func TestADBIntegration_MCPAllToolsAnswerOnceCancelAndRefusals(t *testing.T) {
	stateDir := setupTempStateDir(t)
	writeCLISettings(t, stateDir, testAndroidSettingsJSON())

	files := map[string][]byte{
		"/storage/emulated/0/Download/hello.txt": []byte("hello-mcp"),
		"/storage/emulated/0/DCIM/ro.jpg":        []byte("ro"),
		"run-as:com.example.app/files/note.txt":  []byte("runas-mcp"),
	}
	var blockCh chan struct{}
	var adbCalls atomic.Int32
	out := &syncJSONBuf{}
	s := &mcpServer{
		out:        out,
		slots:      make(chan struct{}, mcpParallel),
		running:    map[*mcpCall]bool{},
		spares:     make(chan *mcpSpare, mcpSpares),
		restAfter:  mcpRestAfter,
		emptyAfter: mcpEmptyAfter,
		noHistory:  false,
		gc:         startSessionGC(sessionGCIdleAfter),
		remoteDone: make(chan struct{}),
		adbRunnerFactory: func(cfg remoteHostsConfig) *adbRunner {
			return makeIntegrationADBRunner(t, cfg, "List of devices attached\nSER-1\tdevice\n", files, struct {
				lookPathErr error
				dropOnRm    bool
				blockCh     chan struct{}
				calls       *atomic.Int32
			}{blockCh: blockCh, calls: &adbCalls})
		},
	}
	defer s.shutdown()

	sendCall := func(id int, tool string, args map[string]interface{}, answerOnce bool) map[string]interface{} {
		params := map[string]interface{}{"name": tool, "arguments": args}
		meta := map[string]interface{}{
			mcpMetaVersion:      mcpCurrentVersion,
			mcpMetaCapabilities: map[string]interface{}{},
		}
		if answerOnce {
			meta[mcpMetaAnswerOnce] = true
		}
		params["_meta"] = meta
		msg, _ := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params})
		s.handle(msg)
		return out.waitForID(t, float64(id))
	}

	localDir := t.TempDir()
	localUp := filepath.Join(localDir, "up.txt")
	localDown := filepath.Join(localDir, "down.txt")
	if err := os.WriteFile(localUp, []byte("pc-to-mcp"), 0o600); err != nil {
		t.Fatal(err)
	}

	// All 11 Android MCP tools + answerOnce check + adb:<serial>/bare adb/named host.
	calls := []struct {
		tool string
		args map[string]interface{}
	}{
		{"exists", map[string]interface{}{"paths": []string{"/sdcard/Download/hello.txt"}, "host": "adb"}},
		{"file_info", map[string]interface{}{"path": "/sdcard/Download/hello.txt", "host": "adb:SER-1"}},
		{"file_info", map[string]interface{}{"host": "adb:SER-1"}},
		{"processes", map[string]interface{}{"name": []string{"example"}, "details": true, "host": "Pixel8"}},
		{"wait", map[string]interface{}{"timeout": "1s", "host": "adb:SER-1"}},
		{"wait", map[string]interface{}{"contains": []string{"integration-ready"}, "timeout": "1s", "host": "Pixel8"}},
		{"wait", map[string]interface{}{"path": "/sdcard/Download/hello.txt", "exists": true, "timeout": "1s", "host": "Pixel8"}},
		{"list", map[string]interface{}{"path": "/sdcard/Download", "host": "Pixel8"}},
		{"sizes", map[string]interface{}{"path": "/sdcard/Download", "host": "Pixel8"}},
		{"read_text", map[string]interface{}{"files": []map[string]string{{"path": "run-as:com.example.app/files/note.txt"}}, "host": "Pixel8"}},
		{"checksum", map[string]interface{}{"path": "/sdcard/Download/hello.txt", "host": "Pixel8"}},
		{"copy", map[string]interface{}{"sources": []string{localUp}, "to": "/sdcard/Download/up.txt", "host": "Pixel8"}},
		{"copy", map[string]interface{}{"sources": []string{"run-as:com.example.app/files/note.txt"}, "to": localDown, "host": "Pixel8"}},
		{"copy_batch", map[string]interface{}{"items": []map[string]string{{"src": "/sdcard/Download/up.txt", "dst": "/sdcard/Download/up2.txt"}}, "host": "Pixel8"}},
		{"move", map[string]interface{}{"sources": []string{"/sdcard/Download/up2.txt"}, "to": "/sdcard/Download/up3.txt", "yes": true, "host": "Pixel8"}},
		{"move_batch", map[string]interface{}{"items": []map[string]string{{"src": "/sdcard/Download/up3.txt", "dst": "/sdcard/Download/up4.txt"}}, "yes": true, "host": "Pixel8"}},
		{"delete", map[string]interface{}{"paths": []string{"/sdcard/Download/up4.txt"}, "yes": true, "host": "Pixel8"}},
	}
	for i, tc := range calls {
		resp := sendCall(100+i, tc.tool, tc.args, i == 0)
		res, ok := resp["result"].(map[string]interface{})
		if !ok || res["isError"] != false {
			t.Fatalf("tool %s failed: %+v", tc.tool, resp)
		}
		if i == 0 {
			text := res["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
			if text != mcpAnswerOnceText {
				t.Fatalf("answerOnce text = %q, want %q", text, mcpAnswerOnceText)
			}
		}
		sc := res["structuredContent"].(map[string]interface{})
		if sc["host"] != tc.args["host"] {
			t.Fatalf("tool %s host = %v, want %v", tc.tool, sc["host"], tc.args["host"])
		}
	}
	if got, _ := os.ReadFile(localDown); string(got) != "runas-mcp" {
		t.Fatalf("run-as pull content = %q, want runas-mcp", string(got))
	}

	// Local history recorded for mutating calls.
	if entries := readTestHistoryEntries(t, stateDir); len(entries) == 0 || entries[0].Host != "Pixel8" {
		t.Fatalf("expected Android MCP write history entries with host Pixel8, got %+v", entries)
	}

	// Read-only refusal keeps full error text even when answerOnce is set.
	roResp := sendCall(200, "delete", map[string]interface{}{"paths": []string{"/sdcard/DCIM/ro.jpg"}, "yes": true, "host": "adb:SER-1"}, true)
	roRes := roResp["result"].(map[string]interface{})
	if roRes["isError"] != true || !strings.Contains(roRes["content"].([]interface{})[0].(map[string]interface{})["text"].(string), "read-only") {
		t.Fatalf("expected read-only refusal error text, got %+v", roResp)
	}

	// Unsupported MCP tools refused with isError: true and zero adb calls.
	adbCalls.Store(0)
	unsupported := []struct {
		tool string
		args map[string]interface{}
	}{
		{"find_text", map[string]interface{}{"paths": []string{"/sdcard"}, "pattern": "x", "host": "Pixel8"}},
		{"read_archive", map[string]interface{}{"path": "/sdcard/a.zip", "entry": []string{"x"}, "host": "Pixel8"}},
		{"replace_text", map[string]interface{}{"paths": []string{"/sdcard/a.txt"}, "pairs": []map[string]string{{"old": "a", "new": "b"}}, "host": "Pixel8"}},
		{"write_text", map[string]interface{}{"path": "/sdcard/a.txt", "text": "x", "host": "Pixel8"}},
		{"undo", map[string]interface{}{"host": "Pixel8"}},
		{"past", map[string]interface{}{"topic": "processes", "host": "Pixel8"}},
	}
	for i, tc := range unsupported {
		resp := sendCall(300+i, tc.tool, tc.args, false)
		res := resp["result"].(map[string]interface{})
		text := res["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
		if res["isError"] != true || !strings.Contains(text, "Pixel8") || !strings.Contains(text, "Nothing was run locally") {
			t.Errorf("unsupported %s unexpected response: %+v", tc.tool, resp)
		}
	}
	if adbCalls.Load() != 0 {
		t.Fatalf("unsupported MCP tools made %d adb calls", adbCalls.Load())
	}

	// Cancellation produces no answer for the cancelled Android request.
	blockCh = make(chan struct{})
	msg, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0", "id": 999, "method": "tools/call",
		"params": map[string]interface{}{
			"name":      "exists",
			"arguments": map[string]interface{}{"paths": []string{"/sdcard/Download/hello.txt"}, "host": "Pixel8"},
			"_meta": map[string]interface{}{
				mcpMetaVersion:      mcpCurrentVersion,
				mcpMetaCapabilities: map[string]interface{}{},
			},
		},
	})
	s.handle(msg)
	s.handle([]byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":999}}`))
	close(blockCh)
	time.Sleep(50 * time.Millisecond)
	for _, doc := range out.lines() {
		if got, ok := doc["id"].(float64); ok && got == 999 {
			t.Fatalf("cancelled Android MCP call emitted response: %+v", doc)
		}
	}

	// s.noHistory = true suppresses local history recording.
	beforeCount := len(readTestHistoryEntries(t, stateDir))
	s.noHistory = true
	blockCh = nil
	delResp := sendCall(400, "delete", map[string]interface{}{"paths": []string{"/sdcard/Download/hello.txt"}, "yes": true, "host": "Pixel8"}, false)
	if delResp["result"].(map[string]interface{})["isError"] != false {
		t.Fatalf("delete with noHistory failed: %+v", delResp)
	}
	if afterCount := len(readTestHistoryEntries(t, stateDir)); afterCount != beforeCount {
		t.Fatalf("noHistory=true still wrote history: before=%d after=%d", beforeCount, afterCount)
	}
}

func TestADBIntegration_SystemCLIAndMCP(t *testing.T) {
	stateDir := setupTempStateDir(t)
	writeCLISettings(t, stateDir, testAndroidSettingsJSON())

	apkDir := t.TempDir()
	apkPath := filepath.Join(apkDir, "update.apk")
	if err := os.WriteFile(apkPath, []byte("PK\x03\x04fake-apk"), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		adbCalls       atomic.Int32
		clearCalls     atomic.Int32
		installCalls   atomic.Int32
		installReply   string
		installExit    int
		installMu      sync.Mutex
		logcatLines    = []string{
			"12-27 18:35:01.001  1234  1234 D Main: boot started",
			"12-27 18:35:02.002  1234  1234 I Main: integration-ready",
			"12-27 18:35:03.003  5678  5678 E Other: unrelated error",
			"12-27 18:35:04.004  1234  1234 W Main: low memory warning",
		}
	)
	setInstallReply := func(out string, exit int) {
		installMu.Lock()
		installReply = out
		installExit = exit
		installMu.Unlock()
	}
	setInstallReply("Performing Streamed Install\nSuccess\n", 0)

	makeRunner := func(cfg remoteHostsConfig) *adbRunner {
		return &adbRunner{
			Config:   cfg,
			LookPath: func(string) (string, error) { return "adb.exe", nil },
			Sentinel: func() string { return testADBSentinel },
			Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
				assertNoForbiddenADBSubcommand(t, args)
				args = expandExecOutTestArgs(t, args)
				adbCalls.Add(1)
				if len(args) == 1 && args[0] == "devices" {
					return adbExecResult{Stdout: []byte("List of devices attached\nSER-1\tdevice\n"), ExitCode: 0}, nil
				}
				if len(args) >= 4 && args[2] == "logcat" && args[3] == "-c" {
					clearCalls.Add(1)
					return adbExecResult{ExitCode: 0}, nil
				}
				if len(args) >= 3 && args[2] == "logcat" {
					return adbExecResult{Stdout: []byte(strings.Join(logcatLines, "\n") + "\n"), ExitCode: 0}, nil
				}
				if len(args) >= 5 && args[2] == "install" && args[3] == "-r" {
					if slices.Contains(args, "-d") {
						t.Fatalf("install unexpectedly passed -d: %v", args)
					}
					installCalls.Add(1)
					installMu.Lock()
					out, code := installReply, installExit
					installMu.Unlock()
					return adbExecResult{Stdout: []byte(out), ExitCode: code}, nil
				}
				if len(args) >= 7 && args[3] == "sh" && args[4] == "-c" {
					script := unquotePosixTestArg(args[5])
					switch {
					case strings.Contains(script, "__FD_PID_FMT__:pidof"):
						return wrapSentinel([]byte("__FD_PID_FMT__:pidof\n1234\n__FD_PID_FMT__:ps\n"), 0), nil
					case strings.Contains(script, "__FD_PS_FMT__:toybox_o"):
						return wrapSentinel([]byte(strings.Join([]string{
							"PID PPID UID USER RSS VSZ S NAME ARGS",
							"1234 1 10123 u0_a123 65536 819200 S com.example.app com.example.app --main",
							"__FD_PS_FMT__:toybox_o",
						}, "\n")), 0), nil
					case strings.Contains(script, "__FD_SEC__:props"):
						return wrapSentinel([]byte(strings.Join([]string{
							"__FD_SEC__:props",
							"model=Pixel 8",
							"manufacturer=Google",
							"device=shiba",
							"serial=SER-1",
							"androidVersion=15",
							"sdkInt=35",
							"abi=arm64-v8a",
							"__FD_SEC__:df_data",
							"Filesystem 1K-blocks Used Available Use% Mounted on",
							"/dev/block/dm-1 1048576 262144 786432 25% /data",
							"__FD_SEC__:df_shared",
							"__FD_SHARED_PATH__:/storage/emulated/0",
							"Filesystem 1K-blocks Used Available Use% Mounted on",
							"/dev/fuse 1048576 262144 786432 25% /storage/emulated/0",
							"__FD_SEC__:battery",
							"  level: 85",
							"  status: 2",
							"  health: 2",
							"  temperature: 290",
							"__FD_SEC__:wm_size",
							"Physical size: 1080x2400",
							"__FD_SEC__:wm_density",
							"Physical density: 420",
						}, "\n")), 0), nil
					case strings.Contains(script, "__FD_PKG_SEC__:scope"):
						scopeOut := "package:com.example.app\npackage:com.android.settings\n"
						if strings.Contains(script, "pm list packages -3") {
							scopeOut = "package:com.example.app\n"
						} else if strings.Contains(script, "pm list packages -s") && !strings.Contains(script, "__FD_PKG_SEC__:system") {
							scopeOut = "package:com.android.settings\n"
						}
						parts := []string{
							"__FD_PKG_SEC__:scope",
							scopeOut,
							"__FD_PKG_RC__:0",
						}
						if strings.Contains(script, "__FD_PKG_SEC__:system") {
							parts = append(parts, "__FD_PKG_SEC__:system", "package:com.android.settings")
						}
						parts = append(parts,
							"__FD_PKG_SEC__:versions",
							"  Package [com.example.app] (1111):",
							"    versionCode=42 minSdk=26 targetSdk=35",
							"    versionName=2.4.0",
							"  Package [com.android.settings] (2222):",
							"    versionCode=35 minSdk=35 targetSdk=35",
							"    versionName=15",
						)
						return wrapSentinel([]byte(strings.Join(parts, "\n")), 0), nil
					}
				}
				return adbExecResult{ExitCode: 1, Stderr: []byte("unexpected fake adb args: " + strings.Join(args, " "))}, nil
			},
			ExecStream: func(_ context.Context, _ string, args []string, onLine func(string) bool) ([]byte, int, error) {
				assertNoForbiddenADBSubcommand(t, args)
				adbCalls.Add(1)
				if len(args) >= 3 && args[2] == "logcat" {
					if slices.Contains(args, "-c") {
						clearCalls.Add(1)
						t.Fatalf("unexpected logcat -c in ExecStream: %v", args)
					}
					for _, ln := range logcatLines {
						if onLine(ln) {
							return nil, 0, nil
						}
					}
					return nil, 0, nil
				}
				return []byte("unexpected stream args"), 1, nil
			},
		}
	}

	oldFactory := defaultADBRunnerFactory
	defaultADBRunnerFactory = makeRunner
	t.Cleanup(func() { defaultADBRunnerFactory = oldFactory })

	// CLI: android log read (filters, limit, no implicit clear), contains wait, and explicit --clear.
	if j, _, c := runRemoteCLIDispatch(t, true, "android", "log", "--app", "com.example.app", "--tag", "Main", "--level", "I", "--limit", "2", "--timeout", "1s", "--host", "Pixel8"); c != 0 || !strings.Contains(j, `"host":"Pixel8"`) || !strings.Contains(j, `integration-ready`) || !strings.Contains(j, `low memory warning`) || strings.Contains(j, "unrelated error") || strings.Contains(j, "boot started") {
		t.Fatalf("CLI android log exit=%d json=%s", c, j)
	}
	if clearCalls.Load() != 0 {
		t.Fatalf("android log ran logcat -c without --clear (%d times)", clearCalls.Load())
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "android", "log", "--contains", "integration-ready", "--from-start", "--timeout", "1s", "--host", "adb:SER-1"); c != 0 || !strings.Contains(j, `"host":"adb:SER-1"`) || !strings.Contains(j, `"satisfied":true`) {
		t.Fatalf("CLI android log --contains exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "android", "log", "--clear", "--timeout", "1s", "--host", "Pixel8"); c != 0 || !strings.Contains(j, `"cleared":1`) || clearCalls.Load() != 1 {
		t.Fatalf("CLI android log --clear exit=%d clears=%d json=%s", c, clearCalls.Load(), j)
	}

	// CLI: android packages list + filters + install -r success + signature mismatch + downgrade + forbidden flags.
	if j, _, c := runRemoteCLIDispatch(t, true, "android", "packages", "--name", "example", "--third-party", "--limit", "5", "--host", "Pixel8"); c != 0 || !strings.Contains(j, `"host":"Pixel8"`) || !strings.Contains(j, `"versionName":"2.4.0"`) || strings.Contains(j, "com.android.settings") {
		t.Fatalf("CLI android packages list exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatchKeepHistory(t, true, "android", "packages", "--install", apkPath, "--host", "Pixel8"); c != 0 || !strings.Contains(j, `"host":"Pixel8"`) || !strings.Contains(j, `"command":"android packages"`) {
		t.Fatalf("CLI android packages --install exit=%d json=%s", c, j)
	}
	setInstallReply("Failure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: signatures do not match]\n", 1)
	if j, _, c := runRemoteCLIDispatch(t, true, "android", "packages", "--install", apkPath, "--host", "Pixel8"); c != 1 || !strings.Contains(j, `"signature-mismatch"`) {
		t.Fatalf("CLI signature mismatch exit=%d json=%s", c, j)
	}
	setInstallReply("Failure [INSTALL_FAILED_VERSION_DOWNGRADE]\n", 1)
	if j, _, c := runRemoteCLIDispatch(t, true, "android", "packages", "--install", apkPath, "--host", "Pixel8"); c != 1 || !strings.Contains(j, `"version-downgrade"`) {
		t.Fatalf("CLI downgrade exit=%d json=%s", c, j)
	}
	for _, flag := range []string{"--uninstall", "--clear-data", "--clear", "--downgrade"} {
		if j, _, c := runRemoteCLIDispatch(t, true, "android", "packages", flag, "--host", "Pixel8"); c != 10 {
			t.Errorf("CLI android packages %s exit=%d want 10 json=%s", flag, c, j)
		}
	}

	// CLI: query processes, pathless info, and wait.
	if j, _, c := runRemoteCLIDispatch(t, true, "query", "processes", "--name", "example", "--host", "Pixel8"); c != 0 || !strings.Contains(j, `"host":"Pixel8"`) || !strings.Contains(j, "com.example.app") {
		t.Fatalf("CLI query processes exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "info", "--host", "Pixel8"); c != 0 || !strings.Contains(j, `"host":"Pixel8"`) || !strings.Contains(j, `"model":"Pixel 8"`) {
		t.Fatalf("CLI pathless info exit=%d json=%s", c, j)
	}
	if j, _, c := runRemoteCLIDispatch(t, true, "wait", "--contains", "integration-ready", "--timeout", "1s", "--host", "Pixel8"); c != 0 || !strings.Contains(j, `"condition":"logcat-contains"`) {
		t.Fatalf("CLI wait contains exit=%d json=%s", c, j)
	}

	// CLI refusals: no --host, Windows SSH host, and unknown android subcommand make zero adb calls.
	adbCalls.Store(0)
	for _, argv := range [][]string{
		{"android", "log"},
		{"android", "packages"},
		{"android", "log", "--host", "WinBox"},
		{"android", "packages", "--host", "WinBox"},
		{"android", "uninstall", "--host", "Pixel8"},
	} {
		j, _, c := runRemoteCLIDispatch(t, true, argv...)
		if c != 10 {
			t.Errorf("CLI refusal %v exit=%d want 10 json=%s", argv, c, j)
		}
		if !strings.Contains(j, "Nothing was run locally") {
			t.Errorf("CLI refusal %v missing no-local notice: %s", argv, j)
		}
	}
	if adbCalls.Load() != 0 {
		t.Fatalf("refused CLI android calls executed %d adb calls", adbCalls.Load())
	}

	// MCP stdio server: android_log, android_packages, processes, pathless file_info, wait, and refusals.
	setInstallReply("Performing Streamed Install\nSuccess\n", 0)
	clearCalls.Store(0)
	out := &syncJSONBuf{}
	s := &mcpServer{
		out:              out,
		slots:            make(chan struct{}, mcpParallel),
		running:          map[*mcpCall]bool{},
		spares:           make(chan *mcpSpare, mcpSpares),
		restAfter:        mcpRestAfter,
		emptyAfter:       mcpEmptyAfter,
		noHistory:        false,
		gc:               startSessionGC(sessionGCIdleAfter),
		remoteDone:       make(chan struct{}),
		adbRunnerFactory: makeRunner,
	}
	defer s.shutdown()

	sendCall := func(id int, tool string, args map[string]interface{}) map[string]interface{} {
		params := map[string]interface{}{
			"name":      tool,
			"arguments": args,
			"_meta": map[string]interface{}{
				mcpMetaVersion:      mcpCurrentVersion,
				mcpMetaCapabilities: map[string]interface{}{},
			},
		}
		msg, _ := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params})
		s.handle(msg)
		return out.waitForID(t, float64(id))
	}

	rLog := sendCall(1, "android_log", map[string]interface{}{"host": "Pixel8", "app": "com.example.app", "tag": []string{"Main"}, "level": "W", "limit": 5, "timeout": "1s"})
	scLog := rLog["result"].(map[string]interface{})["structuredContent"].(map[string]interface{})
	if rLog["result"].(map[string]interface{})["isError"] != false || scLog["host"] != "Pixel8" || clearCalls.Load() != 0 {
		t.Fatalf("MCP android_log unexpected: %+v clears=%d", rLog, clearCalls.Load())
	}
	rLogWait := sendCall(2, "android_log", map[string]interface{}{"host": "adb:SER-1", "contains": []string{"integration-ready"}, "from-start": true, "timeout": "1s"})
	if rLogWait["result"].(map[string]interface{})["isError"] != false || rLogWait["result"].(map[string]interface{})["structuredContent"].(map[string]interface{})["data"].(map[string]interface{})["satisfied"] != true {
		t.Fatalf("MCP android_log wait unexpected: %+v", rLogWait)
	}
	rLogClear := sendCall(3, "android_log", map[string]interface{}{"host": "Pixel8", "clear": true, "timeout": "1s"})
	if rLogClear["result"].(map[string]interface{})["isError"] != false || clearCalls.Load() != 1 {
		t.Fatalf("MCP android_log clear unexpected: %+v clears=%d", rLogClear, clearCalls.Load())
	}

	rPkgList := sendCall(4, "android_packages", map[string]interface{}{"host": "Pixel8", "third-party": true, "name": "example", "limit": 10})
	scPkgList := rPkgList["result"].(map[string]interface{})["structuredContent"].(map[string]interface{})
	if rPkgList["result"].(map[string]interface{})["isError"] != false || scPkgList["host"] != "Pixel8" || scPkgList["command"] != "android packages" {
		t.Fatalf("MCP android_packages list unexpected: %+v", rPkgList)
	}
	beforeHist := len(readTestHistoryEntries(t, stateDir))
	rPkgInst := sendCall(5, "android_packages", map[string]interface{}{"host": "Pixel8", "install": apkPath})
	scPkgInst := rPkgInst["result"].(map[string]interface{})["structuredContent"].(map[string]interface{})
	if rPkgInst["result"].(map[string]interface{})["isError"] != false || scPkgInst["host"] != "Pixel8" || scPkgInst["command"] != "android packages" {
		t.Fatalf("MCP android_packages install unexpected: %+v", rPkgInst)
	}
	entries := readTestHistoryEntries(t, stateDir)
	if len(entries) != beforeHist+1 || entries[len(entries)-1].Host != "Pixel8" {
		t.Fatalf("expected MCP install history entry with host Pixel8; before=%d entries=%+v", beforeHist, entries)
	}

	for _, tc := range []struct {
		id   int
		tool string
		args map[string]interface{}
	}{
		{6, "processes", map[string]interface{}{"host": "Pixel8", "name": []string{"example"}}},
		{7, "file_info", map[string]interface{}{"host": "adb:SER-1"}},
		{8, "wait", map[string]interface{}{"host": "Pixel8", "contains": []string{"integration-ready"}, "timeout": "1s"}},
	} {
		resp := sendCall(tc.id, tc.tool, tc.args)
		if resp["result"].(map[string]interface{})["isError"] != false || resp["result"].(map[string]interface{})["structuredContent"].(map[string]interface{})["host"] != tc.args["host"] {
			t.Fatalf("MCP %s unexpected: %+v", tc.tool, resp)
		}
	}

	// MCP refusals: missing host and Windows SSH host never touch adb or run locally.
	adbCalls.Store(0)
	for _, tc := range []struct {
		id   int
		tool string
		args map[string]interface{}
		sub  string
	}{
		{9, "android_log", map[string]interface{}{}, "Android"},
		{10, "android_packages", map[string]interface{}{}, "Android"},
		{11, "android_log", map[string]interface{}{"host": "WinBox"}, "WinBox"},
		{12, "android_packages", map[string]interface{}{"host": "WinBox"}, "WinBox"},
	} {
		resp := sendCall(tc.id, tc.tool, tc.args)
		res := resp["result"].(map[string]interface{})
		sc := res["structuredContent"].(map[string]interface{})
		if res["isError"] != true || sc["exitCode"].(float64) != 10 || !strings.Contains(sc["message"].(string), tc.sub) {
			t.Fatalf("MCP refusal %s %v unexpected: %+v", tc.tool, tc.args, resp)
		}
	}
	if adbCalls.Load() != 0 {
		t.Fatalf("refused MCP android calls executed %d adb calls", adbCalls.Load())
	}
	if installCalls.Load() != 4 {
		t.Fatalf("installCalls = %d, want 4 (1 CLI ok + 1 sig mismatch + 1 downgrade + 1 MCP ok)", installCalls.Load())
	}
}
