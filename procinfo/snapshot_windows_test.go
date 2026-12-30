//go:build windows

package procinfo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMatchCommandLine_CaseInsensitive(t *testing.T) {
	cases := []struct {
		line   string
		needle string
		want   bool
	}{
		{`app.exe --Role WorkerNode`, "", true},
		{`app.exe --Role WorkerNode`, "workernode", true},
		{`app.exe --Role WorkerNode`, "ROLE", true},
		{`app.exe --Role WorkerNode`, "missing", false},
		{"", "x", false},
	}
	for _, tc := range cases {
		if got := MatchCommandLine(tc.line, tc.needle); got != tc.want {
			t.Errorf("MatchCommandLine(%q, %q) = %v, want %v", tc.line, tc.needle, got, tc.want)
		}
	}
}

func TestMaskAndMatchCommandLine_RedactsSecrets(t *testing.T) {
	secret := "UltraSecretValue98765"
	raw := `worker.exe --token ` + secret + ` --password="another` + secret + `" --role alpha-job`
	masked, matched := maskAndMatchCommandLine(raw, "ALPHA-JOB")
	if !matched {
		t.Fatalf("expected case-insensitive match for alpha-job")
	}
	if strings.Contains(masked, secret) {
		t.Fatalf("secret leaked in masked command line: %q", masked)
	}
	if !strings.Contains(masked, "***") {
		t.Fatalf("expected *** redaction marker in masked command line: %q", masked)
	}
	if !strings.Contains(masked, "alpha-job") {
		t.Fatalf("expected non-secret role to remain in masked command line: %q", masked)
	}
}

func TestSnapshot_CurrentProcess(t *testing.T) {
	pid := uint32(os.Getpid())
	entries, total, err := Snapshot(context.Background(), SnapshotOptions{
		IncludeDetails: true,
		PIDFilter:      pid,
		HasPIDFilter:   true,
	})
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if total < 1 {
		t.Fatalf("expected total >= 1, got %d", total)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry for self PID %d, got %d", pid, len(entries))
	}
	self := entries[0]
	if self.PID != pid {
		t.Fatalf("got PID %d, want %d", self.PID, pid)
	}
	if self.Name == "" || self.Path == "" {
		t.Fatalf("expected non-empty Name and Path, got Name=%q Path=%q", self.Name, self.Path)
	}
	if self.WorkingSetBytes == nil || *self.WorkingSetBytes == 0 {
		t.Fatalf("expected non-zero WorkingSetBytes, got %v", self.WorkingSetBytes)
	}
	if self.StartedAt == "" || self.CreatedUnixNano <= 0 {
		t.Fatalf("expected StartedAt and CreatedUnixNano, got %q / %d", self.StartedAt, self.CreatedUnixNano)
	}
	if self.SessionID == nil || self.CPUSeconds == nil {
		t.Fatalf("expected SessionID and CPUSeconds, got %v / %v", self.SessionID, self.CPUSeconds)
	}
	if self.CommandLine == "" || self.DetailsRefused {
		t.Fatalf("expected readable command line, got %q refused=%v", self.CommandLine, self.DetailsRefused)
	}

	// Verify TimesDetailed agrees with Times on this process.
	p, err := Open(pid)
	if err != nil {
		t.Fatalf("Open(%d) failed: %v", pid, err)
	}
	defer p.Close()
	tStart, _ := p.Times()
	dStart, dNano, dCPU := p.TimesDetailed()
	if tStart != dStart || dNano != self.CreatedUnixNano || dCPU == nil {
		t.Fatalf("Times/TimesDetailed mismatch: %q vs %q, nano %d vs %d, cpu %v", tStart, dStart, dNano, self.CreatedUnixNano, dCPU)
	}

	// Check ParentName consistency against live process table and PID-reuse rule.
	if self.ParentPID != 0 && self.ParentPID != self.PID {
		names, nerr := Names()
		if nerr == nil {
			parentName, parentAlive := names[self.ParentPID]
			if !parentAlive && self.ParentName != "" {
				t.Fatalf("ParentName %q set even though parent PID %d is gone", self.ParentName, self.ParentPID)
			}
			if parentAlive {
				pp, perr := Open(self.ParentPID)
				if perr == nil {
					_, pNano, _ := pp.TimesDetailed()
					pp.Close()
					if pNano > 0 && pNano <= self.CreatedUnixNano && !strings.EqualFold(self.ParentName, parentName) {
						t.Fatalf("got ParentName %q, want %q", self.ParentName, parentName)
					}
					if pNano > self.CreatedUnixNano && self.ParentName != "" {
						t.Fatalf("recycled younger parent PID %d should not set ParentName %q", self.ParentPID, self.ParentName)
					}
				}
			}
		}
	}
}

