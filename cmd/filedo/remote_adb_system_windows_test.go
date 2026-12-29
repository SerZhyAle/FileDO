//go:build windows

package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestADBSystem_ProcessesToyboxAndLegacyParsingFiltersAndDetails(t *testing.T) {
	toyboxOut := strings.Join([]string{
		"PID   PPID  UID   USER     RSS    VSZ     S NAME                       ARGS",
		"1     0     0     root     2048   16384   S init                       /system/bin/init second_stage",
		"412   1     1000  system   98304  1048576 S system_server              system_server",
		"2345  412   10123 u0_a123  65536  819200  R com.example.alpha          com.example.alpha --debug-port 9999",
		"3001  412   0     root     0      0       S [kworker/0:1]",
		"__FD_PS_FMT__:toybox_o",
	}, "\n")

	threadsOut := strings.Join([]string{
		"PID  TID  S CMD",
		"2345 2345 R com.example.alpha",
		"2345 2350 S Signal Catcher",
		"412  412  S system_server",
		"__FD_TH_FMT__:ps_t",
	}, "\n")

	var calls [][]string
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			calls = append(calls, slices.Clone(args))
			script := unquotePosixTestArg(args[5])
			switch {
			case strings.Contains(script, "__FD_PS_FMT__:toybox_o"):
				return wrapSentinel([]byte(toyboxOut), 0), nil
			case strings.Contains(script, "__FD_TH_FMT__:ps_t"):
				if !strings.Contains(script, "ps -A -T -o PID,TID,S,CMD") {
					t.Fatalf("threads script must pass -A -T -o PID,TID,S,CMD so non-shell process threads are enumerated: %s", script)
				}
				return wrapSentinel([]byte(threadsOut), 0), nil
			default:
				t.Fatalf("unexpected script: %s", script)
				return adbExecResult{}, nil
			}
		},
	}

	host := makeTestADBHost()

	// Filter by case-insensitive substring matching cmdline (--debug-port) with details=false.
	ans, handled := dispatchADBReadTool(context.Background(), r, host, "processes", rawArgs(t, map[string]interface{}{
		"name": "DEBUG-PORT",
	}))
	if !handled {
		t.Fatal("dispatchADBReadTool did not handle processes")
	}
	assertJSONEnvelopeHost(t, ans, "pixel8", "query processes")
	if ans.ExitCode != 0 {
		t.Fatalf("exitCode=%d msg=%q", ans.ExitCode, ans.Message)
	}
	if ans.Numbers["total"] != 4 || ans.Numbers["matched"] != 1 {
		t.Fatalf("unexpected numbers: %+v", ans.Numbers)
	}
	procs := ans.Data["processes"].([]androidProcess)
	if len(procs) != 1 || procs[0].PID != 2345 || procs[0].Name != "com.example.alpha" {
		t.Fatalf("unexpected processes: %+v", procs)
	}
	if procs[0].PPID != nil || procs[0].UID != nil || procs[0].RSSBytes != nil || procs[0].CmdLine != "" {
		t.Fatalf("details=false leaked detail fields: %+v", procs[0])
	}

	// Filter by pid + details + threads.
	detailAns := r.processes(context.Background(), host, rawArgs(t, map[string]interface{}{
		"pid":     []int{1, 2345},
		"details": true,
		"threads": true,
	}))
	assertJSONEnvelopeHost(t, detailAns, "pixel8", "query processes")
	if detailAns.ExitCode != 0 {
		t.Fatalf("detail exitCode=%d msg=%q", detailAns.ExitCode, detailAns.Message)
	}
	dProcs := detailAns.Data["processes"].([]androidProcess)
	if len(dProcs) != 2 {
		t.Fatalf("got %d procs, want 2: %+v", len(dProcs), dProcs)
	}
	// Verify zero-valued ppid/uid on PID 1 are preserved in JSON.
	rawInit, _ := json.Marshal(dProcs[0])
	if dProcs[0].PPID == nil || *dProcs[0].PPID != 0 || dProcs[0].UID == nil || *dProcs[0].UID != 0 {
		t.Fatalf("init zero ppid/uid dropped: %+v (%s)", dProcs[0], rawInit)
	}
	if dProcs[1].RSSBytes == nil || *dProcs[1].RSSBytes != 65536*1024 || dProcs[1].VSZBytes == nil || *dProcs[1].VSZBytes != 819200*1024 {
		t.Fatalf("unexpected mem bytes: %+v", dProcs[1])
	}
	if dProcs[1].User != "u0_a123" || dProcs[1].State != "R" || dProcs[1].CmdLine != "com.example.alpha --debug-port 9999" {
		t.Fatalf("unexpected details: %+v", dProcs[1])
	}
	if dProcs[1].ThreadCount == nil || *dProcs[1].ThreadCount != 2 || len(dProcs[1].Threads) != 2 {
		t.Fatalf("unexpected threads for 2345: %+v", dProcs[1])
	}
	if dProcs[1].Threads[1].ID != 2350 || dProcs[1].Threads[1].Name != "Signal Catcher" || dProcs[1].Threads[1].State != "S" {
		t.Fatalf("unexpected thread row: %+v", dProcs[1].Threads[1])
	}
	if dProcs[0].ThreadCount == nil || *dProcs[0].ThreadCount != 0 || dProcs[0].Threads == nil {
		t.Fatalf("expected empty non-nil thread list for PID 1, got %+v", dProcs[0])
	}

	// Refuse Windows-only modules: true with exit 10 naming Android host and zero extra adb calls.
	beforeCalls := len(calls)
	modAns := r.processes(context.Background(), host, rawArgs(t, map[string]interface{}{
		"modules": true,
	}))
	assertJSONEnvelopeHost(t, modAns, "pixel8", "query processes")
	if modAns.ExitCode != 10 || modAns.Reason != reasonBadArgument || !strings.Contains(modAns.Message, "pixel8") {
		t.Fatalf("modules refusal mismatch: code=%d reason=%q msg=%q", modAns.ExitCode, modAns.Reason, modAns.Message)
	}
	if len(calls) != beforeCalls {
		t.Fatalf("modules: true made %d adb calls, want 0", len(calls)-beforeCalls)
	}
}

