//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestADB_BinaryPathDiscovery(t *testing.T) {
	t.Run("configured regular file wins over PATH", func(t *testing.T) {
		dir := t.TempDir()
		adbFile := filepath.Join(dir, "adb.exe")
		if err := os.WriteFile(adbFile, []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
		lookCalled := false
		r := &adbRunner{
			Config: remoteHostsConfig{ADBPath: adbFile},
			LookPath: func(string) (string, error) {
				lookCalled = true
				return "", errors.New("should not be called")
			},
		}
		got, err := r.binaryPath(r.Config)
		if err != nil {
			t.Fatalf("binaryPath() error = %v", err)
		}
		if got != adbFile {
			t.Fatalf("got %q, want %q", got, adbFile)
		}
		if lookCalled {
			t.Fatal("LookPath was called even though adbPath was configured")
		}
	})

	t.Run("missing configured adbPath fails clearly without fallback", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing-adb.exe")
		lookCalled := false
		r := &adbRunner{
			Config: remoteHostsConfig{ADBPath: missing},
			LookPath: func(string) (string, error) {
				lookCalled = true
				return `C:\Android\adb.exe`, nil
			},
		}
		_, err := r.binaryPath(r.Config)
		if !isADBErrorKind(err, adbErrNotFound) {
			t.Fatalf("got err=%v, want adbErrNotFound", err)
		}
		for _, want := range []string{missing, "cli-settings.json", "never falls back"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q missing %q", err.Error(), want)
			}
		}
		if lookCalled {
			t.Fatal("must not fall back to PATH when configured adbPath is missing")
		}
	})

	t.Run("configured directory rejected", func(t *testing.T) {
		dir := t.TempDir()
		_, err := adbBinaryPath(remoteHostsConfig{ADBPath: dir})
		if !isADBErrorKind(err, adbErrNotFound) {
			t.Fatalf("got err=%v, want adbErrNotFound", err)
		}
		if !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("PATH lookup succeeds when adbPath unset", func(t *testing.T) {
		r := &adbRunner{
			LookPath: func(file string) (string, error) {
				if file != "adb" {
					t.Fatalf("LookPath(%q), want adb", file)
				}
				return `C:\PlatformTools\adb.exe`, nil
			},
		}
		got, err := r.binaryPath(remoteHostsConfig{})
		if err != nil || got != `C:\PlatformTools\adb.exe` {
			t.Fatalf("got (%q, %v)", got, err)
		}
	})

	t.Run("missing PATH adb fails clearly without downloading", func(t *testing.T) {
		r := &adbRunner{
			LookPath: func(string) (string, error) {
				return "", errors.New("not found")
			},
		}
		_, err := r.binaryPath(remoteHostsConfig{})
		if !isADBErrorKind(err, adbErrNotFound) {
			t.Fatalf("got err=%v, want adbErrNotFound", err)
		}
		for _, want := range []string{"PATH", "adbPath", "cli-settings.json", "never downloads"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q missing %q", err.Error(), want)
			}
		}
	})
}

func TestADB_ForbiddenServerSubcommands(t *testing.T) {
	forbidden := [][]string{
		{"kill-server"},
		{"start-server"},
		{"reconnect"},
		{"root"},
		{"unroot"},
		{"usb"},
		{"tcpip", "5555"},
		{"-s", "emulator-5554", "kill-server"},
		{"-P", "5037", "start-server"},
		{"-H", "localhost", "-P", "5037", "reconnect"},
	}
	for _, args := range forbidden {
		execCalled := false
		r := &adbRunner{
			LookPath: func(string) (string, error) { return "adb.exe", nil },
			Exec: func(context.Context, string, []string) (adbExecResult, error) {
				execCalled = true
				return adbExecResult{}, nil
			},
		}
		_, err := r.exec(context.Background(), args)
		if !isADBErrorKind(err, adbErrCommandFailed) {
			t.Fatalf("exec(%v) err=%v, want adbErrCommandFailed", args, err)
		}
		if execCalled {
			t.Fatalf("exec(%v) invoked Exec instead of refusing", args)
		}
	}
}

