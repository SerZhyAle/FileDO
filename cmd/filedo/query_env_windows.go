package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const queryMachineEnvKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`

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

// queryPath answers which file a program name runs: every match over the search
// path in order, the first one marked, with the folders that are not there.
// Without a name it lists the folders of the search path.
func queryPath(ctx context.Context, args []string) (map[string]any, []string, error) {
	set, err := parseQueryArgs("path", args, nil, nil, 1)
	if err != nil {
		return nil, nil, err
	}
	name := ""
	if len(set.rest) == 1 {
		name = strings.TrimSpace(set.rest[0])
		if strings.ContainsAny(name, `\/:*?"<>|`) {
			return nil, nil, exitClassf(10, "query path takes a program name such as git, not a path: %q", name)
		}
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
	if name == "" {
		data["folders"] = folders
		lines = append(lines, fmt.Sprintf("%d folders on the search path, %d broken", len(folders), len(broken)))
		for _, f := range folders {
			lines = append(lines, queryPathFolderLine(f))
		}
	} else {
		matches := make([]queryPathMatch, 0)
		names := queryProgramNames(name, os.Getenv("PATHEXT"))
		for _, f := range folders {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if f.State != "ok" || f.DuplicateOf != 0 {
				continue
			}
			for _, n := range names {
				full := filepath.Join(f.Folder, n)
				// Lstat: a Store alias is a link that cannot be followed.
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
				matches = append(matches, queryPathMatch{
					Path: full, Position: f.Position, Wins: len(matches) == 0,
					SizeBytes: fi.Size(), ModifiedAt: queryTime(fi.ModTime()),
					AppAlias: fi.Size() == 0 && strings.Contains(strings.ToLower(full), `\microsoft\windowsapps\`),
				})
			}
		}
		data["name"], data["matches"] = name, matches
		runNumber("matched", len(matches))
		if len(matches) == 0 {
			lines = append(lines, fmt.Sprintf("%s is not on the search path", name))
		}
		for _, m := range matches {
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
