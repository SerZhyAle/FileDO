//go:build windows

package engineclient

import "golang.org/x/sys/windows/registry"

const (
	cfaPolicyKey = `SOFTWARE\Policies\Microsoft\Windows Defender\Windows Defender Exploit Guard\Controlled Folder Access`
	cfaLocalKey  = `SOFTWARE\Microsoft\Windows Defender\Windows Defender Exploit Guard\Controlled Folder Access`
	cfaValueName = "EnableControlledFolderAccess"
)

// systemControlledFolderAccessBlocks reads the mode, the Policies path first
// (WINDOWS-FILE-ENGINE rule 16). Only the value 1 is block mode; audit and the
// disk-only modes are not.
func systemControlledFolderAccessBlocks() bool {
	for _, path := range []string{cfaPolicyKey, cfaLocalKey} {
		if v, ok := readLocalMachineInteger(path, cfaValueName); ok {
			return v == 1
		}
	}
	return false
}

func readLocalMachineInteger(keyPath, valueName string) (uint64, bool) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, keyPath, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return 0, false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(valueName)
	if err != nil {
		return 0, false
	}
	return v, true
}