func TestADBSystem_ProcessesLegacyToolboxAndProcTaskFallback(t *testing.T) {
	// Classic Android toolbox ps omits "S" from the header while emitting state before NAME.
	legacyOut := strings.Join([]string{
		"USER     PID   PPID  VSIZE  RSS     WCHAN              PC  NAME",
		"root     1     0     14200  1200    SyS_epoll_ 0000000000 S /init",
		"u0_a55   789   210   98765  43210   SyS_epoll_ 0000000000 R com.legacy.app",
		"__FD_PS_FMT__:legacy",
	}, "\n")

	procTaskOut := strings.Join([]string{
		"__FD_TH_FMT__:proc_task",
		"789\t789\tR\tcom.legacy.app",
		"789\t790\tS\tBinder:789_1",
	}, "\n")

	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			script := unquotePosixTestArg(args[5])
			if strings.Contains(script, "__FD_PS_FMT__:legacy") {
				return wrapSentinel([]byte(legacyOut), 0), nil
			}
			if strings.Contains(script, "__FD_TH_FMT__:proc_task") {
				if len(args) < 8 || unquotePosixTestArg(args[7]) != "789" {
					t.Fatalf("expected filtered PID 789 passed to threads fallback, got %q", args)
				}
				return wrapSentinel([]byte(procTaskOut), 0), nil
			}
			t.Fatalf("unexpected script: %s", script)
			return adbExecResult{}, nil
		},
	}

	ans := r.processes(context.Background(), makeTestADBHost(), rawArgs(t, map[string]interface{}{
		"name":    "legacy",
		"details": true,
		"threads": true,
	}))
	assertJSONEnvelopeHost(t, ans, "pixel8", "query processes")
	if ans.ExitCode != 0 {
		t.Fatalf("exitCode=%d msg=%q", ans.ExitCode, ans.Message)
	}
	procs := ans.Data["processes"].([]androidProcess)
	if len(procs) != 1 {
		t.Fatalf("got %d procs, want 1: %+v", len(procs), procs)
	}
	p := procs[0]
	if p.PID != 789 || p.Name != "com.legacy.app" || p.State != "R" || p.User != "u0_a55" {
		t.Fatalf("unexpected legacy row: %+v", p)
	}
	if p.PPID == nil || *p.PPID != 210 || p.RSSBytes == nil || *p.RSSBytes != 43210*1024 || p.VSZBytes == nil || *p.VSZBytes != 98765*1024 {
		t.Fatalf("unexpected legacy metrics: %+v", p)
	}
	if p.ThreadCount == nil || *p.ThreadCount != 2 || p.Threads[1].Name != "Binder:789_1" {
		t.Fatalf("unexpected proc_task fallback threads: %+v", p)
	}
}

