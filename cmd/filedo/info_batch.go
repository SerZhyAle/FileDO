//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

// Facts of several items in one call (FILEDO-1610):
//
//	filedo info (<path>.. | --items-from <file|->) [--hash[=<algo>]] [--text] [--only <fields>] [--allow-missing] [--json]
//
// The answer is `data.items`, one row per item in the order asked. A lone path
// with none of the new options stays the single-item form of `<path> info`.

// infoFields are the answer keys --only takes.
var infoFields = []string{
	"type", "path", "sizeBytes", "extension", "isExecutable", "isHidden", "isReadOnly", "isSystem",
	"isArchive", "isCompressed", "isEncrypted", "mimeType", "modTime", "creationTime", "isLink",
	"linkKind", "linkTarget", "checksum", "text", "image", "binary", "version", "signature",
	"downloadMark", "access", "fileCount", "folderCount", "fullScan", "accessErrors", "canRead",
	"canWrite", "volumeName", "fileSystem", "substTarget", "totalBytes", "freeBytes",
	"availableBytes", "usagePercent", "serialNumber", "readOnlyVolume", "health", "diskModel",
	"diskSerialNumber", "diskInterface",
}

// infoFolderScanFields are the folder facts that need the folder read.
var infoFolderScanFields = []string{
	"sizeBytes", "fileCount", "folderCount", "fullScan", "accessErrors", "canRead", "canWrite",
	"volumeName", "fileSystem", "substTarget", "totalBytes", "freeBytes", "availableBytes", "usagePercent",
}

type infoBatchOpts struct {
	paths        []string
	listFile     string
	only         map[string]bool // nil: every fact
	allowMissing bool
	hashAlgo     string
	includeText  bool
}

func (o *infoBatchOpts) wants(key string) bool { return o.only == nil || o.only[key] }

// infoBatchLine returns the word-first form of an `info` line that needs the
// rows answer (a list file, --only, --allow-missing, or more than one path),
// or nil when the line is something else. `<path> info --only ..` is taken too.
func infoBatchLine(args []string) []string {
	if len(args) >= 3 && strings.EqualFold(args[1], "info") && verbOf(args[0]) == "" && !strings.EqualFold(args[0], "info") {
		for _, a := range args[2:] {
			if key, _, _ := splitFlagToken(a); key == "--only" || key == "--allow-missing" {
				return append([]string{"info", args[0]}, args[2:]...)
			}
		}
		return nil
	}
	if len(args) >= 2 && strings.EqualFold(args[0], "info") && isInfoWordFirstBatch(args) {
		return args
	}
	return nil
}

func isInfoWordFirstBatch(args []string) bool {
	// A file or a folder called info stays the target it always was.
	if _, err := os.Lstat(args[0]); err == nil {
		if (isOperationWord(args[1]) && !isInfoOptionToken(args[1]) && !isInfoModifierWord(args[1]) && !isNoHistToken(args[1])) ||
			isFdsecOp(args[1]) || targetReadVerbs[verbOf(args[1])] || vdClaims(args) {
			return false
		}
	}
	paths := 0
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			paths += len(args) - i - 1
			break
		}
		if isNoHistToken(a) || isInfoModifierWord(a) {
			continue
		}
		if !strings.HasPrefix(a, "-") {
			paths++
			continue
		}
		switch key, _, hasEq := splitFlagToken(a); key {
		case "--only", "--allow-missing", itemsFromFlag:
			return true
		case "--also", "-also":
			if !hasEq {
				i++
			}
		case "--hash", "-hash", "--checksum", "-checksum":
			if !hasEq && i+1 < len(args) {
				if _, err := normalizeHashAlgo(args[i+1]); err == nil {
					i++
				}
			}
		}
	}
	return paths > 1
}

