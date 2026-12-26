package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	queryRegistryDefaultLimit = 200
	queryRegistryMaxLimit     = 5000
	queryRegistryMaxBytes     = 64 * 1024 // of one value; the rest is cut and said so
	queryRegistryDefaultName  = "(Default)"
)

type queryRegistryRoot struct {
	key  registry.Key
	name string
}

var queryRegistryRoots = map[string]queryRegistryRoot{
	"hklm": {registry.LOCAL_MACHINE, "HKLM"}, "hkey_local_machine": {registry.LOCAL_MACHINE, "HKLM"},
	"hkcu": {registry.CURRENT_USER, "HKCU"}, "hkey_current_user": {registry.CURRENT_USER, "HKCU"},
	"hkcr": {registry.CLASSES_ROOT, "HKCR"}, "hkey_classes_root": {registry.CLASSES_ROOT, "HKCR"},
	"hku": {registry.USERS, "HKU"}, "hkey_users": {registry.USERS, "HKU"},
	"hkcc": {registry.CURRENT_CONFIG, "HKCC"}, "hkey_current_config": {registry.CURRENT_CONFIG, "HKCC"},
}

var registryTypeNames = []string{"REG_NONE", "REG_SZ", "REG_EXPAND_SZ", "REG_BINARY", "REG_DWORD",
	"REG_DWORD_BIG_ENDIAN", "REG_LINK", "REG_MULTI_SZ", "REG_RESOURCE_LIST", "REG_FULL_RESOURCE_DESCRIPTOR",
	"REG_RESOURCE_REQUIREMENTS_LIST", "REG_QWORD"}

type queryRegistryValue struct {
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Value     any    `json:"value"` // text, a number, a list of texts, or bytes in hex
	Masked    bool   `json:"masked,omitempty"`
	SizeBytes int    `json:"sizeBytes"`
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
}

// queryRegistryKey is one key below the asked one, listed by --recurse.
type queryRegistryKey struct {
	Key    string               `json:"key"`
	Values []queryRegistryValue `json:"values"`
	Error  string               `json:"error,omitempty"`
}

