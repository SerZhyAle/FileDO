//go:build windows

package main

import (
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"filedo/servwire"
)

// `read-text`, `info` and `hash` of small local files, answered inside a
// resident process (`filedo mcp`, `filedo engine serve`) without a child
// (FILEDO-1604, FILEDO-1636).
//
// Only a complete success is built here, from the functions of the commands that
// hold no run state. Everything else - a refusal, a file that is missing, locked
// or cannot be decoded, a large file, a place where a read can hang, a panic -
// goes to a child, so an error is always the command's own and a stuck read can
// be killed.

const (
	sessionMaxFile  int64 = 1 << 20 // bytes read of one file
	sessionMaxTotal int64 = 4 << 20 // bytes read by one call

	// Attributes of a file whose content is not on this computer.
	sessionRemoteContent = windows.FILE_ATTRIBUTE_OFFLINE | windows.FILE_ATTRIBUTE_RECALL_ON_OPEN |
		windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS
)

// sessionCall answers the words of one command as a child started in workDir
// does. answered false: a child has to answer. wasStopped: cancelled() turned
// true and there is no answer.
type sessionCall func(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool)

// leaveToChild, deferred, turns a panic into "a child has to answer".
func leaveToChild(ans *machineAnswer, answered, wasStopped *bool) {
	if recover() != nil {
		*ans, *answered, *wasStopped = machineAnswer{}, false, false
	}
}

// sessionDone is the envelope of a command that ended Done with exit code 0.
func sessionDone(command string, startedAt time.Time, numbers, data map[string]interface{}) machineAnswer {
	now := time.Now()
	return newMachineAnswer(command, VerdictDone, 0, "", "", "", numbers, nil, 0, data, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
	})
}

// sessionLocalFile is the facts of a regular file with its content on a fixed
// drive and no link on the way to it; false for every other path.
func sessionLocalFile(path string) (os.FileInfo, bool) {
	if !plainLocalFolder(filepath.Dir(path)) {
		return nil, false
	}
	info, err := os.Lstat(path) // a link is not followed: it may lead to a share
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && d.FileAttributes&sessionRemoteContent != 0 {
		return nil, false
	}
	return info, true
}

type sessionReadTarget struct {
	norm  string
	info  os.FileInfo
	parts []*readTextOpts
}

// sessionReadPlan checks every file before the first one is read.
func sessionReadPlan(o *readTextOpts, workDir string) ([]sessionReadTarget, bool) {
	if len(o.dirs.roots) > 0 {
		return nil, false // the walk is the child's work
	}
	if o.rangesStdin {
		return nil, false // this process's standard input carries the session, not requests
	}
	plan := make([]sessionReadTarget, 0, len(o.targets))
	var total int64
	for _, target := range o.targets {
		norm, ok := sessionPath(target.path, workDir)
		if !ok {
			return nil, false
		}
		info, ok := sessionLocalFile(norm)
		if !ok {
			return nil, false
		}
		cost := info.Size()
		if o.window {
			left := cost - o.offset
			if o.offset < 0 {
				left = min(cost, -o.offset)
			}
			cost = max(left, 0)
			if o.length > 0 {
				cost = min(cost, o.length)
			}
		}
		total += cost
		if cost > sessionMaxFile || total > sessionMaxTotal {
			return nil, false
		}
		plan = append(plan, sessionReadTarget{norm: norm, info: info, parts: o.parts(target)})
	}
	return plan, true
}

// speedProofDelay does nothing; the build tag `speedproof` makes it slow, so that the
// speed gate can be shown to fail (speedproof.go).
var speedProofDelay = func() {}

// sessionReadText answers `read-text <args>`.
func sessionReadText(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	return sessionReadTextWithSession(args, workDir, cancelled, fileActivitySession{})
}

