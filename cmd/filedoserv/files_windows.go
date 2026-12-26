//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// folderName names both fixed folders; the program's exe keeps one name.
const (
	folderName = "FileDO Service"
	exeName    = "filedoserv.exe"
	configName = "config.json"
	logName    = "service.log"
)

// dataSDDL gives the data folder to SYSTEM and Administrators only and cuts
// inheritance from ProgramData.
const dataSDDL = "O:BAG:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// folders are the only two places the program creates and deletes.
type folders struct {
	program string // under Program Files
	data    string // under ProgramData
}

func fixedFolders() (folders, error) {
	var f folders
	pf, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return f, fmt.Errorf("Program Files: %w", err)
	}
	pd, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return f, fmt.Errorf("ProgramData: %w", err)
	}
	return folders{filepath.Join(pf, folderName), filepath.Join(pd, folderName)}, nil
}

// present reports whether path is there as a plain folder. A link (any reparse
// point) or a file is refused: nothing is written or deleted through it.
func present(path string) (bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attr, err := windows.GetFileAttributes(p)
	switch {
	case errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("%s: %w", path, err)
	case attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0:
		return false, fmt.Errorf("%s is a link: refused", path)
	case attr&windows.FILE_ATTRIBUTE_DIRECTORY == 0:
		return false, fmt.Errorf("%s is not a folder: refused", path)
	}
	return true, nil
}

// trustedOwner reports whether only an administrator can have made the folder.
func trustedOwner(owner *windows.SID) bool {
	return owner.IsWellKnown(windows.WinLocalSystemSid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)
}

// makeDataFolder creates the data folder with its rights. A folder that is
// there already must be one an administrator made: anybody may create a folder
// in ProgramData, and its content would be the service's.
func makeDataFolder(path string) error {
	sd, err := windows.SecurityDescriptorFromString(dataSDDL)
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	err = windows.CreateDirectory(p, &sa)
	if err == nil {
		return nil
	}
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("create %s: %w", path, err)
	}
	if _, err := present(path); err != nil {
		return err
	}
	have, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("owner of %s: %w", path, err)
	}
	owner, _, err := have.Owner()
	if err != nil {
		return fmt.Errorf("owner of %s: %w", path, err)
	}
	if !trustedOwner(owner) {
		return fmt.Errorf("%s was not made by an administrator: remove it and install again", path)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// config is what install tells the service.
type config struct {
	Account   string `json:"account"`             // the SID that may ask
	NoHistory bool   `json:"noHistory,omitempty"` // true when install --no-history switched it off
	// NoAdminQueries is absent in an older file, which reads as "on".
	NoAdminQueries bool `json:"noAdminQueries,omitempty"`
}

func writeConfig(dir string, c config) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return replaceFile(filepath.Join(dir, configName), data)
}

func readConfig(dir string) (config, error) {
	var c config
	data, err := os.ReadFile(filepath.Join(dir, configName))
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("%s: %w", configName, err)
	}
	return c, nil
}

// A service that has just reported Stopped may still hold its own image for a
// moment, and a scanner may hold a fresh file: the rename is tried again.
const (
	replaceWait  = 30 * time.Second
	replacePause = 100 * time.Millisecond
)

// replaceFile writes under a temporary name and renames over path.
func replaceFile(path string, data []byte) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := renameWhenFree(tmp, path, replaceWait); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// renameWhenFree renames from over to, retrying for at most wait while the
// target is held. Any other failure is returned at once.
func renameWhenFree(from, to string, wait time.Duration) error {
	for end := time.Now().Add(wait); ; time.Sleep(replacePause) {
		err := os.Rename(from, to)
		held := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
		if !held || time.Now().After(end) {
			return err
		}
	}
}

// sameFile reports whether both paths name one file.
func sameFile(a, b string) (bool, error) {
	ai, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	bi, err := os.Stat(b)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return os.SameFile(ai, bi), nil
}
