package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	queryUninstallKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`
	queryPackagesKey  = `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`
)

type queryApp struct {
	Name        string `json:"name"`
	Version     string `json:"version,omitempty"`
	Publisher   string `json:"publisher,omitempty"`
	Scope       string `json:"scope"`  // machine, user
	Source      string `json:"source"` // desktop, store, winget, scoop, chocolatey
	ID          string `json:"id"`
	InstalledOn string `json:"installedOn,omitempty"`
	Location    string `json:"location,omitempty"`
	// The last two are filled only for --all-entries.
	ProductCode string `json:"productCode,omitempty"`
	Hidden      bool   `json:"hidden,omitempty"`
}

type queryAppSource struct {
	Source  string `json:"source"`
	Status  string `json:"status"` // read, absent, unreadable
	Found   int    `json:"found"`
	Message string `json:"message,omitempty"`
}

var (
	procSHLoadIndirectString       = windows.NewLazySystemDLL("shlwapi.dll").NewProc("SHLoadIndirectString")
	procGetPackagesByPackageFamily = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetPackagesByPackageFamily")
)

// queryApps lists what is installed for this computer and this user: desktop
// programs, Store packages, and what winget, Scoop and Chocolatey keep.
func queryApps(ctx context.Context, args []string) (map[string]any, []string, error) {
	set, err := parseQueryArgs("apps", args, []string{"--match", "--source"}, []string{"--all-entries"}, 0)
	if err != nil {
		return nil, nil, err
	}
	want, err := set.oneOf("apps", "--source", "", "desktop", "store", "winget", "scoop", "chocolatey")
	if err != nil {
		return nil, nil, err
	}
	every := set.flags["--all-entries"]
	if every && want != "" && want != "desktop" && want != "winget" {
		return nil, nil, exitClassf(10, "query apps: --all-entries lists uninstall entries, which --source %s does not read", want)
	}
	readers := []struct {
		name string
		read func(context.Context) ([]queryApp, error)
	}{
		// winget's portable programs stand in the same list
		{"desktop", func(ctx context.Context) ([]queryApp, error) { return readDesktopApps(ctx, every) }},
		{"store", readStoreApps},
		{"scoop", readScoopApps},
		{"chocolatey", readChocolateyApps},
	}
	items := make([]queryApp, 0)
	sources := make([]queryAppSource, 0, len(readers))
	total := 0
	var causes causeKeeper
	for _, r := range readers {
		if want != "" && want != r.name && !(want == "winget" && r.name == "desktop") ||
			every && r.name != "desktop" {
			continue
		}
		found, err := r.read(ctx)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		src := queryAppSource{Source: r.name, Status: "read", Found: len(found)}
		if errors.Is(err, os.ErrNotExist) {
			if len(found) == 0 {
				src.Status = "absent"
			}
		} else if err != nil {
			src.Status, src.Message = "unreadable", err.Error()
			causes.keep(err)
		}
		sources = append(sources, src)
		total += len(found)
		for _, a := range found {
			if (want == "" || a.Source == want) && set.match(a.Name, a.ID, a.Publisher) {
				items = append(items, a)
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name) })
	runNumber("total", total)
	runNumber("matched", len(items))
	lines := []string{fmt.Sprintf("%d installed apps", len(items))}
	for _, a := range items {
		lines = append(lines, fmt.Sprintf("%-10s  %-7s  %s  %s  %s", a.Source, a.Scope, a.Name, a.Version, a.Publisher))
	}
	data := map[string]any{"apps": items, "sources": sources, "incomplete": causes.get() != nil}
	if causes.get() != nil {
		for _, s := range sources {
			if s.Status == "unreadable" {
				lines = append(lines, fmt.Sprintf("Could not read all %s apps: %s", s.Source, s.Message))
			}
		}
		return data, lines, causes.classify(errors.New("one or more app lists could not be read"))
	}
	return data, lines, nil
}

// readDesktopApps reads the lists behind Settings > Installed apps. Updates and
// parts that Windows itself hides there are left out and equal entries are merged,
// unless every uninstall entry is asked for.
func readDesktopApps(ctx context.Context, every bool) ([]queryApp, error) {
	var apps []queryApp
	var failed error
	seen := map[string]bool{}
	for _, hive := range []struct {
		root  registry.Key
		view  uint32
		scope string
	}{
		{registry.LOCAL_MACHINE, registry.WOW64_64KEY, "machine"},
		{registry.LOCAL_MACHINE, registry.WOW64_32KEY, "machine"},
		{registry.CURRENT_USER, 0, "user"},
	} {
		list, err := registry.OpenKey(hive.root, queryUninstallKey, registry.ENUMERATE_SUB_KEYS|hive.view)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		ids, err := list.ReadSubKeyNames(-1)
		list.Close()
		failed = errors.Join(failed, err)
		for _, id := range ids {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			k, err := registry.OpenKey(hive.root, queryUninstallKey+`\`+id, registry.QUERY_VALUE|hive.view)
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					failed = errors.Join(failed, err)
				}
				continue
			}
			text := func(name string) string {
				v, _, _ := k.GetStringValue(name)
				return strings.TrimSpace(v)
			}
			hidden, _, _ := k.GetIntegerValue("SystemComponent")
			a := queryApp{Name: text("DisplayName"), Version: text("DisplayVersion"), Publisher: text("Publisher"),
				Scope: hive.scope, Source: "desktop", ID: id, Location: text("InstallLocation")}
			if d := text("InstallDate"); len(d) == 8 {
				a.InstalledOn = d[:4] + "-" + d[4:6] + "-" + d[6:]
			}
			if pkg := text("WinGetPackageIdentifier"); pkg != "" {
				a.Source, a.ID = "winget", pkg
			}
			part := text("ParentKeyName") != ""
			msi, _, _ := k.GetIntegerValue("WindowsInstaller")
			k.Close()
			if every {
				// An MSI product is registered under its product code.
				if _, err := windows.GUIDFromString(id); err == nil && msi == 1 {
					a.ProductCode = id
				}
				a.Hidden = hidden == 1 || part
				if a.Name == "" {
					a.Name = id
				}
				apps = append(apps, a)
				continue
			}
			key := strings.ToLower(hive.scope + "|" + a.ID + "|" + a.Name + "|" + a.Version)
			if a.Name == "" || hidden == 1 || part || seen[key] {
				continue
			}
			seen[key] = true
			apps = append(apps, a)
		}
	}
	return apps, failed
}

type appxManifest struct {
	Identity struct {
		Publisher string `xml:"Publisher,attr"`
	} `xml:"Identity"`
	Properties struct {
		Framework   bool   `xml:"Framework"`
		DisplayName string `xml:"DisplayName"`
		Publisher   string `xml:"PublisherDisplayName"`
	} `xml:"Properties"`
}

// readStoreApps reads the packages registered for this user. The registry list
// gives the names but keeps old versions too, so Windows is asked which package of
// each family is installed. Shared runtimes and language or scale parts are not
// apps and are left out.
func readStoreApps(ctx context.Context) ([]queryApp, error) {
	list, err := registry.OpenKey(registry.CURRENT_USER, queryPackagesKey, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil, err
	}
	defer list.Close()
	ids, err := list.ReadSubKeyNames(-1)
	if err != nil {
		return nil, err
	}
	if err := procGetPackagesByPackageFamily.Find(); err != nil {
		return nil, err
	}
	installed := map[string]map[string]bool{} // by family
	var apps []queryApp
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Name_Version_Architecture_ResourceId_PublisherId
		parts := strings.Split(id, "_")
		if len(parts) != 5 || strings.HasPrefix(strings.ToLower(parts[3]), "split.") {
			continue
		}
		family := parts[0] + "_" + parts[4]
		now, asked := installed[family]
		if !asked {
			if now, err = queryInstalledPackages(family); err != nil {
				return nil, fmt.Errorf("ask Windows about the package %s: %w", family, err)
			}
			installed[family] = now
		}
		if !now[strings.ToLower(id)] {
			continue
		}
		k, err := registry.OpenKey(list, id, registry.QUERY_VALUE)
		if err != nil {
			continue // removed since the list was read
		}
		root, _, _ := k.GetStringValue("PackageRootFolder")
		shown, _, _ := k.GetStringValue("DisplayName")
		framework, _, _ := k.GetIntegerValue("Framework")
		k.Close()
		var m appxManifest
		if raw, err := os.ReadFile(filepath.Join(root, "AppxManifest.xml")); err == nil && root != "" {
			_ = xml.Unmarshal(raw, &m) // what is missing falls back to the package name
		}
		if m.Properties.Framework || framework == 1 {
			continue
		}
		a := queryApp{Name: parts[0], Version: parts[1], Scope: "user", Source: "store", ID: family, Location: root}
		for _, name := range []string{m.Properties.DisplayName, queryIndirectText(shown)} {
			if name != "" && !strings.HasPrefix(name, "ms-resource:") && !strings.HasPrefix(name, "@{") {
				a.Name = name
				break
			}
		}
		a.Publisher = m.Properties.Publisher
		if a.Publisher == "" || strings.HasPrefix(a.Publisher, "ms-resource:") {
			a.Publisher = ""
			for _, part := range strings.Split(m.Identity.Publisher, ",") {
				if name, ok := strings.CutPrefix(strings.TrimSpace(part), "O="); ok {
					a.Publisher = strings.Trim(name, `"`)
				}
			}
		}
		apps = append(apps, a)
	}
	return apps, nil
}