// sessionReadTextWithSession answers `read-text <args>` using sess for
// cross-session file activity reporting and querying.
func sessionReadTextWithSession(args []string, workDir string, cancelled func() bool, sess fileActivitySession) (ans machineAnswer, answered, wasStopped bool) {
	defer leaveToChild(&ans, &answered, &wasStopped)
	startedAt := time.Now()
	speedProofDelay()
	o, err := parseReadTextArgs(args)
	if err != nil {
		return machineAnswer{}, false, false
	}
	plan, ok := sessionReadPlan(o, workDir)
	if !ok {
		return machineAnswer{}, false, false
	}

	total := o.partCount()
	parts := make([]map[string]interface{}, 0, total)
	left := readTextMaxBytes(o)
	outputBytes := 0
	var numbers, data map[string]interface{}
	var singlePath, singleVersion string
	var activityEvents []servwire.FileActivityEvent
	var activityQueries []string
	activitySeen := make(map[string]int)
	noteActivity := func(path, version string) {
		norm, ok := fileActivityLocalPath(path)
		if !ok {
			return
		}
		key := strings.ToLower(norm)
		if idx, seen := activitySeen[key]; seen {
			if activityEvents[idx].Version == "" && version != "" {
				activityEvents[idx].Version = version
			}
			return
		}
		activitySeen[key] = len(activityEvents)
		activityEvents = append(activityEvents, servwire.FileActivityEvent{
			Path:    norm,
			Action:  servwire.FileActivityActionRead,
			Version: version,
		})
		activityQueries = append(activityQueries, norm)
	}
	for _, t := range plan {
		if cancelled() {
			return machineAnswer{}, true, true
		}
		f, err := sessionLoadText(t)
		if err != nil {
			return machineAnswer{}, false, false
		}
		for _, part := range t.parts {
			p, err := selectReadTextPart(f, part, left)
			if err != nil {
				return machineAnswer{}, false, false
			}
			outputBytes += p.size
			if total == 1 {
				data = readTextPartData(f, p)
				singlePath, singleVersion = f.path, f.version
				numbers = map[string]interface{}{
					"sizeBytes": f.size, "totalLines": f.lineCount, "selectedLines": p.selected,
					"startLine": p.startLine, "endLine": p.endLine, "outputBytes": p.size,
					"crlfCount": f.crlf, "lfCount": f.lf, "crCount": f.cr,
				}
				if p.filtering {
					numbers["filteredLines"] = p.filtered
				}
				if p.cut > 0 {
					numbers["linesTruncated"] = p.cut
				}
				continue
			}
			left -= int64(p.size)
			noteActivity(f.path, f.version)
			parts = append(parts, readTextPartData(f, p))
		}
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}
	if total == 1 {
		if peers := recordFileActivityReadAndQueryWithSession(sess, singlePath, singleVersion); len(peers) > 0 {
			data["otherSessions"] = peers
			if hint := formatOtherSessionHint(peers, singleVersion); hint != "" {
				data["otherSessionHint"] = hint
			}
		}
	} else {
		if byPath := reportAndQueryFileActivityWithSession(sess, activityEvents, activityQueries); len(byPath) > 0 {
			for _, entry := range parts {
				path, _ := entry["path"].(string)
				peers := lookupFileActivityPeers(byPath, path)
				if len(peers) == 0 {
					continue
				}
				entry["otherSessions"] = peers
				ver, _ := entry["version"].(string)
				if hint := formatOtherSessionHint(peers, ver); hint != "" {
					entry["otherSessionHint"] = hint
				}
			}
		}
		numbers = map[string]interface{}{"parts": total, "partsRead": total, "partsFailed": 0, "outputBytes": outputBytes}
		if o.ifExists {
			numbers["partsMissing"] = 0 // a missing file is answered by a child
		}
		data = map[string]interface{}{"parts": parts}
	}
	return sessionDone("read-text", startedAt, numbers, data), true, false
}

// sessionLoadText opens the file once, without the wait and the search for the
// holder that the command makes for a locked file.
func sessionLoadText(t sessionReadTarget) (*readTextFile, error) {
	o := t.parts[0]
	if !o.window {
		return loadReadTextWhole(o, t.norm, t.info, !o.sliced())
	}
	in, err := inspectOpen(t.norm)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	return readTextWindowOf(o, t.norm, in)
}

