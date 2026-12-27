package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	queryMachineEnvKey         = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	queryFindExInfoBasic       = 1
	queryFindExSearchNameMatch = 0
	queryFindFirstExLargeFetch = 2
)

var procQueryFindFirstFileExW = windows.NewLazySystemDLL("kernel32.dll").NewProc("FindFirstFileExW")

type queryPathFolder struct {
	Position    int    `json:"position"`
	Folder      string `json:"folder"`
	State       string `json:"state"`  // ok, missing, not-a-folder, unreadable
	Source      string `json:"source"` // machine, user, process
	DuplicateOf int    `json:"duplicateOf,omitempty"`
	Message     string `json:"message,omitempty"`
}

type queryPathMatch struct {
	Path       string `json:"path"`
	Position   int    `json:"position"`
	Wins       bool   `json:"wins"`
	SizeBytes  int64  `json:"sizeBytes"`
	ModifiedAt string `json:"modifiedAt"`
	AppAlias   bool   `json:"appAlias,omitempty"` // a zero-byte Store alias, not a program file
}

// queryPathMaxNames bounds the program names of one `query path`.
const queryPathMaxNames = 1000

// queryPathProgram is the answer about one of several program names.
type queryPathProgram struct {
	Name    string           `json:"name"`
	Found   bool             `json:"found"`
	Matches []queryPathMatch `json:"matches"`
	names   []string         // the file names that would run it
	canScan bool
}

// queryPath answers which file a program name runs: every match over the search
// path in order, the first one marked, with the folders that are not there.
// Several names are answered one by one over one scan of each folder. Without a
// name it lists the folders of the search path.
func queryPath(ctx context.Context, args []string) (map[string]any, []string, error) {
	set, err := parseQueryArgs("path", args, nil, nil, queryPathMaxNames)
	if err != nil {
		return nil, nil, err
	}
	programs := make([]*queryPathProgram, 0, len(set.rest))
	for _, arg := range set.rest {
		name := strings.TrimSpace(arg)
		if strings.ContainsAny(name, `\/:*?"<>|`) {
			return nil, nil, exitClassf(10, "query path takes a program name such as git, not a path: %q", name)
		}
		programs = append(programs, &queryPathProgram{
			Name: name, Matches: make([]queryPathMatch, 0),
			names: queryProgramNames(name, os.Getenv("PATHEXT")), canScan: queryPathCanScan(name),
		})
	}
	var causes causeKeeper
	folders := queryPathFolders(os.Getenv("PATH"), &causes)
	broken := make([]queryPathFolder, 0)
	for _, f := range folders {
		if f.State != "ok" {
			broken = append(broken, f)
		}
	}
	data := map[string]any{"brokenFolders": broken}
	runNumber("folders", len(folders))
	runNumber("broken", len(broken))
	var lines []string
	if len(programs) == 0 {
		data["folders"] = folders
		lines = append(lines, fmt.Sprintf("%d folders on the search path, %d broken", len(folders), len(broken)))
		for _, f := range folders {
			lines = append(lines, queryPathFolderLine(f))
		}
	} else {
		if err := queryPathFind(ctx, folders, programs, &causes); err != nil {
			return nil, nil, err
		}
		matched, found := 0, 0
		for _, p := range programs {
			p.Found = len(p.Matches) > 0
			matched += len(p.Matches)
			if !p.Found {
				lines = append(lines, fmt.Sprintf("%s is not on the search path", p.Name))
				continue
			}
			found++
			for _, m := range p.Matches {
				word := "shadowed"
				if m.Wins {
					word = "runs"
				}
				note := ""
				if m.AppAlias {
					note = "  (Store app alias)"
				}
				lines = append(lines, fmt.Sprintf("%-12s  %3d  %s%s", word, m.Position, m.Path, note))
			}
		}
		runNumber("matched", matched)
		if len(programs) == 1 {
			data["name"], data["matches"] = programs[0].Name, programs[0].Matches
		} else {
			data["programs"] = programs
			runNumber("found", found)
			runNumber("missing", len(programs)-found)
		}
		for _, f := range broken {
			lines = append(lines, queryPathFolderLine(f))
		}
	}
	data["incomplete"] = causes.get() != nil
	if causes.get() != nil {
		return data, lines, causes.classify(errors.New("one or more folders of the search path could not be read"))
	}
	return data, lines, nil
}