func parseInfoBatchArgs(args []string) (*infoBatchOpts, error) {
	o := &infoBatchOpts{}
	listed := false
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if endOpts || !strings.HasPrefix(tok, "-") {
			// `short` changes the console card only, and rows have one form.
			if !endOpts && (isNoHistToken(tok) || strings.EqualFold(tok, "short") || strings.EqualFold(tok, "s") || strings.EqualFold(tok, "json")) {
				continue
			}
			if !endOpts && strings.EqualFold(tok, "health") {
				return o, exitClassf(10, "health takes one drive: filedo <drive> health")
			}
			o.paths = append(o.paths, tok)
			continue
		}
		key, inline, hasEq := splitFlagToken(tok)
		switch key {
		case "--only":
			v, err := consumeFlagValue(args, &i, key, inline, hasEq)
			if err != nil {
				return o, err
			}
			if err := o.addOnly(v); err != nil {
				return o, err
			}
		case "--allow-missing", "-allow-missing":
			if hasEq {
				return o, exitClassf(10, "%s does not take a value", key)
			}
			o.allowMissing = true
		case itemsFromFlag:
			v, err := consumeFlagValue(args, &i, key, inline, hasEq)
			if err != nil {
				return o, err
			}
			if listed {
				return o, exitClassf(10, "%s is given twice; put every item into one list file", itemsFromFlag)
			}
			listed, o.listFile = true, v
		case "--hash", "-hash", "--checksum", "-checksum":
			o.hashAlgo = "sha256"
			if hasEq {
				a, err := normalizeHashAlgo(inline)
				if err != nil {
					return o, err
				}
				o.hashAlgo = a
			} else if i+1 < len(args) {
				if a, err := normalizeHashAlgo(args[i+1]); err == nil {
					o.hashAlgo = a
					i++
				}
			}
		case "--text", "-text", "--text-info", "-text-info":
			if hasEq {
				return o, exitClassf(10, "%s does not take a value", key)
			}
			o.includeText = true
		default:
			return o, exitClassf(10, "unknown option %q for info of several items", tok)
		}
	}
	if o.only != nil {
		if o.only["checksum"] && o.hashAlgo == "" {
			return o, exitClassf(10, "--only checksum needs --hash")
		}
		if o.only["text"] && !o.includeText {
			return o, exitClassf(10, "--only text needs --text")
		}
		// An option that asks for a fact keeps it in the answer.
		if o.hashAlgo != "" {
			o.only["checksum"] = true
		}
		if o.includeText {
			o.only["text"] = true
		}
	}
	if listed {
		if len(o.paths) != 0 {
			return o, exitClassf(10, "info takes either paths or %s, not both", itemsFromFlag)
		}
		items, err := readItemsFile(o.listFile)
		if err != nil {
			return o, err
		}
		o.paths = items
	}
	if len(o.paths) == 0 {
		return o, exitClassf(10, "info requires a path: filedo info (<path>.. | %s <file|->) [--only <fields>] [--allow-missing]", itemsFromFlag)
	}
	return o, nil
}

func (o *infoBatchOpts) addOnly(value string) error {
	for _, name := range strings.Split(value, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if strings.EqualFold(name, "size") {
			name = "sizeBytes"
		}
		at := slices.IndexFunc(infoFields, func(f string) bool { return strings.EqualFold(f, name) })
		if at < 0 {
			return exitClassf(10, "--only does not know the field %q; fields: size, %s", name, strings.Join(infoFields, ", "))
		}
		if o.only == nil {
			o.only = map[string]bool{}
		}
		o.only[infoFields[at]] = true
	}
	if o.only == nil {
		return exitClassf(10, "--only needs a list of fields, such as --only size,modTime")
	}
	return nil
}

// runInfoBatch answers line, the word-first form of the typed args.
func runInfoBatch(line, args []string, hl *HistoryLogger) error {
	o, err := parseInfoBatchArgs(line[1:])
	label := o.listFile
	if label == "" {
		label = summarizeTargetList(o.paths)
	}
	hl.SetCommand("info", label, "info")
	beginRun(runActs, "info", label, args)
	if err != nil {
		return err
	}
	if err := refusePlanOutUnsupported("info"); err != nil {
		return err
	}
	restoreModes, err := applyPendingRunModes("info")
	if err != nil {
		return err
	}
	defer restoreModes()

	rows := make([]map[string]interface{}, 0, len(o.paths))
	var read, missing, failed int
	var firstErr error
	record := func() {
		runNumber("items", len(o.paths))
		runNumber("itemsRead", read)
		runNumber("itemsMissing", missing)
		runNumber("itemsFailed", failed)
		runData("items", rows)
	}
	for _, path := range o.paths {
		if inspectStopped() {
			record()
			return errRunStopped
		}
		row, err := infoBatchRow(path, o)
		switch {
		case errors.Is(err, errRunStopped):
			record()
			return errRunStopped
		case errors.Is(err, fs.ErrNotExist):
			missing++
			row = map[string]interface{}{"path": path, "exists": false, "status": "missing"}
			if !o.allowMissing && firstErr == nil {
				firstErr = exitClassf(11, "%q does not exist", path)
			}
		case err != nil:
			failed++
			row = map[string]interface{}{"path": path, "status": "failed", "error": formatCLIError(err), "exitCode": failureExitCode(err)}
			if firstErr == nil {
				firstErr = err
			}
		default:
			read++
		}
		rows = append(rows, row)
		printInfoBatchRow(row)
	}
	record()
	if firstErr == nil {
		return nil
	}
	notRead := failed
	if !o.allowMissing {
		notRead += missing
	}
	return &jsonRefusalError{
		code: failureExitCode(firstErr),
		err:  fmt.Errorf("info: %d of %d items were not read; first: %w", notRead, len(o.paths), firstErr),
	}
}