// queryInstalledPackages is the full names, in lower case, of the family's packages
// that are installed for this user.
func queryInstalledPackages(family string) (map[string]bool, error) {
	p, err := windows.UTF16PtrFromString(family)
	if err != nil {
		return nil, err
	}
	var count, length uint32
	var names []*uint16
	var buf []uint16
	for range 3 { // the set may grow between the two calls
		var namesPtr, bufPtr unsafe.Pointer
		if count > 0 && length > 0 {
			names, buf = make([]*uint16, count), make([]uint16, length)
			namesPtr, bufPtr = unsafe.Pointer(&names[0]), unsafe.Pointer(&buf[0])
		}
		r, _, _ := procGetPackagesByPackageFamily.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&count)),
			uintptr(namesPtr), uintptr(unsafe.Pointer(&length)), uintptr(bufPtr))
		switch syscall.Errno(r) {
		case 0:
			found := make(map[string]bool, count)
			for _, n := range names[:min(int(count), len(names))] {
				found[strings.ToLower(windows.UTF16PtrToString(n))] = true
			}
			runtime.KeepAlive(buf)
			return found, nil
		case windows.ERROR_INSUFFICIENT_BUFFER:
		default:
			return nil, syscall.Errno(r)
		}
	}
	return nil, windows.ERROR_INSUFFICIENT_BUFFER
}

