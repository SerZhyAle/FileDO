package main

import (
	"reflect"
	"testing"
)

func TestNoHist_NewHistoryLoggerCaseInsensitive(t *testing.T) {
	cases := []struct {
		args        []string
		wantEnabled bool
	}{
		{[]string{"filedo", "query", "system"}, true},
		{[]string{"filedo", "query", "system", "nohist"}, false},
		{[]string{"filedo", "query", "system", "NOHIST"}, false},
		{[]string{"filedo", "vd", "status", "no_history"}, false},
		{[]string{"filedo", "vd", "status", "No_History"}, false},
	}
	for _, tc := range cases {
		hl := NewHistoryLogger(tc.args)
		if hl.enabled != tc.wantEnabled {
			t.Errorf("NewHistoryLogger(%v).enabled = %v, want %v", tc.args, hl.enabled, tc.wantEnabled)
		}
	}
}

func TestNoHist_StripQueryNoHist(t *testing.T) {
	cases := []struct {
		name     string
		in       []string
		wantArgs []string
		wantSaw  bool
	}{
		{
			name:     "processes with trailing nohist",
			in:       []string{"processes", "--name", "pwsh.exe", "nohist"},
			wantArgs: []string{"processes", "--name", "pwsh.exe"},
			wantSaw:  true,
		},
		{
			name:     "processes with nohist before option",
			in:       []string{"processes", "NO_HISTORY", "--name", "pwsh.exe"},
			wantArgs: []string{"processes", "--name", "pwsh.exe"},
			wantSaw:  true,
		},
		{
			name:     "processes literal value nohist preserved",
			in:       []string{"processes", "--name", "nohist"},
			wantArgs: []string{"processes", "--name", "nohist"},
			wantSaw:  false,
		},
		{
			name:     "devices literal class value preserved",
			in:       []string{"devices", "--class", "no_history", "nohist"},
			wantArgs: []string{"devices", "--class", "no_history"},
			wantSaw:  true,
		},
		{
			name:     "system with nohist",
			in:       []string{"system", "nohist"},
			wantArgs: []string{"system"},
			wantSaw:  true,
		},
		{
			name:     "git with nohist before file",
			in:       []string{"git", "--limit", "5", "nohist", "README.md"},
			wantArgs: []string{"git", "--limit", "5", "README.md"},
			wantSaw:  true,
		},
		{
			name:     "git literal filename after double dash preserved",
			in:       []string{"git", "nohist", "--", "nohist"},
			wantArgs: []string{"git", "--", "nohist"},
			wantSaw:  true,
		},
		{
			name:     "past literal text value nohist preserved",
			in:       []string{"past", "processes", "--text", "nohist"},
			wantArgs: []string{"past", "processes", "--text", "nohist"},
			wantSaw:  false,
		},
		{
			name:     "past with trailing nohist stripped",
			in:       []string{"past", "processes", "--last", "30m", "nohist"},
			wantArgs: []string{"past", "processes", "--last", "30m"},
			wantSaw:  true,
		},
	}
	for _, tc := range cases {
		got, saw := stripQueryNoHist(tc.in)
		if !reflect.DeepEqual(got, tc.wantArgs) || saw != tc.wantSaw {
			t.Errorf("%s: stripQueryNoHist(%v) = (%v, %v), want (%v, %v)", tc.name, tc.in, got, saw, tc.wantArgs, tc.wantSaw)
		}
	}

	// End-to-end parser checks after stripping.
	args, _ := stripQueryNoHist([]string{"processes", "--name", "pwsh.exe", "nohist"})
	if err := queryRequest(args[0], args); err != nil {
		t.Fatalf("queryRequest(%v) = %v, want nil", args, err)
	}
	if name, err := queryFilter(args[1:], "--name"); err != nil || name != "pwsh.exe" {
		t.Fatalf("queryFilter(%v) = (%q, %v), want (%q, nil)", args[1:], name, err, "pwsh.exe")
	}

	gitArgs, _ := stripQueryNoHist([]string{"git", "--limit", "3", "nohist", "--", "nohist"})
	if path, limit, err := queryGitArgs(gitArgs[1:]); err != nil || path != "nohist" || limit != 3 {
		t.Fatalf("queryGitArgs(%v) = (%q, %d, %v), want (%q, 3, nil)", gitArgs[1:], path, limit, err, "nohist")
	}
}

