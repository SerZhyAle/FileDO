//go:build windows

package procstop

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"filedo/procinfo"

	"golang.org/x/sys/windows"
)

var (
	// ErrOutsidePath reports a process whose image is not inside Request.PathUnder.
	ErrOutsidePath = errors.New("procstop: process is outside the requested folder")
	// ErrCmdlineMismatch reports a process whose command line lacks Request.CmdlineContains.
	ErrCmdlineMismatch = errors.New("procstop: command line does not contain the requested text")
)

// NormalizeScopeDir turns dir into the resolved absolute folder a scoped stop
// compares image paths with. Empty values, drive roots and UNC share roots are
// refused: they would not limit anything.
func NormalizeScopeDir(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", fmt.Errorf("%w: the folder is empty", ErrInvalidRequest)
	}
	if isRootPath(trimLongPrefix(dir)) {
		return "", fmt.Errorf("%w: %q is a drive or share root", ErrInvalidRequest, dir)
	}
	abs, err := filepath.Abs(trimLongPrefix(dir))
	if err != nil {
		return "", fmt.Errorf("%w: %q: %v", ErrInvalidRequest, dir, err)
	}
	resolved := resolvePath(abs)
	if isRootPath(resolved) {
		return "", fmt.Errorf("%w: %q is a drive or share root", ErrInvalidRequest, dir)
	}
	return resolved, nil
}

// PathUnder reports whether the file path lies inside one of the folders that
// NormalizeScopeDir returned, ignoring case and respecting name boundaries.
func PathUnder(path string, dirs []string) bool {
	if path == "" {
		return false
	}
	path = resolvePath(trimLongPrefix(path))
	for _, dir := range dirs {
		prefix := strings.TrimRight(dir, `\`) + `\`
		if len(path) > len(prefix) && strings.EqualFold(path[:len(prefix)], prefix) {
			return true
		}
	}
	return false
}

func trimLongPrefix(p string) string {
	if len(p) >= 8 && strings.EqualFold(p[:8], `\\?\UNC\`) {
		return `\\` + p[8:]
	}
	return strings.TrimPrefix(p, `\\?\`)
}

// isRootPath is true for "\", "C:", "C:\" and "\\server\share" in any spelling.
func isRootPath(p string) bool {
	clean := filepath.Clean(p)
	rest := clean[len(filepath.VolumeName(clean)):]
	if rest == `\` {
		return true
	}
	// "C:" cleans to "C:.", a share without a trailing slash leaves no rest.
	return filepath.VolumeName(clean) != "" && (rest == "" || rest == ".")
}

// resolvePath follows junctions, links and short names. A path that cannot be
// opened is only cleaned.
func resolvePath(p string) string {
	clean := filepath.Clean(p)
	name, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return clean
	}
	h, err := windows.CreateFile(name, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return clean
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || n == 0 || int(n) >= len(buf) {
		return clean
	}
	return filepath.Clean(trimLongPrefix(windows.UTF16ToString(buf[:n])))
}

// checkPathScope refuses an image that is not proven to be inside dirs.
func checkPathScope(id Identity, dirs []string) error {
	if len(dirs) == 0 {
		return nil
	}
	if id.Path == "" {
		return fmt.Errorf("%w: the image path of PID %d cannot be read", ErrOutsidePath, id.PID)
	}
	if !PathUnder(id.Path, dirs) {
		return fmt.Errorf("%w: %s (PID %d)", ErrOutsidePath, id.Path, id.PID)
	}
	return nil
}

// checkCmdlineScope reads the command line of a process. A caller that goes on to
// stop it holds its handle, so the PID cannot have been given to another process
// meanwhile.
func checkCmdlineScope(pid uint32, needle string) error {
	if needle == "" {
		return nil
	}
	p, err := procinfo.Open(pid)
	if err != nil {
		return fmt.Errorf("%w: the command line of PID %d cannot be read", ErrCmdlineMismatch, pid)
	}
	defer p.Close()
	line, err := p.CommandLine()
	if err != nil {
		return fmt.Errorf("%w: the command line of PID %d cannot be read", ErrCmdlineMismatch, pid)
	}
	if !procinfo.MatchCommandLine(line, needle) {
		return fmt.Errorf("%w (PID %d)", ErrCmdlineMismatch, pid)
	}
	return nil
}