// queryIndirectText resolves "@{package?ms-resource://..}" to the text it names.
func queryIndirectText(s string) string {
	if !strings.HasPrefix(s, "@") {
		return s
	}
	p, err := windows.UTF16PtrFromString(s)
	if err != nil || procSHLoadIndirectString.Find() != nil {
		return ""
	}
	var buf [512]uint16
	if hr, _, _ := procSHLoadIndirectString.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0); hr != 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

func readScoopApps(ctx context.Context) ([]queryApp, error) {
	home, _ := os.UserHomeDir()
	user, global := os.Getenv("SCOOP"), os.Getenv("SCOOP_GLOBAL")
	if user == "" {
		user = filepath.Join(home, "scoop")
	}
	if global == "" {
		global = filepath.Join(os.Getenv("ProgramData"), "scoop")
	}
	var apps []queryApp
	var failed error
	for _, place := range [][2]string{{user, "user"}, {global, "machine"}} {
		folders, err := os.ReadDir(filepath.Join(place[0], "apps"))
		failed = errors.Join(failed, err)
		for _, f := range folders {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			current := filepath.Join(place[0], "apps", f.Name(), "current")
			raw, err := os.ReadFile(filepath.Join(current, "manifest.json"))
			if err != nil {
				continue // a folder left behind by an uninstall
			}
			var m struct {
				Version string `json:"version"`
			}
			_ = json.Unmarshal(raw, &m)
			apps = append(apps, queryApp{Name: f.Name(), Version: m.Version, Scope: place[1], Source: "scoop", ID: f.Name(), Location: current})
		}
	}
	return apps, queryRealFailure(failed)
}

func readChocolateyApps(ctx context.Context) ([]queryApp, error) {
	root := os.Getenv("ChocolateyInstall")
	if root == "" {
		root = filepath.Join(os.Getenv("ProgramData"), "chocolatey")
	}
	folders, err := os.ReadDir(filepath.Join(root, "lib"))
	if err != nil {
		return nil, err
	}
	var apps []queryApp
	for _, f := range folders {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		location := filepath.Join(root, "lib", f.Name())
		raw, err := os.ReadFile(filepath.Join(location, f.Name()+".nuspec"))
		if err != nil {
			continue // a folder left behind by an uninstall
		}
		var m struct {
			Metadata struct {
				ID      string `xml:"id"`
				Version string `xml:"version"`
				Title   string `xml:"title"`
				Authors string `xml:"authors"`
			} `xml:"metadata"`
		}
		_ = xml.Unmarshal(raw, &m)
		a := queryApp{Name: m.Metadata.Title, Version: m.Metadata.Version, Publisher: m.Metadata.Authors,
			Scope: "machine", Source: "chocolatey", ID: f.Name(), Location: location}
		if a.Name == "" {
			a.Name = f.Name()
		}
		apps = append(apps, a)
	}
	return apps, nil
}

// queryRealFailure keeps "not installed here" apart from "could not look": of
// several joined errors, a missing folder counts only when nothing worse happened.
func queryRealFailure(err error) error {
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return err
	}
	var missing error
	for _, e := range joined.Unwrap() {
		if e = queryRealFailure(e); e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		} else if e != nil {
			missing = e
		}
	}
	return missing
}