// queryPathFind collects the matches of every program, reading each folder of
// the search path once: with the name as the prefix for one program, whole for
// several.
func queryPathFind(ctx context.Context, folders []queryPathFolder, programs []*queryPathProgram, causes *causeKeeper) error {
	want := map[string]bool{}
	pattern := "*"
	for _, p := range programs {
		if !p.canScan {
			continue
		}
		for _, n := range p.names {
			want[strings.ToLower(n)] = true
		}
		if len(programs) == 1 {
			pattern = p.Name + "*"
		}
	}
	for _, f := range folders {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if f.State != "ok" || f.DuplicateOf != 0 {
			continue
		}
		var found map[string]bool
		scanned := false
		if len(want) > 0 {
			var serr error
			found, serr = queryPathScanFolder(f.Folder, pattern, want)
			scanned = serr == nil
		}
		for _, p := range programs {
			candidates := p.names
			if scanned && p.canScan {
				candidates = nil
				for _, n := range p.names {
					if found[strings.ToLower(n)] {
						candidates = append(candidates, n)
					}
				}
			}
			queryPathCheckNames(f, candidates, causes, &p.Matches)
		}
	}
	return nil
}

func queryPathCanScan(name string) bool {
	return !strings.ContainsRune(name, '~') &&
		!strings.HasSuffix(name, ".") &&
		!strings.HasSuffix(name, " ")
}

// queryPathScanFolder enumerates dir once with pattern and returns the
// lowercase entry names present in want. Callers still Lstat each match so
// size, time and reparse-point checks never trust stale directory entries.
// Multiple names can share one scan by passing a broader pattern and want set.
func queryPathScanFolder(dir, pattern string, want map[string]bool) (map[string]bool, error) {
	if len(want) == 0 {
		return nil, nil
	}
	pat, err := windows.UTF16PtrFromString(filepath.Join(dir, pattern))
	if err != nil {
		return nil, err
	}
	var fd windows.Win32finddata
	r1, _, e1 := procQueryFindFirstFileExW.Call(
		uintptr(unsafe.Pointer(pat)),
		queryFindExInfoBasic,
		uintptr(unsafe.Pointer(&fd)),
		queryFindExSearchNameMatch,
		0,
		queryFindFirstExLargeFetch,
	)
	h := windows.Handle(r1)
	if h == windows.InvalidHandle {
		if errors.Is(e1, windows.ERROR_FILE_NOT_FOUND) {
			return nil, nil
		}
		return nil, e1
	}
	defer windows.FindClose(h)
	var found map[string]bool
	for {
		lower := strings.ToLower(windows.UTF16ToString(fd.FileName[:]))
		if want[lower] {
			if found == nil {
				found = make(map[string]bool, len(want))
			}
			found[lower] = true
			if len(found) == len(want) {
				break
			}
		}
		if err := windows.FindNextFile(h, &fd); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return nil, err
		}
	}
	return found, nil
}

