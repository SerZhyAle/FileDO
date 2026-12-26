//go:build windows

package procinfo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestModulesOfThisProcess(t *testing.T) {
	modules, err := Modules(uint32(os.Getpid()))
	if err != nil {
		t.Fatalf("Modules: %v", err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable: %v", err)
	}
	if !strings.EqualFold(modules[0].Path, self) {
		t.Errorf("first module %q, want the program %q", modules[0].Path, self)
	}
	for _, m := range modules {
		if strings.EqualFold(m.Name, "kernel32.dll") {
			return
		}
	}
	t.Errorf("kernel32.dll is not among %d modules", len(modules))
}

func TestModulesRefusedIsAnError(t *testing.T) {
	// Process 4 is the Windows kernel: nobody reads its memory.
	if modules, err := Modules(4); err == nil {
		t.Fatalf("Modules(4) answered %d modules, want an error", len(modules))
	}
}

func TestModulePath(t *testing.T) {
	if got := modulePath(`\??\C:\Windows\system32\conhost.exe`); got != `C:\Windows\system32\conhost.exe` {
		t.Errorf("modulePath = %q", got)
	}
	if got := modulePath(`\SystemRoot\System32\smss.exe`); strings.HasPrefix(got, `\`) || !strings.HasSuffix(got, `\System32\smss.exe`) {
		t.Errorf("modulePath = %q", got)
	}
}

func TestModulesOfA32BitProcess(t *testing.T) {
	ping := filepath.Join(os.Getenv("SystemRoot"), "SysWOW64", "PING.EXE")
	if _, err := os.Stat(ping); err != nil {
		t.Skip("no 32-bit programs on this Windows")
	}
	cmd := exec.Command(ping, "-n", "30", "127.0.0.1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	// Its first words say that its libraries are loaded.
	if _, err := out.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	modules, err := Modules(uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatalf("Modules: %v", err)
	}
	// The files really mapped: its own kernel32 is the 32-bit one, the layer
	// under it stays in System32.
	want := map[string]string{"kernel32.dll": `\SysWOW64\`, "wow64.dll": `\System32\`}
	for _, m := range modules {
		if dir, ok := want[strings.ToLower(m.Name)]; ok {
			if !strings.Contains(strings.ToLower(m.Path), strings.ToLower(dir)) {
				t.Errorf("%s is named %s, want it under %s", m.Name, m.Path, dir)
			}
			delete(want, strings.ToLower(m.Name))
		}
	}
	if len(want) != 0 {
		t.Errorf("not among %d modules: %v", len(modules), want)
	}
}
