//go:build windows

package fmsworker

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The check of DISK-SHARE-66: a service outside Program Files is sent a password only when no ordinary
// account can put its own program where the password goes. Anything that cannot be read refuses.

// trustedSIDs may own and change the service's program and the folders above it.
var trustedSIDs = map[string]bool{
	"S-1-5-18":     true, // SYSTEM
	"S-1-5-32-544": true, // Administrators
	"S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464": true, // TrustedInstaller
}

// ownerRightsSID grants to whoever owns the object, and the owner is held to trustedSIDs.
const ownerRightsSID = "S-1-3-4"

const (
	fileDeleteChild = 0x0040
	fileWriteEA     = 0x0010

	// replaceRights rename or delete an element, remove a child of a folder, or rewrite who may.
	replaceRights = windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_ALL | fileDeleteChild
	// writeRights, asked of the image and of its own folder, also write the image or add an entry beside it
	// (data or new file, append or new folder, attributes).
	writeRights = replaceRights | windows.GENERIC_WRITE | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA |
		fileWriteEA | windows.FILE_WRITE_ATTRIBUTES

	aceAllowed         = 0
	aceDenied          = 1
	aceDeniedObject    = 6
	aceAllowedCallback = 9
	aceDeniedCallback  = 10
	aceDeniedCbObject  = 12
)

// protectedImage reports why the program at image is not in a protected folder of a local fixed drive; nil
// when it is. The final path is judged, with every junction and symbolic link resolved.
func protectedImage(image string) error {
	final, err := finalPath(image)
	if err != nil {
		return fmt.Errorf("the program path cannot be resolved: %w", err)
	}
	if !strings.EqualFold(filepath.Base(final), workerImageName) {
		return errors.New("the program path resolves to another program")
	}
	return protectedChain(final)
}

// protectedChain judges a resolved drive-letter path and every folder above it up to the drive's root.
func protectedChain(final string) error {
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(final) + `\`)
	if err != nil {
		return err
	}
	if windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return errors.New("it is not on a local fixed drive")
	}
	rights := uint32(writeRights) // the image, then its folder
	for i, path := 0, final; ; i++ {
		if i == 2 {
			rights = replaceRights
		}
		sd, err := windows.GetNamedSecurityInfo(`\\?\`+path, windows.SE_FILE_OBJECT,
			windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err == nil {
			err = heldByTrusted(sd, rights)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		up := filepath.Dir(path)
		if up == path {
			return nil
		}
		path = up
	}
}

// heldByTrusted refuses an owner outside trustedSIDs and any other account that is granted one of rights on
// this object. A denial is not taken away from a grant, which only refuses more.
func heldByTrusted(sd *windows.SECURITY_DESCRIPTOR, rights uint32) error {
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return errors.New("its owner cannot be read")
	}
	if !trustedSIDs[owner.String()] {
		return fmt.Errorf("it is owned by %s", owner)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil { // no list at all grants everything to everyone
		return errors.New("it has no readable access list")
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("its access list cannot be read: %w", err)
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		switch ace.Header.AceType {
		case aceDenied, aceDeniedObject, aceDeniedCallback, aceDeniedCbObject:
			continue
		case aceAllowed, aceAllowedCallback:
		default:
			return fmt.Errorf("its access list has an entry of unknown kind %d", ace.Header.AceType)
		}
		if uint32(ace.Mask)&rights == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		if !trustedSIDs[sid] && sid != ownerRightsSID {
			return fmt.Errorf("account %s can change it", sid)
		}
	}
	return nil
}

// finalPath is the drive-letter path of the file that path leads to.
func finalPath(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0) // 0: normalized, DOS volume name
	if err != nil {
		return "", err
	}
	if n == 0 || int(n) >= len(buf) {
		return "", errors.New("the final path does not fit")
	}
	final, ok := strings.CutPrefix(windows.UTF16ToString(buf[:n]), `\\?\`)
	if !ok || len(final) < 3 || final[1] != ':' { // \\?\UNC\... and volume GUID paths are no local drive
		return "", errors.New("it is not on a drive of this computer")
	}
	return final, nil
}
