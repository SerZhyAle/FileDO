package hvguests

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// readLimit ends a read before the client stops waiting for it.
const readLimit = 55 * time.Second

// allScript takes nothing from a caller: every guest, no name.
const allScript = "$ErrorActionPreference = 'Stop'\n$ProgressPreference = 'SilentlyContinue'\n" +
	"[Console]::OutputEncoding = [System.Text.Encoding]::UTF8\n$n = $null\n" + Prelude + ListBody

// ReadDirect lists every guest of this computer through WMI without running
// PowerShell. It returns an error wrapping ErrPermission when the caller may
// not read Hyper-V guests, and another error when WMI cannot answer or its
// answer could differ from the script's.
func ReadDirect(ctx context.Context) ([]Guest, error) {
	return readDirect(ctx)
}

// Read lists every guest of this computer with the rights of this process. The
// script answers when WMI does not, and when the answer of WMI could differ.
func Read(ctx context.Context) ([]Guest, error) {
	if guests, err := readDirect(ctx); err == nil {
		return guests, nil
	}
	return readScript(ctx)
}

func readScript(ctx context.Context) ([]Guest, error) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, readLimit)
	defer cancel()
	out, err := exec.CommandContext(ctx, filepath.Join(sys, `WindowsPowerShell\v1.0\powershell.exe`),
		"-NoProfile", "-NonInteractive", "-OutputFormat", "Text", "-Command", allScript).Output()
	if err != nil {
		return nil, fmt.Errorf("read the Hyper-V guests: %w", err)
	}
	return Parse(string(out))
}

// Parse reads what the script printed; the lists of a guest are never null.
func Parse(out string) ([]Guest, error) {
	var guests []Guest
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &guests); err != nil {
		return nil, fmt.Errorf("Hyper-V answered in a form FileDO cannot read: %w", err)
	}
	for i := range guests {
		if guests[i].Addresses == nil {
			guests[i].Addresses = []string{}
		}
		if guests[i].Disks == nil {
			guests[i].Disks = []string{}
		}
	}
	return guests, nil
}