func TestADB_ParseDevices(t *testing.T) {
	out := strings.Join([]string{
		"* daemon not running; starting now at tcp:5037",
		"* daemon started successfully",
		"List of devices attached",
		"emulator-5554\tdevice product:sdk model:Pixel_8",
		"R5CR1234ABC\tunauthorized",
		"192.168.1.50:5555\toffline",
		"",
	}, "\r\n")

	devs, err := parseADBDevices([]byte(out))
	if err != nil {
		t.Fatalf("parseADBDevices() error = %v", err)
	}
	if len(devs) != 3 {
		t.Fatalf("got %d devices, want 3: %+v", len(devs), devs)
	}
	if devs[0].Serial != "emulator-5554" || devs[0].State != "device" || !strings.Contains(devs[0].Extra, "Pixel_8") {
		t.Fatalf("unexpected dev[0]: %+v", devs[0])
	}
	if devs[1].Serial != "R5CR1234ABC" || devs[1].State != "unauthorized" {
		t.Fatalf("unexpected dev[1]: %+v", devs[1])
	}
	if devs[2].Serial != "192.168.1.50:5555" || devs[2].State != "offline" {
		t.Fatalf("unexpected dev[2]: %+v", devs[2])
	}
}

func TestADB_ResolveDeviceScenarios(t *testing.T) {
	makeRunner := func(stdout string, stderr string, exitCode int, hosts []remoteHost) *adbRunner {
		return &adbRunner{
			Config:   remoteHostsConfig{Hosts: hosts},
			LookPath: func(string) (string, error) { return "adb.exe", nil },
			Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
				if len(args) != 1 || args[0] != "devices" {
					t.Fatalf("unexpected adb args: %v", args)
				}
				return adbExecResult{Stdout: []byte(stdout), Stderr: []byte(stderr), ExitCode: exitCode}, nil
			},
		}
	}

	t.Run("no device connected for bare adb", func(t *testing.T) {
		r := makeRunner("List of devices attached\n\n", "", 0, nil)
		_, err := r.resolveDevice(context.Background(), remoteHost{Name: "adb", Kind: remoteHostKindAndroid})
		if !isADBErrorKind(err, adbErrNoDevice) {
			t.Fatalf("got err=%v, want adbErrNoDevice", err)
		}
	})

	t.Run("requested serial not connected lists connected", func(t *testing.T) {
		r := makeRunner("List of devices attached\nemulator-5554\tdevice\nR5CR\tunauthorized\n", "", 0, nil)
		_, err := r.resolveDevice(context.Background(), remoteHost{Name: "adb:MISSING", Kind: remoteHostKindAndroid, Serial: "MISSING"})
		if !isADBErrorKind(err, adbErrDeviceNotFound) {
			t.Fatalf("got err=%v, want adbErrDeviceNotFound", err)
		}
		for _, want := range []string{"MISSING", "emulator-5554", "R5CR", "unauthorized"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q missing %q", err.Error(), want)
			}
		}
	})

	t.Run("unauthorized device", func(t *testing.T) {
		r := makeRunner("List of devices attached\nR5CR123\tunauthorized\n", "", 0, nil)
		_, err := r.resolveDevice(context.Background(), remoteHost{Name: "adb", Kind: remoteHostKindAndroid})
		if !isADBErrorKind(err, adbErrUnauthorized) {
			t.Fatalf("got err=%v, want adbErrUnauthorized", err)
		}
		for _, want := range []string{"R5CR123", "USB debugging prompt"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q missing %q", err.Error(), want)
			}
		}
	})

	t.Run("offline device", func(t *testing.T) {
		r := makeRunner("List of devices attached\nR5CR456\toffline\n", "", 0, nil)
		_, err := r.resolveDevice(context.Background(), remoteHost{Name: "adb:R5CR456", Kind: remoteHostKindAndroid, Serial: "R5CR456"})
		if !isADBErrorKind(err, adbErrOffline) {
			t.Fatalf("got err=%v, want adbErrOffline", err)
		}
		if !strings.Contains(err.Error(), "R5CR456") {
			t.Fatalf("error %q missing serial", err.Error())
		}
	})

	t.Run("multiple devices without choice", func(t *testing.T) {
		r := makeRunner("List of devices attached\nSER-A\tdevice\nSER-B\tunauthorized\n", "", 0, nil)
		_, err := r.resolveDevice(context.Background(), remoteHost{Name: "adb", Kind: remoteHostKindAndroid})
		if !isADBErrorKind(err, adbErrMultipleDevices) {
			t.Fatalf("got err=%v, want adbErrMultipleDevices", err)
		}
		for _, want := range []string{"SER-A", "device", "SER-B", "unauthorized", "adb:<serial>"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q missing %q", err.Error(), want)
			}
		}
	})

	t.Run("bare adb selects single device and merges matching ReadOnly", func(t *testing.T) {
		hosts := []remoteHost{
			{Name: "myphone", Kind: remoteHostKindAndroid, Serial: "SER-1", ReadOnly: []string{"/sdcard/DCIM", "/sdcard/Keys"}},
		}
		r := makeRunner("List of devices attached\nSER-1\tdevice\n", "", 0, hosts)
		got, err := r.resolveDevice(context.Background(), remoteHost{Name: "adb", Kind: remoteHostKindAndroid})
		if err != nil {
			t.Fatalf("resolveDevice() error = %v", err)
		}
		if got.Serial != "SER-1" || got.Kind != remoteHostKindAndroid {
			t.Fatalf("unexpected resolved host: %+v", got)
		}
		if strings.Join(got.ReadOnly, ",") != "/sdcard/DCIM,/sdcard/Keys" {
			t.Fatalf("ReadOnly = %v, want merged folders", got.ReadOnly)
		}
	})
}