func TestNoHist_StripVdNoHist(t *testing.T) {
	cases := []struct {
		name     string
		verb     string
		in       []string
		wantArgs []string
		wantSaw  bool
	}{
		{
			name:     "subjectless status with nohist",
			verb:     "status",
			in:       []string{"json", "nohist"},
			wantArgs: []string{"json"},
			wantSaw:  true,
		},
		{
			name:     "subjectless list with no_history",
			verb:     "list",
			in:       []string{"no_history"},
			wantArgs: []string{},
			wantSaw:  true,
		},
		{
			name:     "subject-taking forget keeps subject named nohist",
			verb:     "forget",
			in:       []string{"nohist"},
			wantArgs: []string{"nohist"},
			wantSaw:  false,
		},
		{
			name:     "subject-taking info strips trailing nohist",
			verb:     "info",
			in:       []string{"disk.fdd", "nohist"},
			wantArgs: []string{"disk.fdd"},
			wantSaw:  true,
		},
		{
			name:     "new preserves label value named nohist",
			verb:     "new",
			in:       []string{"disk.fdd", "64M", "label", "nohist", "no_history"},
			wantArgs: []string{"disk.fdd", "64M", "label", "nohist"},
			wantSaw:  true,
		},
		{
			name:     "auto off keeps target name and strips trailing nohist",
			verb:     "auto",
			in:       []string{"off", "nohist", "NOHIST"},
			wantArgs: []string{"off", "nohist"},
			wantSaw:  true,
		},
		{
			name:     "vd run delegated untouched",
			verb:     "run",
			in:       []string{"disk.fdd", "nohist"},
			wantArgs: []string{"disk.fdd", "nohist"},
			wantSaw:  false,
		},
	}
	for _, tc := range cases {
		got, saw := stripVdNoHist(tc.verb, tc.in)
		if !reflect.DeepEqual(got, tc.wantArgs) || saw != tc.wantSaw {
			t.Errorf("%s: stripVdNoHist(%q, %v) = (%v, %v), want (%v, %v)", tc.name, tc.verb, tc.in, got, saw, tc.wantArgs, tc.wantSaw)
		}
	}
}

func TestNoHist_VdMountNotBarePassword(t *testing.T) {
	opts, err := vdParseMountOpts([]string{"disk.fdd", "nohist"})
	if err != nil {
		t.Fatalf("vdParseMountOpts(nohist) = %v, want nil", err)
	}
	if opts.Cred.given() {
		t.Fatalf("vdParseMountOpts(nohist) treated nohist as credential: %+v", opts.Cred)
	}
	opts2, err := vdParseMountOpts([]string{"disk.fdd", "ro", "no_history"})
	if err != nil {
		t.Fatalf("vdParseMountOpts(ro, no_history) = %v, want nil", err)
	}
	if !opts2.ReadOnly || opts2.Cred.given() {
		t.Fatalf("vdParseMountOpts(ro, no_history) = %+v, want ReadOnly=true and no cred", opts2)
	}
}

func TestNoHist_MachineOutputAndRedaction(t *testing.T) {
	if !vdMachineOutput([]string{"filedo.exe", "vd", "status", "json", "nohist"}) {
		t.Errorf("vdMachineOutput(vd status json nohist) = false, want true")
	}
	if !vdMachineOutput([]string{"filedo.exe", "vd", "disks", "json", "NO_HISTORY"}) {
		t.Errorf("vdMachineOutput(vd disks json NO_HISTORY) = false, want true")
	}
	if !driveInfoMachineOutput([]string{"filedo.exe", "D:", "info", "json", "nohist"}) {
		t.Errorf("driveInfoMachineOutput(D: info json nohist) = false, want true")
	}

	redacted := redactCredentialArgs([]string{"filedo.exe", "vd", "mount", "disk.fdd", "nohist"})
	if !reflect.DeepEqual(redacted, []string{"filedo.exe", "vd", "mount", "disk.fdd", "nohist"}) {
		t.Errorf("redactCredentialArgs(vd mount disk.fdd nohist) = %v, want unredacted", redacted)
	}
	redacted2 := redactCredentialArgs([]string{"filedo.exe", "vd", "status", "no_history"})
	if !reflect.DeepEqual(redacted2, []string{"filedo.exe", "vd", "status", "no_history"}) {
		t.Errorf("redactCredentialArgs(vd status no_history) = %v, want unredacted", redacted2)
	}
}