func TestADBSystem_DeviceFactsBatchAndValidation(t *testing.T) {
	factsOut := strings.Join([]string{
		"__FD_SEC__:props",
		"model=Pixel 8",
		"manufacturer=Google",
		"device=shiba",
		"serial=PROP-SERIAL",
		"androidVersion=15",
		"sdkInt=35",
		"abi=arm64-v8a",
		"__FD_SEC__:df_data",
		"Filesystem            1K-blocks     Used Available Use% Mounted on",
		"/dev/block/platform/soc/1d84000.ufshc/by-name/userdata",
		"                      115249152 38416384  76701696  34% /data",
		"__FD_SEC__:df_shared",
		"__FD_SHARED_PATH__:/storage/emulated/0",
		"Filesystem            1K-blocks     Used Available Use% Mounted on",
		"/dev/fuse             115249152 38416384  76701696  34% /storage/emulated/0",
		"__FD_SEC__:battery",
		"Current Battery Service state:",
		"  AC powered: false",
		"  USB powered: true",
		"  Wireless powered: false",
		"  status: 2",
		"  health: 2",
		"  level: 85",
		"  scale: 100",
		"  temperature: 295",
		"__FD_SEC__:wm_size",
		"Physical size: 1080x2400",
		"Override size: 720x1600",
		"__FD_SEC__:wm_density",
		"Physical density: 420",
		"Override density: 320",
	}, "\n")

	adbExecCount := 0
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			args = expandExecOutTestArgs(t, args)
			adbExecCount++
			script := unquotePosixTestArg(args[5])
			if !strings.Contains(script, "__FD_SEC__:props") {
				t.Fatalf("unexpected script: %s", script)
			}
			return wrapSentinel([]byte(factsOut), 0), nil
		},
	}

	host := makeTestADBHost()
	ans, handled := dispatchADBReadTool(context.Background(), r, host, "file_info", rawArgs(t, map[string]interface{}{}))
	if !handled {
		t.Fatal("dispatchADBReadTool did not handle pathless file_info")
	}
	assertJSONEnvelopeHost(t, ans, "pixel8", "info")
	if ans.ExitCode != 0 {
		t.Fatalf("exitCode=%d msg=%q", ans.ExitCode, ans.Message)
	}
	if adbExecCount != 1 {
		t.Fatalf("device facts should run in 1 batched shell call, got %d", adbExecCount)
	}
	d := ans.Data
	if d["kind"] != "device" || d["model"] != "Pixel 8" || d["manufacturer"] != "Google" || d["device"] != "shiba" ||
		d["serial"] != "EMULATOR-5554" || d["androidVersion"] != "15" || d["sdkInt"] != 35 || d["abi"] != "arm64-v8a" {
		t.Fatalf("unexpected props: %+v", d)
	}
	storage := d["storage"].(map[string]interface{})
	dataSt := storage["data"].(map[string]interface{})
	sharedSt := storage["shared"].(map[string]interface{})
	if dataSt["totalBytes"] != int64(115249152)*1024 || dataSt["freeBytes"] != int64(76701696)*1024 || dataSt["mountPoint"] != "/data" {
		t.Fatalf("unexpected /data storage (wrapped df line): %+v", dataSt)
	}
	if sharedSt["path"] != "/storage/emulated/0" || sharedSt["freeBytes"] != int64(76701696)*1024 {
		t.Fatalf("unexpected shared storage: %+v", sharedSt)
	}
	bat := d["battery"].(map[string]interface{})
	if bat["level"] != 85 || bat["status"] != "charging" || bat["plugged"] != "usb" || bat["health"] != "good" || bat["temperatureC"] != 29.5 {
		t.Fatalf("unexpected battery: %+v", bat)
	}
	scr := d["screen"].(map[string]interface{})
	phys := scr["physical"].(map[string]int)
	ovr := scr["override"].(map[string]int)
	if phys["width"] != 1080 || phys["height"] != 2400 || ovr["width"] != 720 || ovr["height"] != 1600 ||
		scr["physicalDensityDpi"] != 420 || scr["overrideDensityDpi"] != 320 {
		t.Fatalf("unexpected screen: %+v", scr)
	}

	// Path-only flags are refused cleanly on pathless device facts with zero extra adb calls.
	for _, tc := range []struct {
		name string
		args map[string]interface{}
	}{
		{"hash", map[string]interface{}{"hash": "sha256"}},
		{"text", map[string]interface{}{"text": true}},
		{"allow-missing", map[string]interface{}{"allow-missing": true}},
		{"only", map[string]interface{}{"only": "size"}},
		{"empty-path", map[string]interface{}{"path": ""}},
		{"empty-paths", map[string]interface{}{"paths": []string{}}},
	} {
		before := adbExecCount
		bad := r.fileInfo(context.Background(), host, rawArgs(t, tc.args))
		assertJSONEnvelopeHost(t, bad, "pixel8", "info")
		if bad.ExitCode != 10 {
			t.Errorf("%s: exitCode=%d want 10 msg=%q", tc.name, bad.ExitCode, bad.Message)
		}
		if adbExecCount != before {
			t.Errorf("%s: unexpectedly executed %d adb calls", tc.name, adbExecCount-before)
		}
	}
}

