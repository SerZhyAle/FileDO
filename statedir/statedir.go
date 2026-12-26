// Package statedir is the one place FileDO keeps the files it writes for
// itself - history.json, the copy engine's skip list, check's good and
// damaged lists and its resume state, the duplicate finder's hash cache
// (SP-0024 section 4, SP-0023 theme T5).
//
// They used to land in the current directory or beside the executable, which
// is why a check started from Explorer littered the user's folder, why an
// installed build could never keep its hash cache (Program Files and
// WindowsApps are not writable), and why two runs shared state only when they
// happened to start in the same directory. The root is
// %LOCALAPPDATA%\FileDO\state\; FILEDO_STATE_DIR moves it. It is the seam
// the tests use, the only override, and a supported one: a host that carries
// filedo.exe (SIBLING-INVOCATION rule 7) points it at its own data folder, and
// then nothing lands under %LOCALAPPDATA%\FileDO\state and no legacy file is
// imported.
//
// The line format of the per-file lists kept here (check_damaged.list,
// check_files.list, skip_files.list) is written down in STATE-LISTS.md next
// to this file; it is format 2, and cmd/filedo/state_lists.go reads and
// writes it.
package statedir

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"filedo/callstat"
)

// EnvOverride names the variable that moves the state root.
const EnvOverride = "FILEDO_STATE_DIR"

// EnvLegacy opts an overridden state root into importing legacy files.
// It is a test seam and not read when EnvOverride is unset.
const EnvLegacy = "FILEDO_STATE_LEGACY"

var (
	dirOnce sync.Once
	dirPath string
	dirErr  error
)

// Dir returns the state root, creating it on first use.
func Dir() (string, error) {
	if d := os.Getenv(EnvOverride); d != "" {
		// The override is re-read every call, so a test can move it.
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", err
		}
		return d, nil
	}
	dirOnce.Do(func() {
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			var err error
			base, err = os.UserCacheDir()
			if err != nil {
				dirErr = fmt.Errorf("cannot locate the per-user application data folder: %w", err)
				return
			}
		}
		dirPath = filepath.Join(base, "FileDO", "state")
		dirErr = os.MkdirAll(dirPath, 0o700)
	})
	return dirPath, dirErr
}

// Path returns where the state file name lives. The first time the file is
// asked for and does not exist yet, the first legacy copy found among legacy
// is imported: copied, never moved - the old file is the user's and stays
// where it was. An overridden state root (EnvOverride) imports nothing unless
// EnvLegacy ("FILEDO_STATE_LEGACY=1") is set. Import failures are not fatal;
// the state simply starts empty.
func Path(name string, legacy ...string) (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(d, name)
	if _, err := os.Stat(p); err == nil || !errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if os.Getenv(EnvOverride) != "" && os.Getenv(EnvLegacy) != "1" {
		return p, nil
	}
	for _, old := range legacy {
		if old == "" {
			continue
		}
		oldAbs, aerr := filepath.Abs(old)
		if aerr != nil || strings.EqualFold(filepath.Clean(oldAbs), filepath.Clean(p)) {
			continue
		}
		fi, serr := os.Stat(oldAbs)
		if serr != nil || !fi.Mode().IsRegular() {
			continue
		}
		if cerr := importCopy(oldAbs, p); cerr == nil {
			fmt.Fprintf(os.Stderr, "Note: imported %s into %s (the old file is left in place).\n", oldAbs, p)
		}
		break
	}
	return p, nil
}

// importCopy copies src to dst through a temporary name, so a crash leaves
// either nothing or the whole file.
func importCopy(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".import-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	// Never over an existing file: another process may have imported or
	// written first, and its copy is the one to keep.
	if err := renameNoReplace(tmpName, dst); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// LegacyBesideExe names a legacy file beside the running executable.
func LegacyBesideExe(name string) string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Join(filepath.Dir(exe), name)
}

// LegacyInCwd names a legacy file in the current directory.
func LegacyInCwd(name string) string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return filepath.Join(wd, name)
}

// WriteFileAtomic writes data to a unique temporary file beside path, flushes
// it, and renames it over path. A reader sees the old file or the new one,
// never half of either.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return writeFileAtomic(path, data, perm, true)
}

// WriteFileAtomicUnsynced is WriteFileAtomic without the flush. Readers still
// see the old file or the new one, but after a power cut the newest version may
// be missing or empty. It is for state that is rebuilt when that happens: one
// flush costs a small call 1-3 ms on a quiet disk and 35-75 ms on a busy one
// (FILEDO-1144).
func WriteFileAtomicUnsynced(path string, data []byte, perm os.FileMode) error {
	return writeFileAtomic(path, data, perm, false)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode, flush bool) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if flush {
		flushed := callstat.Start("flush.state")
		err := tmp.Sync()
		flushed()
		if err != nil {
			tmp.Close()
			os.Remove(tmpName)
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	_ = os.Chmod(tmpName, perm)
	if err := replaceFile(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
