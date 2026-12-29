package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestQueryPathOrderShadowAndBroken(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	missing := filepath.Join(first, "gone")
	file := filepath.Join(first, "plain.txt")
	for _, p := range []string{filepath.Join(first, "tool.cmd"), filepath.Join(second, "tool.exe"), filepath.Join(second, "tool.cmd"), file} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(first, "tool.exe"), 0o700); err != nil { // a folder never runs
		t.Fatal(err)
	}
	t.Setenv("PATH", strings.Join([]string{missing, first, first + `\`, file, second}, ";"))
	t.Setenv("PATHEXT", ".EXE;.CMD")
	data, _, err := queryPath(context.Background(), []string{"TOOL"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range data["matches"].([]queryPathMatch) {
		got = append(got, fmt.Sprintf("%d %s %v", m.Position, strings.ToLower(filepath.Base(m.Path)), m.Wins))
	}
	if want := "2 tool.cmd true|5 tool.exe false|5 tool.cmd false"; strings.Join(got, "|") != want {
		t.Errorf("matches = %q, want %q", strings.Join(got, "|"), want)
	}
	broken := data["brokenFolders"].([]queryPathFolder)
	if len(broken) != 2 || broken[0].State != "missing" || broken[1].State != "not-a-folder" {
		t.Errorf("broken = %+v", broken)
	}
	data, _, err = queryPath(context.Background(), nil)
	if folders := data["folders"].([]queryPathFolder); err != nil || len(folders) != 5 || folders[2].DuplicateOf != 2 {
		t.Errorf("folders = %+v, err %v", folders, err)
	}
	data, _, err = queryPath(context.Background(), []string{"no-such-tool"})
	if err != nil || len(data["matches"].([]queryPathMatch)) != 0 {
		t.Errorf("absent program: %v, err %v; want an empty list and no error", data["matches"], err)
	}
	if _, _, err = queryPath(context.Background(), []string{`C:\x\tool`}); failureExitCode(err) != 10 {
		t.Errorf("a path was accepted: %v", err)
	}
}

func TestQueryPathScanMatchesProbes(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "first")
	aliasDir := filepath.Join(root, "Microsoft", "WindowsApps")
	linkDir := filepath.Join(root, "links")
	unlistable := filepath.Join(root, "unlistable")
	for _, d := range []string{first, aliasDir, linkDir, unlistable} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Duplicate folder, multiple PATHEXT matches, and a zero-byte Store alias.
	if err := os.WriteFile(filepath.Join(first, "tool.cmd"), []byte("echo ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first, "tool.exe"), []byte("exe-body"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(aliasDir, "tool.exe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Hard link grown through the original name so directory metadata can lag.
	target := filepath.Join(root, "target.bin")
	if err := os.WriteFile(target, []byte("small"), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(linkDir, "tool.exe")
	if err := os.Link(target, linked); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("grown-past-initial-size"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Name containing '~' uses the probe fallback.
	tilde := filepath.Join(first, "my~1.cmd")
	if err := os.WriteFile(tilde, []byte("tilde"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Unlistable folder that still allows direct traversal of known names.
	unlistableTool := filepath.Join(unlistable, "tool.cmd")
	if err := os.WriteFile(unlistableTool, []byte("hidden"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("icacls", unlistable, "/deny", "*S-1-1-0:(RD)").Run(); err == nil {
		t.Cleanup(func() { _ = exec.Command("icacls", unlistable, "/remove:d", "*S-1-1-0").Run() })
		if _, serr := queryPathScanFolder(unlistable, "tool*", map[string]bool{"tool.cmd": true}); serr == nil {
			t.Errorf("expected scan error for unlistable folder %s", unlistable)
		}
	}

	if queryPathCanScan("my~1") || queryPathCanScan("tool.") || queryPathCanScan("tool ") || !queryPathCanScan("tool") {
		t.Errorf("queryPathCanScan gave unexpected result")
	}
	if _, err := queryPathScanFolder(filepath.Join(root, "missing-dir"), "tool*", map[string]bool{"tool.exe": true}); err == nil {
		t.Errorf("expected error when scanning a missing folder")
	}
	// Multi-name scan readiness for FILEDO-1610.
	if err := os.WriteFile(filepath.Join(first, "other.bat"), []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	multi, err := queryPathScanFolder(first, "*", map[string]bool{"tool.exe": true, "other.bat": true, "absent.exe": true})
	if err != nil || !multi["tool.exe"] || !multi["other.bat"] || multi["absent.exe"] {
		t.Errorf("multi-name scan = %v, err %v", multi, err)
	}

	t.Setenv("PATH", strings.Join([]string{first, first + `\`, aliasDir, linkDir, unlistable}, ";"))
	t.Setenv("PATHEXT", ".EXE;.CMD")
	for _, name := range []string{"tool", "my~1"} {
		data, _, err := queryPath(context.Background(), []string{name})
		if err != nil {
			t.Fatalf("queryPath(%q): %v", name, err)
		}
		got := data["matches"].([]queryPathMatch)
		var causes causeKeeper
		folders := queryPathFolders(os.Getenv("PATH"), &causes)
		names := queryProgramNames(name, os.Getenv("PATHEXT"))
		want := make([]queryPathMatch, 0)
		for _, f := range folders {
			if f.State != "ok" || f.DuplicateOf != 0 {
				continue
			}
			queryPathCheckNames(f, names, &causes, &want)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("queryPath(%q) mismatch:\n got: %+v\nwant: %+v", name, got, want)
		}
		if name == "tool" {
			foundAlias, foundLink := false, false
			for _, m := range got {
				if strings.EqualFold(m.Path, filepath.Join(aliasDir, "tool.exe")) && m.AppAlias {
					foundAlias = true
				}
				if strings.EqualFold(m.Path, linked) && m.SizeBytes == int64(len("grown-past-initial-size")) {
					foundLink = true
				}
			}
			if !foundAlias || !foundLink {
				t.Errorf("tool matches missing alias (%v) or updated hard-link size (%v): %+v", foundAlias, foundLink, got)
			}
		}
	}
}

func TestQuerySecretNames(t *testing.T) {
	for name, want := range map[string]bool{
		"MY_API_TOKEN": true, "DB_PASSWORD": true, "STRIPE_KEY": true, "ProductKey": true, "clientSecret": true, "DigitalProductId4": true,
		"KEYBOARD": false, "MONKEY_HOME": false, "PATH": false, "ProductName": false, "PIPELINE": false,
	} {
		if got := querySecretName(name); got != want {
			t.Errorf("querySecretName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestQueryEnvMasksByDefault(t *testing.T) {
	t.Setenv("FILEDO_T959_TOKEN", "fake-value")
	t.Setenv("FILEDO_T959_URL", "https://bob:hunter2@example.invalid/x")
	t.Setenv("FILEDO_T959_PLAIN", "plain")
	read := func(args ...string) (string, string) {
		data, lines, err := queryEnv(context.Background(), args)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, v := range data["variables"].([]queryEnvVar) {
			out = append(out, fmt.Sprintf("%s=%s/%v", v.Name, v.Value, v.Masked))
		}
		return strings.Join(out, " "), strings.Join(lines, "\n")
	}
	got, text := read("--match", "filedo_t959")
	want := "FILEDO_T959_PLAIN=plain/false FILEDO_T959_TOKEN=***/true FILEDO_T959_URL=https://bob:***@example.invalid/x/true"
	if got != want {
		t.Errorf("masked answer = %q, want %q", got, want)
	}
	if strings.Contains(text, "fake-value") || strings.Contains(text, "hunter2") {
		t.Errorf("a secret reached the text: %q", text)
	}
	if got, _ = read("filedo_t959_token", "--reveal"); got != "FILEDO_T959_TOKEN=fake-value/false" {
		t.Errorf("--reveal answer = %q", got)
	}
	if got, _ = read("FILEDO_T959_ABSENT"); got != "" {
		t.Errorf("absent variable gave %q", got)
	}
}

func TestQueryRegistryTypesMaskAndMissing(t *testing.T) {
	path := fmt.Sprintf(`Software\FileDO-test-959-%d`, os.Getpid())
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		k.Close()
		_ = registry.DeleteKey(registry.CURRENT_USER, path+`\Sub`)
		_ = registry.DeleteKey(registry.CURRENT_USER, path)
	}()
	sub, _, err := registry.CreateKey(k, "Sub", registry.READ)
	if err != nil {
		t.Fatal(err)
	}
	sub.Close()
	long := strings.Repeat("long ", 1000)
	for _, err := range []error{
		k.SetStringValue("", "unnamed"), k.SetStringValue("Name", long), k.SetExpandStringValue("Dir", "%TEMP%"),
		k.SetDWordValue("TokenCount", 7), k.SetQWordValue("Big", 1<<40), k.SetStringsValue("List", []string{"a", "b"}),
		k.SetBinaryValue("Raw", []byte{1, 255}), k.SetStringValue("Password", "hunter2"), k.SetBinaryValue("LicenseKey", []byte{9}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	data, lines, err := queryRegistry(context.Background(), []string{`HKCU:\` + path})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, v := range data["values"].([]queryRegistryValue) {
		got[v.Name] = fmt.Sprintf("%s %v %v", v.Type, v.Value, v.Masked)
	}
	for name, want := range map[string]string{
		"(Default)": "REG_SZ unnamed false", "Name": "REG_SZ " + long + " false", "Dir": "REG_EXPAND_SZ %TEMP% false",
		"TokenCount": "REG_DWORD 7 false", "Big": "REG_QWORD 1099511627776 false", "List": "REG_MULTI_SZ [a b] false",
		"Raw": "REG_BINARY 01ff false", "Password": "REG_SZ *** true", "LicenseKey": "REG_BINARY *** true",
	} {
		if got[name] != want {
			t.Errorf("%s = %.80q, want %.80q", name, got[name], want)
		}
	}
	if keys := data["subkeys"].([]string); len(keys) != 1 || keys[0] != "Sub" {
		t.Errorf("subkeys = %v", keys)
	}
	if strings.Contains(strings.Join(lines, "\n"), "hunter2") {
		t.Error("a password reached the text")
	}
	data, _, err = queryRegistry(context.Background(), []string{`HKEY_CURRENT_USER\` + path, "--limit", "1"})
	if err != nil || data["truncated"] != true || len(data["values"].([]queryRegistryValue)) != 1 {
		t.Errorf("--limit 1: %+v, err %v", data, err)
	}
	deep, _, err := registry.CreateKey(k, `Sub\Deep`, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.DeleteKey(registry.CURRENT_USER, path+`\Sub\Deep`) }() // runs before the parents go
	err = deep.SetStringValue("Password", "hunter3")
	deep.Close()
	if err != nil {
		t.Fatal(err)
	}
	data, lines, err = queryRegistry(context.Background(), []string{`HKCU\` + path, "--recurse"})
	if err != nil {
		t.Fatal(err)
	}
	tree := data["tree"].([]queryRegistryKey)
	if len(tree) != 2 || data["truncated"] != false || tree[1].Key != `HKCU\`+path+`\Sub\Deep` ||
		len(tree[1].Values) != 1 || tree[1].Values[0].Value != queryMasked {
		t.Errorf("--recurse: %+v, truncated %v", tree, data["truncated"])
	}
	if strings.Contains(strings.Join(lines, "\n"), "hunter3") {
		t.Error("a password of a subkey reached the text")
	}
	data, _, err = queryRegistry(context.Background(), []string{`HKCU\` + path, "--recurse", "--limit", "1"})
	if err != nil || data["truncated"] != true || len(data["tree"].([]queryRegistryKey)) != 1 {
		t.Errorf("--recurse --limit 1: %+v, err %v", data, err)
	}
	if _, _, err = queryRegistry(context.Background(), []string{`HKCU\` + path, "--recurse", "--value", "Name"}); failureExitCode(err) != 10 {
		t.Errorf("--recurse with --value was accepted: %v", err)
	}

	for _, args := range [][]string{{`HKCU\` + path + `\Gone`}, {`HKCU\` + path, "--value", "Gone"}} {
		if data, _, err = queryRegistry(context.Background(), args); failureExitCode(err) != 11 || data["status"] != "not-found" {
			t.Errorf("%v: %v, err %v; want not-found, exit 11", args, data, err)
		}
	}
	if _, _, err = queryRegistry(context.Background(), []string{`C:\Windows`}); failureExitCode(err) != 10 {
		t.Errorf("a folder was accepted as a key: %v", err)
	}
}

func TestQueryServicesAndProgram(t *testing.T) {
	data, _, err := queryServices(context.Background(), []string{"--match", "eventlog", "--state", "running"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range data["services"].([]queryService) {
		if strings.EqualFold(s.Name, "EventLog") {
			found = s.PID != 0 && s.Startup == "automatic" && strings.HasSuffix(strings.ToLower(s.Executable), `\svchost.exe`) &&
				s.Win32ExitCode == 0 && s.ServiceSpecificExitCode == nil
		}
	}
	if !found {
		t.Errorf("the EventLog service is missing or wrong: %+v", data["services"])
	}
	for _, tc := range []struct {
		name     string
		status   windows.SERVICE_STATUS_PROCESS
		wantWin  uint32
		wantSpec uint32
		hasSpec  bool
	}{
		{"running", windows.SERVICE_STATUS_PROCESS{Win32ExitCode: 0}, 0, 0, false},
		{"never-started-ignores-spec", windows.SERVICE_STATUS_PROCESS{Win32ExitCode: 1077, ServiceSpecificExitCode: 99}, 1077, 0, false},
		{"service-specific-nonzero", windows.SERVICE_STATUS_PROCESS{Win32ExitCode: uint32(windows.ERROR_SERVICE_SPECIFIC_ERROR), ServiceSpecificExitCode: 42}, 1066, 42, true},
		{"service-specific-zero", windows.SERVICE_STATUS_PROCESS{Win32ExitCode: uint32(windows.ERROR_SERVICE_SPECIFIC_ERROR), ServiceSpecificExitCode: 0}, 1066, 0, true},
	} {
		var s queryService
		fillQueryServiceExitCodes(&s, tc.status)
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("%s: marshal: %v", tc.name, err)
		}
		var row map[string]any
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatalf("%s: unmarshal: %v", tc.name, err)
		}
		if win, ok := row["win32ExitCode"].(float64); !ok || uint32(win) != tc.wantWin {
			t.Errorf("%s: win32ExitCode = %v (present=%v), want %d", tc.name, row["win32ExitCode"], ok, tc.wantWin)
		}
		specVal, hasSpec := row["serviceSpecificExitCode"]
		if hasSpec != tc.hasSpec {
			t.Errorf("%s: serviceSpecificExitCode present=%v (%v), want %v", tc.name, hasSpec, specVal, tc.hasSpec)
		} else if hasSpec {
			if spec, ok := specVal.(float64); !ok || uint32(spec) != tc.wantSpec {
				t.Errorf("%s: serviceSpecificExitCode = %v, want %d", tc.name, specVal, tc.wantSpec)
			}
		}
	}
	for line, want := range map[string]string{
		`"C:\Program Files\A b\s.exe" --token x`: `C:\Program Files\A b\s.exe`,
		`C:\Program Files\A b\S.EXE -k y`:        `C:\Program Files\A b\S.EXE`,
		`system32\x.sys arg`:                     `system32\x.sys`,
		"":                                       "",
	} {
		if got := queryCommandProgram(line); got != want {
			t.Errorf("queryCommandProgram(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestQueryTasksAnswers(t *testing.T) {
	data, _, err := queryTasks(context.Background(), []string{"--match", `\Microsoft\Windows\`})
	if err != nil {
		t.Fatal(err)
	}
	tasks := data["tasks"].([]queryTask)
	if len(tasks) == 0 {
		t.Fatal("no Windows task was listed")
	}
	for _, task := range tasks {
		if !strings.HasPrefix(task.Path, `\Microsoft\Windows\`) || task.Name == "" || (task.LastRunAt == "") != (task.LastResult == nil) {
			t.Errorf("task %+v", task)
		}
	}
}

func TestQueryEventsFilterAndRead(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	o, err := parseQueryEventsArgs([]string{"--source", "Application Error", "--level", "error,Information", "--id=1000,1001", "--last", "2h", "--limit", "5"}, now, time.UTC)
	want := "*[System[Provider[@Name='Application Error'] and (Level=2 or Level=4 or Level=0) and (EventID=1000 or EventID=1001) and " +
		"TimeCreated[@SystemTime>='2026-12-23T08:00:00.000Z' and @SystemTime<='2026-12-23T10:00:00.000Z']]]"
	if err != nil || o.filter != want || o.limit != 5 || strings.Join(o.logs, ",") != "Application,System" {
		t.Errorf("opts = %+v, err %v", o, err)
	}
	for _, bad := range [][]string{{"--source", "a' or '1"}, {"--level", "loud"}, {"--id", "x"}, {"--last", "7"}, {"--last", "1h", "--from", "09:00"},
		{"--limit", "0"}, {"--from", "09:00", "--to", "08:00"}, {"extra"}, {"--log"}} {
		if _, err := parseQueryEventsArgs(bad, now, time.UTC); failureExitCode(err) != 10 {
			t.Errorf("%v: err %v, want exit 10", bad, err)
		} else if strings.Contains(err.Error(), "query past") {
			t.Errorf("%v points at another command: %v", bad, err)
		}
	}
	data, _, err := queryEvents(context.Background(), []string{"--log", "system", "--last", "90d", "--limit", "3"})
	if err != nil {
		t.Fatal(err)
	}
	events := data["events"].([]queryEvent)
	if len(events) == 0 || len(events) > 3 {
		t.Fatalf("%d events, want 1..3", len(events))
	}
	for i, e := range events {
		if e.Log != "System" || e.Source == "" || e.Time == "" || i > 0 && e.At.After(events[i-1].At) {
			t.Errorf("event %d: %+v", i, e)
		}
	}
	if _, _, err = queryEvents(context.Background(), []string{"--log", "FileDO-No-Such-Log"}); failureExitCode(err) != 11 {
		t.Errorf("unknown log: %v, want exit 11", err)
	}
}

func TestQueryAppsReadsSources(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SCOOP", root)
	t.Setenv("SCOOP_GLOBAL", filepath.Join(root, "none"))
	current := filepath.Join(root, "apps", "t959", "current")
	if err := os.MkdirAll(current, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(current, "manifest.json"), []byte(`{"version":"1.2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ChocolateyInstall", filepath.Join(root, "none"))
	data, _, err := queryApps(context.Background(), []string{"--source", "scoop"})
	apps := data["apps"].([]queryApp)
	if err != nil || len(apps) != 1 || apps[0].Version != "1.2" || apps[0].Scope != "user" {
		t.Errorf("scoop apps = %+v, err %v", apps, err)
	}
	data, _, err = queryApps(context.Background(), []string{"--source", "chocolatey"})
	if src := data["sources"].([]queryAppSource); err != nil || src[0].Status != "absent" {
		t.Errorf("chocolatey = %+v, err %v; want absent and no error", src, err)
	}
	if data, _, err = queryApps(context.Background(), []string{"--source", "desktop"}); err != nil || len(data["apps"].([]queryApp)) == 0 {
		t.Errorf("desktop apps = %v, err %v", data["apps"], err)
	}
}

func TestQueryAppsAllEntries(t *testing.T) {
	data, _, err := queryApps(context.Background(), []string{"--source", "desktop"})
	if err != nil {
		t.Fatal(err)
	}
	listed := len(data["apps"].([]queryApp))
	if data, _, err = queryApps(context.Background(), []string{"--all-entries"}); err != nil {
		t.Fatal(err)
	}
	every := data["apps"].([]queryApp)
	coded := 0
	for _, a := range every {
		if a.ProductCode != "" {
			coded++
		}
	}
	if len(every) <= listed || coded == 0 || len(data["sources"].([]queryAppSource)) != 1 {
		t.Errorf("every entry = %d (listed %d), %d with a product code", len(every), listed, coded)
	}
	if _, _, err = queryApps(context.Background(), []string{"--all-entries", "--source", "scoop"}); err == nil {
		t.Error("--all-entries with --source scoop must be refused")
	}
}

func TestQueryDevicesIdentifiers(t *testing.T) {
	data, _, err := queryDevices(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, d := range data["devices"].([]queryDevice) {
		if d.InstanceID == "" || d.Status == "unknown" || seen[d.InstanceID] {
			t.Errorf("device without its own identifier or status: %+v", d)
		}
		seen[d.InstanceID] = true
	}
}

func TestWaitDevice(t *testing.T) {
	stick := queryDevice{Name: "Test stick", InstanceID: `USB\VID_1234&PID_5678\A1`, HardwareIDs: []string{`USB\VID_1234`}}
	old := waitReadDevicesFn
	t.Cleanup(func() { waitReadDevicesFn = old })
	calls := 0
	appearAt := func(n int, before, after []queryDevice, err error) {
		calls = 0
		waitReadDevicesFn = func(context.Context) ([]queryDevice, error) {
			if calls++; calls >= n {
				return after, err
			}
			return before, nil
		}
	}
	args := []string{"--device", "vid_1234", "--timeout", "3s", "--poll", "10ms"}

	appearAt(3, nil, []queryDevice{stick}, nil)
	if ans, code := runWaitJSONForTest(t, args); code != 0 || calls != 3 || ans.Data["condition"] != "device-present" {
		t.Errorf("appear: exit %d after %d reads, data %v", code, calls, ans.Data)
	}
	appearAt(2, []queryDevice{stick}, nil, nil)
	if _, code := runWaitJSONForTest(t, append(args, "--absent")); code != 0 || calls != 2 {
		t.Errorf("disappear: exit %d after %d reads", code, calls)
	}
	appearAt(1, nil, nil, nil)
	if ans, code := runWaitJSONForTest(t, []string{"--device", "x", "--timeout", "50ms", "--poll", "10ms"}); code != 2 || ans.Reason != reasonTimeout {
		t.Errorf("timeout: exit %d, reason %q", code, ans.Reason)
	}
	appearAt(1, nil, []queryDevice{}, errors.New("the list broke off"))
	if _, code := runWaitJSONForTest(t, append(args, "--absent")); code == 0 {
		t.Error("a broken device list was taken for an absent device")
	}
	for _, bad := range [][]string{{"--device", "x"}, {"--device", "x", "--pid", "4", "--timeout", "1s"}, {"--device", "x", "--stable", "--timeout", "1s"}, {"--device", "x", "C:\\a", "--timeout", "1s"}} {
		if _, err := parseWaitArgs(bad); failureExitCode(err) != 10 {
			t.Errorf("%v: err %v, want exit 10", bad, err)
		}
	}
}