// infoBatchRow is one item's row. An item that is not there answers with an
// error that is fs.ErrNotExist.
func infoBatchRow(path string, o *infoBatchOpts) (map[string]interface{}, error) {
	stat, statErr := os.Stat(path)
	if errors.Is(statErr, fs.ErrNotExist) {
		return nil, statErr
	}
	isDrive := driveRootSpelling.MatchString(path)
	isShare := strings.HasPrefix(path, `\\`) && !strings.HasPrefix(path, `\\?\`) && !strings.HasPrefix(path, `\\.\`)
	if !isDrive && isRawDevicePath(path) {
		return nil, refuseRawDevicePath(path)
	}
	// A drive that is there may refuse to open (locked, no medium).
	if statErr != nil && !isDrive {
		return nil, preRunError(fmt.Errorf("%q is not accessible: %w", path, statErr))
	}
	isFile := !isDrive && !stat.IsDir()
	if !isFile && (o.hashAlgo != "" || o.includeText) {
		return nil, exitClassf(10, "--hash and --text are only supported for file info")
	}

	var data map[string]interface{}
	switch {
	case isDrive:
		info, err := getDeviceInfoReadOnly(path)
		if err != nil {
			return nil, err
		}
		data = deviceInfoData(info.ToJSONDoc())
	case isFile:
		info, err := getFileInfoWanted(path, o.wants)
		if err != nil {
			return nil, err
		}
		if o.hashAlgo != "" || o.includeText {
			if err := enrichFileInfo(&info, o.hashAlgo, o.includeText); err != nil {
				return nil, err
			}
		}
		data = fileInfoData(info)
		if o.only != nil && o.only["version"] && info.Binary != nil && info.Binary.FileVersion != "" {
			data["version"] = info.Binary.FileVersion
		}
	case o.only != nil && !slices.ContainsFunc(infoFolderScanFields, o.wants):
		// Type, times and the link need no count of the folder.
		data = map[string]interface{}{"type": "folder"}
		data["modTime"] = stat.ModTime().Format(time.RFC3339Nano)
		if created := getCreationTime(stat); !created.IsZero() {
			data["creationTime"] = created.Format(time.RFC3339Nano)
		}
		if isLink, kind, target := inspectPathLink(path); isLink {
			data["isLink"], data["linkKind"] = true, kind
			if target != "" {
				data["linkTarget"] = target
			}
		}
	case isShare:
		info, err := getNetworkInfo(path, false)
		if err != nil {
			return nil, err
		}
		data = map[string]interface{}{
			"type": "network", "sizeBytes": info.Size, "fileCount": info.FileCount, "folderCount": info.FolderCount,
			"fullScan": info.FullScan, "accessErrors": info.AccessErrors, "canRead": info.CanRead, "canWrite": info.CanWrite,
		}
	default:
		info, err := getFolderInfo(path, false)
		if err != nil {
			return nil, err
		}
		data = folderInfoData(info)
	}

	row := map[string]interface{}{"path": path, "exists": true, "status": "ok"}
	for key, value := range data {
		if key != "path" && o.wants(key) {
			row[key] = value
		}
	}
	return row, nil
}

func printInfoBatchRow(row map[string]interface{}) {
	if jsonOutputMode {
		return
	}
	fmt.Println(row["path"])
	keys := make([]string, 0, len(row))
	for key := range row {
		if key != "path" && key != "exists" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		text := fmt.Sprint(row[key])
		if raw, err := json.Marshal(row[key]); err == nil {
			text = strings.Trim(string(raw), `"`)
		}
		fmt.Printf("  %s: %s\n", key, text)
	}
}