func TestADB_PosixShellQuoteAndRunShell(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "''"},
		{"simple", "'simple'"},
		{"with spaces", "'with spaces'"},
		{"it's", `'it'\''s'`},
		{"$(id) `uname`", `'$(id) ` + "`uname`" + `'`},
		{`"$HOME"; rm -rf /`, `'"$HOME"; rm -rf /'`},
		{"файл-😀", "'файл-😀'"},
	}
	for _, tc := range cases {
		if got := posixShellQuote(tc.in); got != tc.want {
			t.Fatalf("posixShellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	rawBinary := []byte{0x00, 0x01, '\r', '\n', 0xFF, 'O', 'K'}
	const sentinel = "__TEST_SENTINEL__"
	var captured []string
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return sentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			captured = args
			out := append(append([]byte{}, rawBinary...), []byte(sentinel+":7")...)
			return adbExecResult{Stdout: out, ExitCode: 0}, nil
		},
	}

	res, err := r.runShell(context.Background(), "emulator-5554", `printf '%s' "$1"`, "a'b $(x) `y` файл")
	if err != nil {
		t.Fatalf("runShell() error = %v", err)
	}
	if !bytes.Equal(res.Stdout, rawBinary) {
		t.Fatalf("stdout = %v, want exact binary %v", res.Stdout, rawBinary)
	}
	if res.ExitCode != 7 {
		t.Fatalf("exitCode = %d, want 7", res.ExitCode)
	}
	if len(captured) != 4 || captured[0] != "-s" || captured[1] != "emulator-5554" || captured[2] != "exec-out" {
		t.Fatalf("unexpected runShell args (must pass single exec-out command string): %q", captured)
	}
	expanded := expandExecOutTestArgs(t, captured)
	if len(expanded) != 8 || expanded[3] != "sh" || expanded[4] != "-c" || expanded[6] != "_" {
		t.Fatalf("unexpected expanded exec-out tokens: %q", expanded)
	}
	if expanded[7] != `'a'\''b $(x) `+"`y`"+` файл'` {
		t.Fatalf("unexpected quoted arg: %q", expanded[7])
	}

	// Shell "not found" stderr must not be misclassified as adbErrDeviceNotFound.
	shellErr := classifyADBStderrError("emulator-5554", 127, "_: foo: inaccessible or not found")
	if shellErr.Kind != adbErrCommandFailed {
		t.Fatalf("shell not-found classified as %q, want %q", shellErr.Kind, adbErrCommandFailed)
	}
	devMissingErr := classifyADBStderrError("emulator-5554", 1, "adb.exe: device 'emulator-5554' not found")
	if devMissingErr.Kind != adbErrDeviceNotFound {
		t.Fatalf("device not-found classified as %q, want %q", devMissingErr.Kind, adbErrDeviceNotFound)
	}

	// Missing sentinel with dropped connection reports adbErrTransportDrop.
	rDrop := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return sentinel },
		Exec: func(context.Context, string, []string) (adbExecResult, error) {
			return adbExecResult{Stdout: []byte("partial"), Stderr: []byte("error: closed"), ExitCode: 1}, nil
		},
	}
	_, err = rDrop.runShell(context.Background(), "emulator-5554", "cat /sdcard/big.bin")
	if !isADBErrorKind(err, adbErrTransportDrop) {
		t.Fatalf("got err=%v, want adbErrTransportDrop", err)
	}
}