// parseRegistryPath accepts HKLM\.., HKEY_LOCAL_MACHINE\.. and PowerShell's
// HKLM:\.. and Registry::HKEY_LOCAL_MACHINE\...
func parseRegistryPath(raw string) (root registry.Key, sub, full string, err error) {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "::"); i >= 0 {
		s = s[i+2:]
	}
	head, sub, _ := strings.Cut(s, `\`)
	r, ok := queryRegistryRoots[strings.ToLower(strings.TrimSuffix(head, ":"))]
	if !ok {
		return 0, "", "", exitClassf(10, "query registry needs a key that starts with HKLM, HKCU, HKCR, HKU or HKCC, not %q", raw)
	}
	sub = strings.Trim(sub, `\`)
	return r.key, sub, strings.TrimSuffix(r.name+`\`+sub, `\`), nil
}

func queryRegistry(ctx context.Context, args []string) (map[string]any, []string, error) {
	set, err := parseQueryArgs("registry", args, []string{"--value", "--limit"}, []string{"--reveal", "--recurse"}, 1)
	if err != nil {
		return nil, nil, err
	}
	if len(set.rest) == 0 {
		return nil, nil, exitClassf(10, `query registry needs a key, for example HKCU\Environment`)
	}
	limit, err := set.limit("registry", queryRegistryDefaultLimit, queryRegistryMaxLimit)
	if err != nil {
		return nil, nil, err
	}
	recurse := set.flags["--recurse"]
	if _, one := set.values["--value"]; one && recurse {
		return nil, nil, exitClassf(10, "query registry: --recurse reads a tree and --value reads one value; give one of them")
	}
	root, sub, full, err := parseRegistryPath(set.rest[0])
	if err != nil {
		return nil, nil, err
	}
	data := map[string]any{"key": full, "status": "found"}
	refuse := func(what string, err error) (map[string]any, []string, error) {
		switch {
		case errors.Is(err, os.ErrNotExist):
			data["status"] = "not-found"
			runNext(outcomeNext{Hint: queryMissingHints["query registry"]})
			return data, nil, exitClassf(11, "%s was not found", what)
		case errors.Is(err, windows.ERROR_ACCESS_DENIED):
			data["status"] = "access-denied"
			return data, nil, exitClassf(12, "%s cannot be read: Windows denied access; it may need administrator rights", what)
		}
		data["status"] = "unreadable"
		return data, nil, fmt.Errorf("read %s: %w", what, err)
	}
	k, err := registry.OpenKey(root, sub, registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return refuse("registry key "+full, err)
	}
	defer k.Close()

	reveal := set.flags["--reveal"]
	if name, one := set.values["--value"]; one {
		if strings.EqualFold(name, queryRegistryDefaultName) {
			name = ""
		}
		v, err := readRegistryValue(k, name, full, reveal)
		if err != nil {
			return refuse(fmt.Sprintf("registry value %q of %s", set.values["--value"], full), err)
		}
		data["values"] = []queryRegistryValue{v}
		runNumber("values", 1)
		return data, []string{full, queryRegistryLine(v)}, nil
	}

	keys, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return refuse("registry key "+full, err)
	}
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return refuse("registry key "+full, err)
	}
	for _, list := range [][]string{keys, names} {
		sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i]) < strings.ToLower(list[j]) })
	}
	runNumber("subkeys", len(keys))
	runNumber("values", len(names))
	all := keys // the walk below starts from every subkey, the answer lists at most limit
	truncated := len(keys) > limit || len(names) > limit
	keys = append([]string{}, keys[:min(len(keys), limit)]...) // never null in the answer
	names = names[:min(len(names), limit)]

	lines := []string{full}
	values := make([]queryRegistryValue, 0, len(names))
	var causes causeKeeper
	for _, n := range names {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		v, err := readRegistryValue(k, n, full, reveal)
		if errors.Is(err, os.ErrNotExist) {
			continue // deleted since the names were listed
		}
		if err != nil {
			causes.keep(err)
			v.Error = err.Error()
		}
		values = append(values, v)
		lines = append(lines, queryRegistryLine(v))
	}
	if recurse {
		tree, treeLines, cut, err := queryRegistryTree(ctx, k, full, all, limit, limit-len(values), reveal, &causes)
		if err != nil {
			return nil, nil, err
		}
		data["tree"] = tree
		lines = append(lines, treeLines...)
		truncated = truncated || cut
		if truncated {
			lines = append(lines, fmt.Sprintf("The tree is cut at %d keys and %d values; raise --limit to see more", limit, limit))
		}
	} else {
		for _, s := range keys {
			lines = append(lines, "  [key]  "+s)
		}
		if truncated {
			lines = append(lines, fmt.Sprintf("Only the first %d subkeys and %d values are shown; raise --limit to see more", len(keys), len(names)))
		}
	}
	data["subkeys"], data["values"], data["truncated"] = keys, values, truncated
	data["incomplete"] = causes.get() != nil
	if causes.get() != nil {
		return data, lines, causes.classify(errors.New("one or more registry keys or values could not be read"))
	}
	return data, lines, nil
}

// queryRegistryTree walks the keys below k, parents before children, in name
// order. It lists at most keyLimit keys and valueLimit values over the whole
// walk; cut says something was left out. A key that cannot be read is listed
// with its error and the walk goes on.
func queryRegistryTree(ctx context.Context, k registry.Key, full string, subkeys []string, keyLimit, valueLimit int,
	reveal bool, causes *causeKeeper) (tree []queryRegistryKey, lines []string, cut bool, err error) {
	tree = []queryRegistryKey{} // never null in the answer
	var pending []string        // paths below k, the next one last
	push := func(parent string, names []string) {
		for i := len(names) - 1; i >= 0; i-- {
			pending = append(pending, parent+names[i])
		}
	}
	push("", subkeys)
	for len(pending) > 0 {
		if ctx.Err() != nil {
			return nil, nil, false, ctx.Err()
		}
		if len(tree) == keyLimit {
			return tree, lines, true, nil
		}
		rel := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		child, err := registry.OpenKey(k, rel, registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS)
		if errors.Is(err, os.ErrNotExist) {
			continue // deleted since the names were listed
		}
		var keys, names []string
		if err == nil {
			if keys, err = child.ReadSubKeyNames(-1); err == nil {
				names, err = child.ReadValueNames(-1)
			}
		}
		entry := queryRegistryKey{Key: full + `\` + rel, Values: []queryRegistryValue{}}
		lines = append(lines, entry.Key)
		if err != nil {
			causes.keep(err)
			entry.Error = err.Error()
			lines = append(lines, "  "+entry.Error)
		}
		for _, list := range [][]string{keys, names} {
			sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i]) < strings.ToLower(list[j]) })
		}
		if len(names) > valueLimit {
			names, cut = names[:valueLimit], true
		}
		for _, n := range names {
			v, err := readRegistryValue(child, n, entry.Key, reveal)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				causes.keep(err)
				v.Error = err.Error()
			}
			valueLimit--
			entry.Values = append(entry.Values, v)
			lines = append(lines, queryRegistryLine(v))
		}
		if child != 0 {
			_ = child.Close()
		}
		tree = append(tree, entry)
		push(rel+`\`, keys)
	}
	return tree, lines, cut, nil
}

func queryRegistryLine(v queryRegistryValue) string {
	if v.Error != "" {
		return fmt.Sprintf("  %s  %s", v.Name, v.Error)
	}
	shown := v.Value
	if list, ok := shown.([]string); ok {
		shown = strings.Join(list, " | ")
	}
	line := fmt.Sprintf("  %s  %s  %v", v.Name, v.Type, shown)
	if v.Truncated {
		line += fmt.Sprintf(" .. (%d bytes)", v.SizeBytes)
	}
	return line
}

func readRegistryValue(k registry.Key, name, fullKey string, reveal bool) (queryRegistryValue, error) {
	out := queryRegistryValue{Name: name}
	secretName := name
	if name == "" { // the unnamed value speaks for its key
		out.Name = queryRegistryDefaultName
		secretName = fullKey[strings.LastIndexByte(fullKey, '\\')+1:]
	}
	buf := make([]byte, 1024)
	n, typ, err := k.GetValue(name, buf)
	for errors.Is(err, registry.ErrShortBuffer) {
		buf = make([]byte, max(n, 2*len(buf)))
		n, typ, err = k.GetValue(name, buf)
	}
	if err != nil {
		return out, err
	}
	out.SizeBytes = n
	out.Truncated = n > queryRegistryMaxBytes
	buf = buf[:min(n, queryRegistryMaxBytes)]
	out.Type = fmt.Sprintf("REG_0x%X", typ)
	if int(typ) < len(registryTypeNames) {
		out.Type = registryTypeNames[typ]
	}
	mask := func(s string) string {
		shown, hidden := queryMaskText(secretName, s, reveal)
		out.Masked = out.Masked || hidden
		return shown
	}
	switch {
	case typ == registry.DWORD && len(buf) == 4:
		out.Value = binary.LittleEndian.Uint32(buf)
	case typ == registry.DWORD_BIG_ENDIAN && len(buf) == 4:
		out.Value = binary.BigEndian.Uint32(buf)
	case typ == registry.QWORD && len(buf) == 8:
		out.Value = binary.LittleEndian.Uint64(buf)
	case typ == registry.SZ || typ == registry.EXPAND_SZ || typ == registry.LINK:
		text, _, _ := strings.Cut(registryText(buf), "\x00")
		out.Value = mask(text)
	case typ == registry.MULTI_SZ:
		list := []string{}
		for _, s := range strings.Split(registryText(buf), "\x00") {
			if s != "" {
				list = append(list, mask(s))
			}
		}
		out.Value = list
	default:
		// Bytes are hidden by the name only: hex digits have no shape to judge.
		out.Value = hex.EncodeToString(buf)
		if !reveal && len(buf) > 0 && querySecretName(secretName) {
			out.Value, out.Masked = queryMasked, true
		}
	}
	return out, nil
}

func registryText(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}
