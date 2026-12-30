package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestDeviceLeases_UnconfiguredAndMissingAndFileAsDir(t *testing.T) {
	winHost := remoteHost{Name: "alpha", Kind: remoteHostKindWindows}

	store := loadDeviceLeases("   ")
	if store.Status != devicesLeasesStatusNotConfigured {
		t.Fatalf("status = %q, want %q", store.Status, devicesLeasesStatusNotConfigured)
	}
	if use, lease := store.matchRemoteHost(winHost, "", ""); use != devicesUseUnknown || lease != nil {
		t.Fatalf("unconfigured match = (%q, %+v), want (unknown, nil)", use, lease)
	}

	missing := filepath.Join(t.TempDir(), "does-not-exist")
	store = loadDeviceLeases(missing)
	if store.Status != devicesLeasesStatusUnknown {
		t.Fatalf("missing dir status = %q, want %q", store.Status, devicesLeasesStatusUnknown)
	}
	if use, lease := store.matchRemoteHost(winHost, "", ""); use != devicesUseUnknown || lease != nil {
		t.Fatalf("missing dir match = (%q, %+v), want (unknown, nil)", use, lease)
	}

	filePath := filepath.Join(t.TempDir(), "not-a-dir.txt")
	if err := os.WriteFile(filePath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	store = loadDeviceLeases(filePath)
	if store.Status != devicesLeasesStatusUnknown {
		t.Fatalf("file-as-dir status = %q, want %q", store.Status, devicesLeasesStatusUnknown)
	}
	if use, _ := store.matchRemoteHost(winHost, "", ""); use != devicesUseUnknown {
		t.Fatalf("file-as-dir match = %q, want unknown", use)
	}
}

func TestDeviceLeases_EmptyCleanDirAndIgnoredEntries(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.txt"), []byte("ignore"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	store := loadDeviceLeases(dir)
	if store.Status != devicesLeasesStatusOK || store.UnreadableCount != 0 {
		t.Fatalf("status=%q unreadable=%d, want ok/0", store.Status, store.UnreadableCount)
	}
	use, lease := store.matchRemoteHost(remoteHost{Name: "alpha", Kind: remoteHostKindWindows}, "", "")
	if use != devicesUseFree || lease != nil {
		t.Fatalf("clean empty match = (%q, %+v), want (free, nil)", use, lease)
	}
}

func TestDeviceLeases_Schema1UnixMsBOMAndRFC3339(t *testing.T) {
	dir := t.TempDir()
	fixedNow := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	claimedMs := fixedNow.Add(-10 * time.Minute).UnixMilli()
	lastSeenMs := fixedNow.Add(-2 * time.Minute).UnixMilli()

	savedNow := devicesLeaseNowFn
	savedProbe := devicesLeaseProbeProcessFn
	t.Cleanup(func() {
		devicesLeaseNowFn = savedNow
		devicesLeaseProbeProcessFn = savedProbe
	})
	devicesLeaseNowFn = func() time.Time { return fixedNow }
	devicesLeaseProbeProcessFn = func(pid int) (leaseProcessProbeResult, error) {
		return leaseProcessProbeResult{
			running:   true,
			hasStart:  true,
			startedAt: fixedNow.Add(-30 * time.Minute),
		}, nil
	}

	lease1 := "\xef\xbb\xbf" + `{
		"schema": 1,
		"id": "node:box1",
		"sessionId": "sess-1",
		"holder": "worker-a",
		"project": "demo",
		"host": "host-a",
		"pid": 1234,
		"reason": "ui check",
		"claimedAt": ` + int64String(claimedMs) + `,
		"lastSeenAt": ` + int64String(lastSeenMs) + `
	}`
	lease2 := `{
		"schema": 1,
		"id": "SER-100",
		"sessionId": "sess-2",
		"project": "mobile",
		"pid": 0,
		"reason": "smoke",
		"claimedAt": "2026-12-29T09:50:00Z",
		"lastSeenAt": "2026-12-29T09:55:30Z"
	}`
	if err := os.WriteFile(filepath.Join(dir, "node_box1.json"), []byte(lease1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SER-100.json"), []byte(lease2), 0o600); err != nil {
		t.Fatal(err)
	}

	store := loadDeviceLeases(dir)
	if store.Status != devicesLeasesStatusOK || store.UnreadableCount != 0 {
		t.Fatalf("status=%q unreadable=%d, want ok/0", store.Status, store.UnreadableCount)
	}

	use, got := store.matchRemoteHost(remoteHost{Name: "box1", Kind: remoteHostKindWindows}, "", "")
	if use != devicesUseInUse || got == nil {
		t.Fatalf("box1 match = (%q, %+v), want in-use", use, got)
	}
	if got.ID != "node:box1" || got.SessionID != "sess-1" || got.Holder != "worker-a" || got.Project != "demo" || got.Host != "host-a" || got.PID != 1234 || got.Reason != "ui check" {
		t.Fatalf("unexpected lease1: %+v", got)
	}
	if got.OwnerProcessAlive != devicesOwnerAliveYes {
		t.Fatalf("ownerProcessAlive = %q, want yes", got.OwnerProcessAlive)
	}
	if got.LastActivityAgeSeconds == nil || *got.LastActivityAgeSeconds != 120 {
		t.Fatalf("lastActivityAgeSeconds = %v, want 120", got.LastActivityAgeSeconds)
	}

	use2, got2 := store.matchUnconfiguredADB("ser-100", "")
	if use2 != devicesUseInUse || got2 == nil {
		t.Fatalf("ser-100 match = (%q, %+v), want in-use", use2, got2)
	}
	if got2.OwnerProcessAlive != devicesOwnerAliveUnknown {
		t.Fatalf("pid=0 ownerProcessAlive = %q, want unknown", got2.OwnerProcessAlive)
	}
	if got2.LastActivityAgeSeconds == nil || *got2.LastActivityAgeSeconds != 270 {
		t.Fatalf("lastActivityAgeSeconds = %v, want 270", got2.LastActivityAgeSeconds)
	}

	use3, _ := store.matchRemoteHost(remoteHost{Name: "freebox", Kind: remoteHostKindWindows}, "", "")
	if use3 != devicesUseFree {
		t.Fatalf("unmatched host use = %q, want free", use3)
	}
}

func TestDeviceLeases_CorruptAndLockedFilesDegradeUnknownWhileKeepingValidMatches(t *testing.T) {
	dir := t.TempDir()
	valid := `{"schema":1,"id":"node:busybox","sessionId":"s1","reason":"running","claimedAt":"2026-12-29T09:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "busy.json"), []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}

	corruptCases := []struct {
		name string
		body string
	}{
		{name: "bad_syntax.json", body: `{"schema":1`},
		{name: "bad_schema.json", body: `{"schema":2,"id":"x"}`},
		{name: "missing_id.json", body: `{"schema":1}`},
		{name: "bad_timestamp.json", body: `{"schema":1,"id":"y","claimedAt":"not-a-time"}`},
	}
	for _, tc := range corruptCases {
		p := filepath.Join(dir, tc.name)
		if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		store := loadDeviceLeases(dir)
		if store.Status != devicesLeasesStatusUnknown || store.UnreadableCount != 1 {
			t.Fatalf("%s: status=%q unreadable=%d, want unknown/1", tc.name, store.Status, store.UnreadableCount)
		}
		useBusy, gotBusy := store.matchRemoteHost(remoteHost{Name: "busybox", Kind: remoteHostKindWindows}, "", "")
		if useBusy != devicesUseInUse || gotBusy == nil {
			t.Fatalf("%s: busybox use=%q, want in-use", tc.name, useBusy)
		}
		useOther, _ := store.matchRemoteHost(remoteHost{Name: "otherbox", Kind: remoteHostKindWindows}, "", "")
		if useOther != devicesUseUnknown {
			t.Fatalf("%s: unmatched use=%q, want unknown (never free)", tc.name, useOther)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}

	// OS-locked unreadable .json file (shareMode=0).
	lockedPath := filepath.Join(dir, "locked.json")
	if err := os.WriteFile(lockedPath, []byte(`{"schema":1,"id":"node:locked"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	utf16Path, err := windows.UTF16PtrFromString(lockedPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(utf16Path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(h) })

	store := loadDeviceLeases(dir)
	if store.Status != devicesLeasesStatusUnknown || store.UnreadableCount != 1 {
		t.Fatalf("locked: status=%q unreadable=%d, want unknown/1", store.Status, store.UnreadableCount)
	}
	if use, _ := store.matchRemoteHost(remoteHost{Name: "busybox", Kind: remoteHostKindWindows}, "", ""); use != devicesUseInUse {
		t.Fatalf("locked: busybox use=%q, want in-use", use)
	}
	if use, _ := store.matchRemoteHost(remoteHost{Name: "otherbox", Kind: remoteHostKindWindows}, "", ""); use != devicesUseUnknown {
		t.Fatalf("locked: unmatched use=%q, want unknown", use)
	}
}

func TestDeviceLeases_KeyMatchingRules(t *testing.T) {
	dir := t.TempDir()
	for _, item := range []struct {
		file string
		id   string
	}{
		{"1.json", "Custom-Win"},
		{"2.json", "node:NodeBox"},
		{"3.json", "BareBox"},
		{"4.json", "Custom-And"},
		{"5.json", "SER-CFG"},
		{"6.json", "SER-RT"},
		{"7.json", "avd:Cfg_AVD"},
		{"8.json", "avd:RT_AVD"},
		{"9.json", "avd:PhoneName"},
	} {
		data := `{"schema":1,"id":"` + item.id + `"}`
		if err := os.WriteFile(filepath.Join(dir, item.file), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	store := loadDeviceLeases(dir)
	if store.Status != devicesLeasesStatusOK {
		t.Fatalf("status=%q, want ok", store.Status)
	}

	cases := []struct {
		name      string
		host      remoteHost
		rtSerial  string
		rtAVD     string
		wantMatch string
	}{
		{name: "win explicit leaseKey", host: remoteHost{Name: "NodeBox", Kind: remoteHostKindWindows, LeaseKey: "custom-win"}, wantMatch: "Custom-Win"},
		{name: "win explicit leaseKey does not fall back", host: remoteHost{Name: "NodeBox", Kind: remoteHostKindWindows, LeaseKey: "unmatched-key"}, wantMatch: ""},
		{name: "win node:<name>", host: remoteHost{Name: "nodebox", Kind: remoteHostKindWindows}, wantMatch: "node:NodeBox"},
		{name: "win bare <name>", host: remoteHost{Name: "barebox", Kind: remoteHostKindWindows}, wantMatch: "BareBox"},
		{name: "android leaseKey", host: remoteHost{Name: "PhoneName", Kind: remoteHostKindAndroid, LeaseKey: "custom-and", Serial: "SER-CFG"}, wantMatch: "Custom-And"},
		{name: "android configured serial", host: remoteHost{Name: "PhoneName", Kind: remoteHostKindAndroid, Serial: "ser-cfg"}, wantMatch: "SER-CFG"},
		{name: "android runtime serial", host: remoteHost{Name: "PhoneName", Kind: remoteHostKindAndroid}, rtSerial: "ser-rt", wantMatch: "SER-RT"},
		{name: "android configured avd", host: remoteHost{Name: "PhoneName", Kind: remoteHostKindAndroid, AVD: "cfg_avd"}, wantMatch: "avd:Cfg_AVD"},
		{name: "android runtime avd", host: remoteHost{Name: "PhoneName", Kind: remoteHostKindAndroid}, rtAVD: "rt_avd", wantMatch: "avd:RT_AVD"},
		{name: "android avd:<name>", host: remoteHost{Name: "phonename", Kind: remoteHostKindAndroid}, wantMatch: "avd:PhoneName"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			use, got := store.matchRemoteHost(tc.host, tc.rtSerial, tc.rtAVD)
			if tc.wantMatch == "" {
				if use != devicesUseFree || got != nil {
					t.Fatalf("got (%q, %+v), want free", use, got)
				}
				return
			}
			if use != devicesUseInUse || got == nil || got.ID != tc.wantMatch {
				t.Fatalf("got (%q, %+v), want id %q", use, got, tc.wantMatch)
			}
		})
	}

	if use, got := store.matchUnconfiguredADB("ser-rt", ""); use != devicesUseInUse || got == nil || got.ID != "SER-RT" {
		t.Fatalf("unconfigured serial match = (%q, %+v)", use, got)
	}
	if use, got := store.matchUnconfiguredADB("unknown-ser", "RT_AVD"); use != devicesUseInUse || got == nil || got.ID != "avd:RT_AVD" {
		t.Fatalf("unconfigured avd match = (%q, %+v)", use, got)
	}
	if use, _ := store.matchUnconfiguredADB("unknown-ser", "unknown-avd"); use != devicesUseFree {
		t.Fatalf("unconfigured unmatched = %q, want free", use)
	}
}

func TestDeviceLeases_TranscriptModTimeAndFutureSkew(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	newer := now.Add(-30 * time.Second)
	if err := os.Chtimes(transcript, newer, newer); err != nil {
		t.Fatal(err)
	}

	savedNow := devicesLeaseNowFn
	t.Cleanup(func() { devicesLeaseNowFn = savedNow })
	devicesLeaseNowFn = func() time.Time { return now }

	body1 := `{"schema":1,"id":"a","claimedAt":"2026-12-29T11:00:00Z","lastSeenAt":"2026-12-29T11:50:00Z","transcriptPath":` + jsonQuote(transcript) + `}`
	body2 := `{"schema":1,"id":"b","claimedAt":"2026-12-29T11:58:00Z","transcriptPath":"Z:\\missing\\no-such-file.jsonl"}`
	body3 := `{"schema":1,"id":"c","claimedAt":"2026-12-29T12:05:00Z"}`
	for name, body := range map[string]string{"a.json": body1, "b.json": body2, "c.json": body3} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	store := loadDeviceLeases(dir)
	if store.Status != devicesLeasesStatusOK {
		t.Fatalf("status=%q, want ok", store.Status)
	}
	a := store.ByID["a"]
	if a.LastActivityAgeSeconds == nil || *a.LastActivityAgeSeconds != 30 {
		t.Fatalf("a.LastActivityAgeSeconds=%v, want 30", a.LastActivityAgeSeconds)
	}
	b := store.ByID["b"]
	if b.LastActivityAgeSeconds == nil || *b.LastActivityAgeSeconds != 120 {
		t.Fatalf("b.LastActivityAgeSeconds=%v, want 120", b.LastActivityAgeSeconds)
	}
	c := store.ByID["c"]
	if c.LastActivityAgeSeconds == nil || *c.LastActivityAgeSeconds != 0 {
		t.Fatalf("c.LastActivityAgeSeconds=%v, want 0 (clamped)", c.LastActivityAgeSeconds)
	}
}

func TestDeviceLeases_OwnerProcessAliveLiveAndSeams(t *testing.T) {
	now := time.Now().UTC()
	pid := os.Getpid()

	// Live probe against current process with claimedAt=now -> "yes".
	if got := evaluateLeaseOwnerAlive(pid, now); got != devicesOwnerAliveYes {
		t.Fatalf("live own pid claimed now = %q, want yes", got)
	}
	// Live PID-reuse probe against current process with claimedAt 24h earlier -> "no".
	if got := evaluateLeaseOwnerAlive(pid, now.Add(-24*time.Hour)); got != devicesOwnerAliveNo {
		t.Fatalf("live own pid claimed 24h ago = %q, want no", got)
	}

	savedProbe := devicesLeaseProbeProcessFn
	t.Cleanup(func() { devicesLeaseProbeProcessFn = savedProbe })
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	if got := evaluateLeaseOwnerAlive(0, base); got != devicesOwnerAliveUnknown {
		t.Fatalf("pid=0 = %q, want unknown", got)
	}
	devicesLeaseProbeProcessFn = func(int) (leaseProcessProbeResult, error) {
		return leaseProcessProbeResult{running: true, hasStart: true, startedAt: base}, nil
	}
	if got := evaluateLeaseOwnerAlive(42, time.Time{}); got != devicesOwnerAliveUnknown {
		t.Fatalf("missing claimedAt = %q, want unknown", got)
	}
	devicesLeaseProbeProcessFn = func(int) (leaseProcessProbeResult, error) {
		return leaseProcessProbeResult{running: false}, nil
	}
	if got := evaluateLeaseOwnerAlive(42, base); got != devicesOwnerAliveNo {
		t.Fatalf("dead pid = %q, want no", got)
	}
	devicesLeaseProbeProcessFn = func(int) (leaseProcessProbeResult, error) {
		return leaseProcessProbeResult{}, errors.New("access denied")
	}
	if got := evaluateLeaseOwnerAlive(42, base); got != devicesOwnerAliveUnknown {
		t.Fatalf("probe error = %q, want unknown", got)
	}
	// Exact boundary: startedAt == claimedAt + 1m -> "yes".
	devicesLeaseProbeProcessFn = func(int) (leaseProcessProbeResult, error) {
		return leaseProcessProbeResult{running: true, hasStart: true, startedAt: base.Add(time.Minute)}, nil
	}
	if got := evaluateLeaseOwnerAlive(42, base); got != devicesOwnerAliveYes {
		t.Fatalf("exact +1m boundary = %q, want yes", got)
	}
	// Past boundary: startedAt == claimedAt + 1m1s -> "no".
	devicesLeaseProbeProcessFn = func(int) (leaseProcessProbeResult, error) {
		return leaseProcessProbeResult{running: true, hasStart: true, startedAt: base.Add(time.Minute + time.Second)}, nil
	}
	if got := evaluateLeaseOwnerAlive(42, base); got != devicesOwnerAliveNo {
		t.Fatalf("past +1m1s boundary = %q, want no", got)
	}
}

// A lease FileDO wrote names the agent process in ownerPid; pid is the filedo
// process that has already ended.
func TestDeviceLeases_OwnerPidDecidesOwnerAlive(t *testing.T) {
	const endedPID = 0x7FFFFFFC
	dir := t.TempDir()
	cfg := testLeaseDevicesCfg(dir)
	res, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: cfg,
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-a", Project: "p", SelfPID: endedPID, OwnerPID: os.Getpid()},
		Targets: []string{"dev1"},
	})
	if err != nil || res.Outcome != deviceLeaseOutcomeClaimed {
		t.Fatalf("claim = (%+v, %v)", res, err)
	}
	if res.Identity.OwnerPIDStartTicks <= 0 {
		t.Fatalf("identity has no start ticks: %+v", res.Identity)
	}
	if got := loadDeviceLeases(dir).ByID["dev1"].OwnerProcessAlive; got != devicesOwnerAliveYes {
		t.Fatalf("live agent, ended filedo process: %q, want yes", got)
	}

	nowMs := int64String(time.Now().UnixMilli())
	self := int64String(int64(os.Getpid()))
	for name, tc := range map[string]struct{ fields, want string }{
		"owner ended":      {`"pid":` + self + `,"ownerPid":2147483644`, devicesOwnerAliveNo},
		"owner pid reused": {`"pid":` + self + `,"ownerPid":` + self + `,"ownerPidStartTicks":1`, devicesOwnerAliveNo},
		"no start ticks":   {`"pid":2147483644,"ownerPid":` + self, devicesOwnerAliveYes},
		"owner pid zero":   {`"pid":` + self + `,"ownerPid":0`, devicesOwnerAliveYes},
	} {
		lease, err := parseDeviceLease([]byte(`{"schema":1,"id":"dev1","sessionId":"s","claimedAt":`+nowMs+`,`+tc.fields+`}`), time.Now())
		if err != nil || lease.OwnerProcessAlive != tc.want {
			t.Errorf("%s: (%q, %v), want %q", name, lease.OwnerProcessAlive, err, tc.want)
		}
	}
}

func TestDeviceLeases_ByteForByteImmutable(t *testing.T) {
	dir := t.TempDir()
	files := map[string][]byte{
		"node_box1.json": []byte(`{"schema":1,"id":"node:box1","sessionId":"s1","reason":"test","claimedAt":1700000000000}`),
		"corrupt.json":   []byte(`{bad`),
		"note.txt":       []byte("untouched"),
	}
	type snap struct {
		data    []byte
		modTime time.Time
	}
	before := make(map[string]snap, len(files))
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, body, 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		before[name] = snap{data: body, modTime: info.ModTime()}
	}

	store := loadDeviceLeases(dir)
	_, _ = store.matchRemoteHost(remoteHost{Name: "box1", Kind: remoteHostKindWindows}, "", "")
	_, _ = store.matchRemoteHost(remoteHost{Name: "box2", Kind: remoteHostKindWindows}, "", "")
	_, _ = store.matchUnconfiguredADB("ser-1", "avd1")

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(before) {
		t.Fatalf("entry count changed: got %d, want %d", len(entries), len(before))
	}
	for _, entry := range entries {
		want, ok := before[entry.Name()]
		if !ok {
			t.Fatalf("unexpected file created: %q", entry.Name())
		}
		p := filepath.Join(dir, entry.Name())
		gotBytes, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(gotBytes, want.data) {
			t.Fatalf("file %q modified: got %q, want %q", entry.Name(), gotBytes, want.data)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(want.modTime) {
			t.Fatalf("file %q modTime changed: got %v, want %v", entry.Name(), info.ModTime(), want.modTime)
		}
	}
}

func int64String(v int64) string {
	b := make([]byte, 0, 20)
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		b = append(b, byte('0'+v%10))
		v /= 10
	}
	if neg {
		b = append(b, '-')
	}
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

func jsonQuote(s string) string {
	var buf bytes.Buffer
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			buf.WriteString(`\\`)
		case '"':
			buf.WriteString(`\"`)
		default:
			buf.WriteRune(r)
		}
	}
	buf.WriteByte('"')
	return buf.String()
}