// sessionInfo answers `info <file>` and `<file> info`, with --hash=<algorithm>
// and --text, for one absolute path. A folder is counted whole and a program has
// its signature checked, so both are left to a child.
func sessionInfo(args []string, _ string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	defer leaveToChild(&ans, &answered, &wasStopped)
	startedAt := time.Now()
	path, algo, text, ok := parseSessionInfoArgs(args)
	if !ok {
		return machineAnswer{}, false, false
	}
	facts, ok := sessionLocalFile(path)
	if !ok || (algo != "" || text) && facts.Size() > sessionMaxFile || sessionIsProgram(path) {
		return machineAnswer{}, false, false
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}
	fi, err := getFileInfo(path, true)
	if err != nil {
		return machineAnswer{}, false, false
	}
	if algo != "" {
		sum, size, err := sessionFileHash(path, algo, cancelled)
		if errors.Is(err, errRunStopped) {
			return machineAnswer{}, true, true
		}
		if err != nil {
			return machineAnswer{}, false, false
		}
		fi.Checksum = &FileChecksumInfo{Algorithm: algo, Value: sum, SizeBytes: size}
	}
	if text {
		if err := enrichFileInfo(&fi, "", true); err != nil {
			return machineAnswer{}, false, false
		}
	}
	return sessionDone("info", startedAt, map[string]interface{}{"sizeBytes": fi.Size}, fileInfoData(fi)), true, false
}

func parseSessionInfoArgs(args []string) (path, algo string, text, ok bool) {
	if len(args) < 2 {
		return "", "", false, false
	}
	switch {
	case strings.EqualFold(args[0], "info"):
		path = args[1]
	case strings.EqualFold(args[1], "info"):
		path = args[0]
	}
	// The answer repeats the path as it was typed, so only a whole path means the
	// same here and in a child.
	if len(path) < 4 || !isASCIILetter(path[:1]) || path[1] != ':' || path[2] != '\\' || isFddPath(path) {
		return "", "", false, false
	}
	for _, arg := range args[2:] {
		key, value, hasValue := splitFlagToken(arg)
		switch {
		case isNoHistToken(arg):
		case key == "--text" && !hasValue:
			text = true
		case key == "--hash" && hasValue:
			a, err := normalizeHashAlgo(value)
			if err != nil {
				return "", "", false, false
			}
			algo = a
		default:
			return "", "", false, false
		}
	}
	return path, algo, text, true
}

// sessionIsProgram says whether info would check the file as a program or an
// installer; a file that cannot be read counts as one.
func sessionIsProgram(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".exe", ".dll", ".sys", ".msi":
		return true
	}
	f, err := inspectOpen(path)
	if err != nil {
		return true
	}
	defer f.Close()
	head := make([]byte, 2)
	if _, err := io.ReadFull(f, head); err != nil {
		return !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF)
	}
	return string(head) == "MZ" || string(head) == "\xD0\xCF"
}

// sessionHash answers `hash <file>`. A comparison and a checksum list are left to
// a child.
func sessionHash(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	defer leaveToChild(&ans, &answered, &wasStopped)
	startedAt := time.Now()
	o, err := parseHashArgs(args)
	if err != nil || o.expect != "" || o.writePath != "" || o.checkPath != "" || !o.excludes.empty() {
		return machineAnswer{}, false, false
	}
	path, ok := sessionPath(o.target, workDir)
	if !ok {
		return machineAnswer{}, false, false
	}
	info, ok := sessionLocalFile(path)
	if !ok || info.Size() > sessionMaxFile {
		return machineAnswer{}, false, false
	}
	sum, size, err := sessionFileHash(path, o.algo, cancelled)
	if errors.Is(err, errRunStopped) {
		return machineAnswer{}, true, true
	}
	if err != nil {
		return machineAnswer{}, false, false
	}
	return sessionDone("hash", startedAt,
		map[string]interface{}{"hashedFiles": 1, "hashedBytes": size, "unreadableEntries": 0},
		map[string]interface{}{
			"target": path, "algorithm": o.algo, "incomplete": false,
			"files":      []hashFileEntry{{Path: filepath.Base(path), Hash: sum, SizeBytes: size}},
			"unreadable": []unreadableEntry{},
			"hash":       sum, "sizeBytes": size,
		}), true, false
}

var errSessionFileTooLarge = errors.New("the file is too large for the resident process")

// sessionFileHash reads the file once; one that grew above the limit is an error.
func sessionFileHash(path, algo string, cancelled func() bool) (string, int64, error) {
	h, err := newHasher(algo)
	if err != nil {
		return "", 0, err
	}
	f, err := inspectOpen(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	buf := make([]byte, 64<<10)
	var size int64
	for {
		if cancelled() {
			return "", 0, errRunStopped
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if size += int64(n); size > sessionMaxFile {
			return "", 0, errSessionFileTooLarge
		}
		if errors.Is(err, io.EOF) {
			return formatHashHex(algo, hex.EncodeToString(h.Sum(nil))), size, nil
		}
		if err != nil {
			return "", 0, err
		}
	}
}
