//go:build windows

package main

// Live read-only Windows sources for the assistant catalog (FILEDO-0739,
// FILEDO-0753, SIBLING-INVOCATION 0.6 section 8 item B).
// Every reader below only reads: registry values and key names, environment
// variables, path combines, and passive file metadata. Nothing is started,
// written, enumerated for content, elevated, or sent anywhere.

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// assistantRegistryString reads one string value, or "" when absent.
func assistantRegistryString(key registry.Key, path, name string) string {
	k, err := registry.OpenKey(key, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

// assistantRegistrySubKeys lists subkey names, or nil when unreadable.
func assistantRegistrySubKeys(key registry.Key, path string, view uint32) []string {
	k, err := registry.OpenKey(key, path, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE|view)
	if err != nil {
		return nil
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	return names
}

// exeOfAssistantCommand extracts the executable from an installer open-command
// string: a leading quoted path, else the text through ".exe". It mirrors the
// portfolio finder's parser without starting anything.
func exeOfAssistantCommand(command string) string {
	text := strings.TrimSpace(command)
	if text == "" {
		return ""
	}
	var exe string
	if strings.HasPrefix(text, `"`) {
		closing := strings.Index(text[1:], `"`)
		if closing < 1 {
			return ""
		}
		exe = text[1 : 1+closing]
	} else {
		dot := strings.Index(strings.ToLower(text), ".exe")
		if dot < 1 {
			return ""
		}
		exe = text[:dot+4]
	}
	exe = strings.TrimSpace(assistantExpandWinEnv(exe))
	if exe == "" {
		return ""
	}
	return exe
}

// liveAssistantSources fills the discovery seam from read-only Windows
// sources in contract order B. A caller passes the current pins (usually
// readAssistantPinned); fileExists stays siblingFileExists at the call site.
func liveAssistantSources(pinned map[string]string) assistantSources {
	src := assistantSources{
		pinned:        pinned,
		versionReader: readPEVersionInfo,
		fileModTime:   assistantDefaultModTime,
	}
	for _, a := range knownAssistants() {
		for _, id := range a.productIDs {
			recKey := `Software\SZA\Programs\` + id
			if exe := assistantRegistryString(registry.CURRENT_USER, recKey, "Exe"); exe != "" {
				if src.records == nil {
					src.records = map[string]string{}
				}
				src.records[id] = exe
				if ver := assistantRegistryString(registry.CURRENT_USER, recKey, "Version"); ver != "" {
					if src.recordVersions == nil {
						src.recordVersions = map[string]string{}
					}
					src.recordVersions[id] = ver
				}
			}
		}
		for _, exe := range a.exeNames {
			if cmd, err := assistantApplicationsCommand(exe); err == nil && cmd != "" {
				if parsed := exeOfAssistantCommand(cmd); parsed != "" {
					if src.applications == nil {
						src.applications = map[string]string{}
					}
					if _, dup := src.applications[strings.ToLower(exe)]; !dup {
						src.applications[strings.ToLower(exe)] = parsed
					}
				}
			}
			if ap := assistantAppPath(exe); ap != "" {
				if src.appPaths == nil {
					src.appPaths = map[string]string{}
				}
				if _, dup := src.appPaths[strings.ToLower(exe)]; !dup {
					src.appPaths[strings.ToLower(exe)] = ap
				}
			}
		}
	}
	if pathEnv := os.Getenv("PATH"); pathEnv != "" {
		for _, d := range strings.Split(pathEnv, string(os.PathListSeparator)) {
			if t := strings.Trim(strings.TrimSpace(d), `"`); t != "" {
				src.pathDirs = append(src.pathDirs, t)
			}
		}
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		src.winGetDirs = []string{filepath.Join(local, "Microsoft", "WinGet", "Links")}
	}
	src.uninstall = liveUninstallEntries()
	for _, a := range knownAssistants() {
		for _, pkg := range a.packageNames {
			for _, exe := range a.exeNames {
				if hits := liveStoreCopies(pkg, exe); len(hits) > 0 {
					if src.storeCopies == nil {
						src.storeCopies = map[assistantStoreKey][]assistantStoreCopy{}
					}
					src.storeCopies[assistantStoreKey{pkg: pkg, exe: exe}] = hits
				}
			}
			if aumids := liveStoreAumids(pkg, a.storeAppID); len(aumids) > 0 {
				if src.storeAumids == nil {
					src.storeAumids = map[string][]assistantStoreAumid{}
				}
				src.storeAumids[pkg] = aumids
			}
		}
	}
	return src
}

// assistantApplicationsCommand reads the installer's
// Applications<exe>\shell\open\command entry from the merged class view.
func assistantApplicationsCommand(exe string) (string, error) {
	k, err := registry.OpenKey(registry.CLASSES_ROOT, `Applications\`+exe+`\shell\open\command`, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close()
	v, _, err := k.GetStringValue("")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(v), nil
}

// assistantAppPath reads the App Paths default value, user hive first.
func assistantAppPath(exe string) string {
	for _, hive := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		if v := assistantRegistryString(hive, `Software\Microsoft\Windows\CurrentVersion\App Paths\`+exe, ""); v != "" {
			return strings.Trim(strings.TrimSpace(assistantExpandWinEnv(v)), `"`)
		}
	}
	return ""
}

// liveUninstallEntries reads (subkey, DisplayName, DisplayVersion,
// InstallLocation, DisplayIcon) from the per-user and both machine Uninstall
// views.
func liveUninstallEntries() []uninstallEntry {
	var out []uninstallEntry
	type root struct {
		key  registry.Key
		view uint32
	}
	for _, r := range []root{{registry.CURRENT_USER, 0}, {registry.LOCAL_MACHINE, registry.WOW64_64KEY}, {registry.LOCAL_MACHINE, registry.WOW64_32KEY}} {
		for _, name := range assistantRegistrySubKeys(r.key, `Software\Microsoft\Windows\CurrentVersion\Uninstall`, r.view) {
			base := `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + name
			out = append(out, uninstallEntry{
				key:             name,
				displayName:     assistantRegistryViewString(r.key, base, "DisplayName", r.view),
				displayVersion:  assistantRegistryViewString(r.key, base, "DisplayVersion", r.view),
				installLocation: assistantRegistryViewString(r.key, base, "InstallLocation", r.view),
				displayIcon:     assistantRegistryViewString(r.key, base, "DisplayIcon", r.view),
			})
		}
	}
	return out
}

// assistantRegistryViewString reads one string value under a registry view.
func assistantRegistryViewString(key registry.Key, path, name string, view uint32) string {
	k, err := registry.OpenKey(key, path, registry.QUERY_VALUE|view)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

const assistantPackagesKey = `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`

// liveStoreCopies resolves every matching Store package hit so passive
// version ranking sees all installed versions: each entry carries the exe
// inside the package, the verified WindowsApps execution alias (when that
// alias belongs to the matched package family), and the package version
// parsed from PackageFullName.
func liveStoreCopies(pkgPrefix, exe string) []assistantStoreCopy {
	var out []assistantStoreCopy
	local := os.Getenv("LOCALAPPDATA")
	for _, full := range assistantRegistrySubKeys(registry.CURRENT_USER, assistantPackagesKey, 0) {
		if !assistantStorePackageMatches(full, pkgPrefix) {
			continue
		}
		root := assistantRegistryString(registry.CURRENT_USER, assistantPackagesKey+`\`+full, "PackageRootFolder")
		if strings.TrimSpace(root) == "" {
			continue
		}
		hit := assistantStoreCopy{
			pkgPath: filepath.Join(root, exe),
			version: assistantStorePackageVersion(full),
		}
		family := assistantStorePackageFamilyName(full)
		if local != "" && family != "" {
			apps := filepath.Join(local, "Microsoft", "WindowsApps")
			alias := filepath.Join(apps, exe)
			familyTwin := filepath.Join(apps, family, exe)
			if siblingFileExists(alias) && siblingFileExists(familyTwin) {
				hit.aliasPath = alias
			}
		}
		out = append(out, hit)
	}
	return out
}

// liveStoreAumids returns every matching AUMID activation identity
// (<PackageFamilyName>!<AppId>) with its passive package version for explicit
// GUI launch when no direct alias exists. Discovery never activates it.
func liveStoreAumids(pkgPrefix, appID string) []assistantStoreAumid {
	if strings.TrimSpace(pkgPrefix) == "" || strings.TrimSpace(appID) == "" {
		return nil
	}
	trimmedAppID := strings.TrimSpace(appID)
	var out []assistantStoreAumid
	for _, full := range assistantRegistrySubKeys(registry.CURRENT_USER, assistantPackagesKey, 0) {
		if !assistantStorePackageMatches(full, pkgPrefix) {
			continue
		}
		if family := assistantStorePackageFamilyName(full); family != "" {
			out = append(out, assistantStoreAumid{
				aumid:   family + "!" + trimmedAppID,
				version: assistantStorePackageVersion(full),
			})
		}
	}
	return out
}