func TestADBSystem_MCPValidatePathlessFileInfo(t *testing.T) {
	tools := mcpTestTools(t)
	fi := tools["file_info"]

	// Allowed for Android.
	emptyArgs, err := fi.arguments(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := fi.validateRemoteArgsFor(emptyArgs, true); err != nil {
		t.Fatalf("android pathless file_info rejected: %v", err)
	}
	// Still rejected for Windows SSH.
	if err := fi.validateRemoteArgsFor(emptyArgs, false); err == nil {
		t.Fatal("windows pathless file_info unexpectedly accepted")
	}

	// Path-only options refused on Android pathless file_info.
	for _, bad := range []map[string]interface{}{
		{"hash": "sha256"},
		{"hash": true},
		{"text": true},
		{"allow-missing": true},
	} {
		raw, _ := json.Marshal(bad)
		a, err := fi.arguments(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := fi.validateRemoteArgsFor(a, true); err == nil {
			t.Errorf("android pathless file_info %v unexpectedly accepted", bad)
		}
	}
	// processes is allowed for Android.
	procArgs, err := tools["processes"].arguments(json.RawMessage(`{"name":["chrome"],"details":true,"threads":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := tools["processes"].validateRemoteArgsFor(procArgs, true); err != nil {
		t.Fatalf("android processes rejected: %v", err)
	}
}
