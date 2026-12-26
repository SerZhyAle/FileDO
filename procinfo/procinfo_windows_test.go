//go:build windows

package procinfo

import (
	"os"
	"testing"
)

func TestReadsThisProcess(t *testing.T) {
	pid := uint32(os.Getpid())
	p, err := Open(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	start, cpu := p.Times()
	line, err := p.CommandLine()
	if p.Path() == "" || p.WorkingSet() == nil || start == "" || cpu == nil || line == "" || err != nil || p.Account() == "" || SessionID(pid) == nil {
		t.Errorf("path %q, start %q, line %q (%v), account %q", p.Path(), start, line, err, p.Account())
	}
	names, err := Names()
	if err != nil || names[pid] == "" {
		t.Errorf("name %q, %v", names[pid], err)
	}
}