func TestADB_ParseAndroidPath(t *testing.T) {
	valid := []struct {
		raw       string
		wantIsApp bool
		wantRunAs string
		wantPath  string
	}{
		{"/sdcard/DCIM/photo.jpg", false, "", "/sdcard/DCIM/photo.jpg"},
		{"/sdcard/DCIM/", false, "", "/sdcard/DCIM"},
		{"/", false, "", "/"},
		{"run-as:com.example.app", true, "com.example.app", ""},
		{"run-as:com.example.app/", true, "com.example.app", ""},
		{"run-as:com.example.app/files/data.json", true, "com.example.app", "files/data.json"},
		{"run-as:com.example.app/files/../databases/app.db", true, "com.example.app", "databases/app.db"},
		{"run-as:com.example.app/files/..", true, "com.example.app", ""},
		{"run-as:org.my_org.sub2", true, "org.my_org.sub2", ""},
	}
	for _, tc := range valid {
		got, err := parseAndroidPath(tc.raw)
		if err != nil {
			t.Fatalf("parseAndroidPath(%q) error = %v", tc.raw, err)
		}
		if got.IsApp != tc.wantIsApp || got.RunAs != tc.wantRunAs || got.Path != tc.wantPath {
			t.Fatalf("parseAndroidPath(%q) = %+v, want (isApp=%v runAs=%q path=%q)", tc.raw, got, tc.wantIsApp, tc.wantRunAs, tc.wantPath)
		}
	}

	invalid := []string{
		"",
		"   ",
		"sdcard/DCIM",
		"./relative",
		"../escape",
		`C:\Windows\System32`,
		"/sdcard/bad\x00file",
		"/sdcard/bad\nfile",
		"run-as:",
		"run-as:singlepart",
		"run-as:1bad.pkg",
		"run-as:com.example..bad",
		"run-as:com.example.app;id",
		"run-as:com.example.app/..",
		"run-as:com.example.app/../com.other.app",
		"run-as:com.example.app/files/../../etc/passwd",
		"run-as:com.example.app/files/bad\x00name",
	}
	for _, raw := range invalid {
		if _, err := parseAndroidPath(raw); err == nil {
			t.Fatalf("parseAndroidPath(%q) = nil, want error", raw)
		}
	}
}