func TestSnapshot_CmdLineFilter(t *testing.T) {
	pid := uint32(os.Getpid())
	exeBase := filepath.Base(os.Args[0])
	matched, _, err := Snapshot(context.Background(), SnapshotOptions{
		PIDFilter:    pid,
		HasPIDFilter: true,
		CmdLineQuery: strings.ToUpper(exeBase),
	})
	if err != nil {
		t.Fatalf("Snapshot cmdline match failed: %v", err)
	}
	if len(matched) != 1 || matched[0].PID != pid {
		t.Fatalf("expected self PID %d to match cmdline %q, got %+v", pid, exeBase, matched)
	}
	if matched[0].CommandLine == "" {
		t.Fatalf("expected CommandLine to be populated when CmdLineQuery is set")
	}

	miss, _, err := Snapshot(context.Background(), SnapshotOptions{
		PIDFilter:    pid,
		HasPIDFilter: true,
		CmdLineQuery: "__filedo_no_such_cmdline_token_9f2a__",
	})
	if err != nil {
		t.Fatalf("Snapshot cmdline miss failed: %v", err)
	}
	if len(miss) != 0 {
		t.Fatalf("expected 0 matches for impossible token, got %+v", miss)
	}
}

func TestAncestors_CurrentProcess(t *testing.T) {
	pid := uint32(os.Getpid())
	ancestors, err := Ancestors(context.Background(), pid, 12)
	if err != nil {
		t.Fatalf("Ancestors(%d) failed: %v", pid, err)
	}
	if len(ancestors) > 12 {
		t.Fatalf("expected at most 12 ancestors, got %d", len(ancestors))
	}
	seen := map[uint32]bool{pid: true}
	for i, a := range ancestors {
		if a.PID == 0 {
			t.Fatalf("ancestor[%d] has PID 0", i)
		}
		if seen[a.PID] {
			t.Fatalf("ancestor[%d] repeats PID %d (self or cycle)", i, a.PID)
		}
		seen[a.PID] = true
		if i > 0 && ancestors[i-1].CreatedUnixNano > 0 && a.CreatedUnixNano > 0 && a.CreatedUnixNano > ancestors[i-1].CreatedUnixNano {
			t.Fatalf("ancestor[%d] (created %d) is younger than child[%d] (created %d)", i, a.CreatedUnixNano, i-1, ancestors[i-1].CreatedUnixNano)
		}
		if a.CreatedUnixNano > 0 && a.StartTicks != StartTicks(a.CreatedUnixNano) {
			t.Fatalf("ancestor[%d] StartTicks = %d, want %d", i, a.StartTicks, StartTicks(a.CreatedUnixNano))
		}
	}

	if len(ancestors) >= 2 {
		limited, err := Ancestors(context.Background(), pid, 1)
		if err != nil {
			t.Fatalf("Ancestors(%d, 1) failed: %v", pid, err)
		}
		if len(limited) != 1 || limited[0].PID != ancestors[0].PID {
			t.Fatalf("Ancestors maxDepth=1 = %+v, want only PID %d", limited, ancestors[0].PID)
		}
	}

	missing, err := Ancestors(context.Background(), ^uint32(0), 12)
	if err != nil {
		t.Fatalf("Ancestors(missing) failed: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("expected no ancestors for missing PID, got %+v", missing)
	}
}