func queryPathCheckNames(f queryPathFolder, names []string, causes *causeKeeper, matches *[]queryPathMatch) {
	for _, n := range names {
		full := filepath.Join(f.Folder, n)
		// Lstat: a Store alias is a link that cannot be followed, and directory
		// entry size/time can be stale for hard-linked or open files.
		fi, serr := os.Lstat(full)
		if serr != nil {
			if !errors.Is(serr, os.ErrNotExist) {
				causes.keep(serr)
			}
			continue
		}
		if fi.IsDir() {
			continue
		}
		*matches = append(*matches, queryPathMatch{
			Path: full, Position: f.Position, Wins: len(*matches) == 0,
			SizeBytes: fi.Size(), ModifiedAt: queryTime(fi.ModTime()),
			AppAlias: fi.Size() == 0 && strings.Contains(strings.ToLower(full), `\microsoft\windowsapps\`),
		})
	}
}

func queryPathFolderLine(f queryPathFolder) string {
	line := fmt.Sprintf("%-12s  %3d  %s  (%s)", f.State, f.Position, f.Folder, f.Source)
	if f.DuplicateOf != 0 {
		line += fmt.Sprintf(" same as %d", f.DuplicateOf)
	}
	return line
}

func queryPathFolders(pathValue string, causes *causeKeeper) []queryPathFolder {
	norm := func(s string) string { return strings.ToLower(strings.TrimRight(filepath.Clean(s), `\`)) }
	origin := map[string]string{}
	for _, src := range []string{"user", "machine"} { // machine last: Windows puts it first
		vars, err := queryStoredEnv(src)
		if err != nil {
			continue // only the label is lost
		}
		for _, v := range vars {
			if strings.EqualFold(v.Name, "Path") {
				for _, f := range filepath.SplitList(v.expanded) {
					origin[norm(f)] = src
				}
			}
		}
	}
	folders := make([]queryPathFolder, 0)
	seen := map[string]int{}
	for _, dir := range filepath.SplitList(pathValue) {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		f := queryPathFolder{Position: len(folders) + 1, Folder: dir, State: "ok", Source: origin[norm(dir)]}
		if f.Source == "" {
			f.Source = "process"
		}
		if first, ok := seen[norm(dir)]; ok {
			f.DuplicateOf, f.State = first, folders[first-1].State
		} else {
			seen[norm(dir)] = f.Position
			fi, err := os.Stat(dir)
			switch {
			case errors.Is(err, os.ErrNotExist):
				f.State = "missing"
			case err != nil:
				f.State, f.Message = "unreadable", err.Error()
				causes.keep(err)
			case !fi.IsDir():
				f.State = "not-a-folder"
			}
		}
		folders = append(folders, f)
	}
	return folders
}

// queryProgramNames is the file names Windows tries for a typed program name, in
// order: the name itself when it carries an extension, then every PATHEXT one.
func queryProgramNames(name, pathext string) []string {
	if pathext == "" {
		pathext = ".COM;.EXE;.BAT;.CMD"
	}
	var names []string
	if filepath.Ext(name) != "" {
		names = append(names, name)
	}
	for _, ext := range strings.Split(pathext, ";") {
		if ext = strings.TrimSpace(ext); strings.HasPrefix(ext, ".") {
			names = append(names, name+strings.ToLower(ext))
		}
	}
	return names
}

type queryEnvVar struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Masked   bool   `json:"masked"`
	expanded string // never printed
}

// queryStoredEnv reads the variables Windows keeps for the computer or this user.
func queryStoredEnv(scope string) ([]queryEnvVar, error) {
	root, path := registry.LOCAL_MACHINE, queryMachineEnvKey
	if scope == "user" {
		root, path = registry.CURRENT_USER, "Environment"
	}
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return nil, fmt.Errorf("read the %s environment variables: %w", scope, err)
	}
	defer k.Close()
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return nil, fmt.Errorf("read the %s environment variables: %w", scope, err)
	}
	vars := make([]queryEnvVar, 0, len(names))
	for _, n := range names {
		v, typ, err := k.GetStringValue(n)
		if errors.Is(err, registry.ErrUnexpectedType) {
			continue // not text: not a variable
		}
		if err != nil {
			return nil, fmt.Errorf("read the %s environment variables: %w", scope, err)
		}
		expanded := v
		if typ == registry.EXPAND_SZ {
			if x, xerr := registry.ExpandString(v); xerr == nil {
				expanded = x
			}
		}
		vars = append(vars, queryEnvVar{Name: n, Value: v, expanded: expanded})
	}
	return vars, nil
}

func queryEnv(_ context.Context, args []string) (map[string]any, []string, error) {
	set, err := parseQueryArgs("env", args, []string{"--match", "--scope"}, []string{"--reveal"}, 1)
	if err != nil {
		return nil, nil, err
	}
	scope, err := set.oneOf("env", "--scope", "process", "process", "user", "machine")
	if err != nil {
		return nil, nil, err
	}
	var all []queryEnvVar
	if scope == "process" {
		for _, pair := range os.Environ() {
			// "=C:" entries are cmd's own current-folder notes, not variables.
			if i := strings.IndexByte(pair, '='); i > 0 {
				all = append(all, queryEnvVar{Name: pair[:i], Value: pair[i+1:]})
			}
		}
	} else if all, err = queryStoredEnv(scope); err != nil {
		return nil, nil, err
	}
	items := make([]queryEnvVar, 0)
	masked := 0
	for _, v := range all {
		if len(set.rest) == 1 && !strings.EqualFold(v.Name, set.rest[0]) || !set.match(v.Name) {
			continue
		}
		// A shell's current-folder variables only sound like a password.
		if !strings.EqualFold(v.Name, "PWD") && !strings.EqualFold(v.Name, "OLDPWD") {
			v.Value, v.Masked = queryMaskText(v.Name, v.Value, set.flags["--reveal"])
		}
		if v.Masked {
			masked++
		}
		items = append(items, v)
	}
	sort.Slice(items, func(i, j int) bool { return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name) })
	lines := []string{fmt.Sprintf("%d %s environment variables", len(items), scope)}
	for _, v := range items {
		lines = append(lines, v.Name+"="+v.Value)
	}
	if masked > 0 {
		lines = append(lines, fmt.Sprintf("%d masked; --reveal shows them", masked))
	}
	runNumber("total", len(all))
	runNumber("matched", len(items))
	runNumber("masked", masked)
	return map[string]any{"scope": scope, "variables": items}, lines, nil
}
