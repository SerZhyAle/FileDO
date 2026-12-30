//go:build windows

package main

import (
	"fmt"
	"slices"
	"strings"
)

// Grouped functions of `filedo mcp` (FILEDO-1924): the rest of the command line is offered through a few tools, each
// taking {action, args}, so the list an agent pays for in every session grows by a few kilobytes and not by one
// function per command. The action `help` answers the arguments of one action from the command database.
//
// A grouped action only spells a command line; the command runs as a child, so validation, protected targets, owner
// switches, secret masking and confirmations are the command's own. None offers `permanent`, `no-undo`, a password
// or key token, `reveal`, a remote host or a background run, and none is a step of run_chain.

// Argument kinds the command database does not have; empty takes the database's kind.
const (
	mcpKindPath     = "path"     // made absolute; a drive or a device is refused
	mcpKindAnyPath  = "anypath"  // made absolute; a drive root is a valid value
	mcpKindWord     = "word"     // a word that cannot be read as an option or a keyword
	mcpKindHostPort = "hostport" // host:port, or a port of this computer
	mcpKindDrive    = "drive"    // a drive letter
	mcpKindRaw      = "raw"      // any text, for the words after `--`
)

type mcpGroupArg struct {
	name     string // the argument; also the id in the command database unless id is set
	id       string
	kind     string // empty: the database's kind
	values   []string
	pos      bool // a positional word, in the order of the table
	tail     bool // stands after `--`, after every option
	many     bool
	required bool
	spaced   bool   // the option and its value are two words
	text     string // empty: the database's tooltip
}

type mcpGroupAction struct {
	name     string
	command  string        // id in the command database
	verb     string        // words of the command line when they are not the parts of the id
	args     []mcpGroupArg // positional words and the arguments that need more than the database says
	flags    string        // ids of the command's parameters and shared options offered as they are
	readOnly bool          // runs with nohist
	example  string        // arguments of one call, as JSON
}

type mcpGroupDef struct {
	name, title, description string
	actions                  []mcpGroupAction
}

const (
	mcpGroupArgsText   = `Arguments of the action; action help lists them.`
	mcpGroupHelpWord   = "help"
	mcpGroupRunCommand = "group" // the command of the function a grouped call runs through: no in-process answer
)

var (
	mcpArgFile  = mcpGroupArg{name: "file", pos: true, required: true, kind: mcpKindPath, text: "The file."}
	mcpArgPaths = mcpGroupArg{name: "paths", pos: true, required: true, many: true, kind: mcpKindPath, text: "Files or folders."}
)

var mcpGroupDefs = []mcpGroupDef{
	{name: "os_query", title: "System facts",
		description: "Read-only facts about this computer: hardware, network ports, drives, certificates, environment, apps, registry, services, tasks, event log, git history of a file.",
		actions: []mcpGroupAction{
			{name: "system", command: "query.system", readOnly: true, example: `{}`},
			{name: "cpu", command: "query.cpu", readOnly: true, example: `{}`},
			{name: "firmware", command: "query.firmware", readOnly: true, example: `{}`},
			{name: "memory", command: "query.memory", flags: "limit group", readOnly: true, example: `{"limit":10,"group":"name"}`},
			{name: "ports", command: "query.ports", flags: "listen protocol port pid name address free range host", readOnly: true, example: `{"listen":true,"protocol":"tcp"}`},
			{name: "adapters", command: "query.adapters", flags: "all match", readOnly: true, example: `{"all":true}`},
			{name: "neighbors", command: "query.neighbors", args: []mcpGroupArg{{name: "ip", pos: true, many: true, kind: mcpKindWord}}, readOnly: true, example: `{}`},
			{name: "dns", command: "query.dns", args: []mcpGroupArg{{name: "host", pos: true, required: true, kind: mcpKindWord}}, flags: "type timeout", readOnly: true, example: `{"host":"example.com","type":"a"}`},
			{name: "drives", command: "query.drives", readOnly: true, example: `{}`},
			{name: "devices", command: "query.devices", flags: "class match", readOnly: true, example: `{"class":"USB"}`},
			{name: "certificates", command: "query.certificates", flags: "store subject scope", readOnly: true, example: `{"store":"Root","scope":"machine"}`},
			{name: "env", command: "query.env", args: []mcpGroupArg{{name: "name", pos: true, kind: mcpKindWord}}, flags: "match scope", readOnly: true, example: `{"match":"PATH"}`},
			{name: "apps", command: "query.apps", flags: "match source all-entries", readOnly: true, example: `{"match":"git"}`},
			{name: "registry", command: "query.registry", args: []mcpGroupArg{{name: "key", pos: true, required: true, kind: mcpKindWord}}, flags: "value limit recurse", readOnly: true, example: `{"key":"HKLM\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion","value":"ProductName"}`},
			{name: "services", command: "query.services", flags: "match state", readOnly: true, example: `{"state":"running","match":"sql"}`},
			{name: "tasks", command: "query.tasks", flags: "match state", readOnly: true, example: `{"match":"backup"}`},
			{name: "events", command: "query.events", flags: "log source level id last from to limit", readOnly: true, example: `{"log":"System","level":"error","last":"24h","limit":20}`},
			{name: "git", command: "query.git", args: []mcpGroupArg{mcpArgFile}, flags: "limit", readOnly: true, example: `{"file":"C:\\work\\repo\\main.go","limit":5}`},
			{name: "vm", command: "query.vm", flags: "name", readOnly: true, example: `{}`},
			{name: "path", command: "query.path", args: []mcpGroupArg{{name: "program", pos: true, many: true, kind: mcpKindWord}}, readOnly: true, example: `{"program":["git"]}`},
		}},
	{name: "network", title: "Network checks",
		description: "Ping, TCP port probe, HTTP check and checksum-verified download.",
		actions: []mcpGroupAction{
			{name: "ping", command: "ping", args: []mcpGroupArg{{name: "host", pos: true, required: true, kind: mcpKindWord, text: "Host name or address."}}, flags: "count timeout", readOnly: true, example: `{"host":"example.com","count":3}`},
			{name: "probe_port", command: "probe-port", verb: "probe", args: []mcpGroupArg{{name: "targets", pos: true, required: true, many: true, kind: mcpKindHostPort, text: "host:port items; a bare port is this computer."}}, flags: "timeout concurrency", readOnly: true, example: `{"targets":["127.0.0.1:443"],"timeout":"2s"}`},
			{name: "http_check", command: "fetch.check", args: []mcpGroupArg{{name: "url", pos: true, required: true, kind: mcpKindWord}}, flags: "method fingerprint timeout max-redirects no-follow", readOnly: true, example: `{"url":"https://example.com","method":"HEAD"}`},
			{name: "download", command: "fetch.get", args: []mcpGroupArg{{name: "url", pos: true, required: true, kind: mcpKindWord}, {name: "dst", pos: true, required: true, kind: mcpKindPath}}, flags: "expect sha256 sha384 sha512 sha1 md5 crc32 algo header replace resume timeout max-redirects max-bytes", example: `{"url":"https://example.com/a.zip","dst":"C:\\work\\a.zip","sha256":"<64 hex digits>"}`},
		}},
	{name: "process_control", title: "Process control",
		description: "Stop processes (the protected ones are refused), watch their resource use, list the programs that hold a file.",
		actions: []mcpGroupAction{
			{name: "stop", command: "process.stop", flags: "pid name started path-under cmdline-contains tree force wait settle allow-missing dry-run", args: []mcpGroupArg{{name: "pid", required: true}, {name: "path-under", kind: mcpKindAnyPath}}, example: `{"pid":[1234],"name":["notepad.exe"],"dry-run":true}`},
			{name: "watch", command: "process.watch", flags: "pid name tree interval duration max-working-set max-private max-handles max-growth samples", args: []mcpGroupArg{{name: "duration", required: true}, {name: "samples", kind: mcpKindPath}}, example: `{"name":"notepad.exe","duration":"10s","interval":"1s"}`},
			{name: "holders", command: "holders", args: []mcpGroupArg{{name: "path", pos: true, required: true, kind: mcpKindPath, text: "File or folder."}}, flags: "max-files", readOnly: true, example: `{"path":"C:\\work\\a.db"}`},
		}},
	{name: "data", title: "Structured data",
		description: "Validate, read, query, append and patch JSON, JSONL, XML, INI and CSV files, keeping their formatting.",
		actions: []mcpGroupAction{
			{name: "validate", command: "data.validate", args: []mcpGroupArg{mcpArgFile}, flags: "format encoding delimiter no-header", readOnly: true, example: `{"file":"C:\\work\\a.json"}`},
			{name: "get", command: "data.get", args: []mcpGroupArg{mcpArgFile, {name: "path", pos: true, required: true, kind: mcpKindWord, text: "Value address, such as server.port or items[0].name."}}, flags: "format encoding delimiter no-header", readOnly: true, example: `{"file":"C:\\work\\a.json","path":"server.port"}`},
			{name: "query", command: "data.query", args: []mcpGroupArg{mcpArgFile}, flags: "path where columns sort limit all tail count format encoding delimiter no-header", readOnly: true, example: `{"file":"C:\\work\\a.jsonl","where":["level = error"],"limit":10}`},
			{name: "append", command: "data.append", args: []mcpGroupArg{mcpArgFile, {name: "record-file", kind: mcpKindPath}}, flags: "record record-file lines format encoding retry-locked", example: `{"file":"C:\\work\\log.jsonl","record":"{\"event\":\"done\"}"}`},
			{name: "patch", command: "data.patch", args: []mcpGroupArg{mcpArgFile}, flags: "set delete ops string create format encoding delimiter no-header dry-run retry-locked", example: `{"file":"C:\\work\\a.json","set":["server.port=8080"],"dry-run":true}`},
		}},
	{name: "file_tools", title: "File tools",
		description: "Folders, links, times, attributes, unblock, prune, eject, folder watch, log tail, lock files, split and combine.",
		actions: []mcpGroupAction{
			{name: "mkdir", command: "mkdir", args: []mcpGroupArg{mcpArgPaths}, flags: "dry-run", example: `{"paths":["C:\\work\\new\\folder"]}`},
			{name: "link", command: "link", args: []mcpGroupArg{{name: "link", pos: true, required: true, kind: mcpKindPath, text: "The new link."}, {name: "target", pos: true, required: true, kind: mcpKindAnyPath, text: "What the link points at."}}, flags: "symlink junction dry-run", example: `{"link":"C:\\work\\l","target":"C:\\work\\data","junction":true}`},
			{name: "touch", command: "touch", args: []mcpGroupArg{mcpArgPaths, {name: "date", spaced: true}, {name: "from", kind: mcpKindPath, spaced: true}}, flags: "date from modified created accessed all recurse create dry-run max-files", example: `{"paths":["C:\\work\\a.txt"],"date":"2026-01-31 12:00"}`},
			{name: "attrib", command: "attrib", args: []mcpGroupArg{mcpArgPaths, {name: "set", pos: true, required: true, many: true, kind: "enum", values: []string{"+r", "-r", "+h", "-h", "+s", "-s", "+a", "-a"}, text: "Attributes to add or remove."}}, flags: "recurse dry-run max-files", example: `{"paths":["C:\\work\\a.txt"],"set":["+r"]}`},
			{name: "unblock", command: "unblock", args: []mcpGroupArg{mcpArgPaths}, flags: "recurse dry-run max-files", example: `{"paths":["C:\\work\\a.exe"]}`},
			{name: "prune", command: "prune", args: []mcpGroupArg{{name: "folder", pos: true, required: true, kind: mcpKindPath, text: "Folder to prune."}}, flags: "older keep-newest max-files max-size sort units dated-only exclude pin depth apply yes dry-run", example: `{"folder":"C:\\work\\logs","older":"14d","keep-newest":3}`},
			{name: "eject", command: "eject", args: []mcpGroupArg{{name: "drive", pos: true, required: true, kind: mcpKindDrive, text: "Drive letter, such as E:."}}, flags: "retry-locked dry-run", example: `{"drive":"E:","dry-run":true}`},
			{name: "watch", command: "watch", args: []mcpGroupArg{{name: "folder", pos: true, required: true, kind: mcpKindPath, text: "Folder to watch."}, {name: "duration", required: true}}, flags: "recursive include exclude debounce duration", readOnly: true, example: `{"folder":"C:\\work","duration":"10s","recursive":true}`},
			{name: "tail", command: "tail", args: []mcpGroupArg{mcpArgFile, {name: "duration", required: true}}, flags: "contains pattern from-start duration", readOnly: true, example: `{"file":"C:\\work\\app.log","contains":["ERROR"],"duration":"10s"}`},
			{name: "lock_acquire", command: "lock.acquire", args: []mcpGroupArg{mcpArgFile}, flags: "reason wait", example: `{"file":"C:\\work\\build.lock","reason":"build","wait":"30s"}`},
			{name: "lock_status", command: "lock.status", args: []mcpGroupArg{mcpArgFile}, readOnly: true, example: `{"file":"C:\\work\\build.lock"}`},
			{name: "lock_release", command: "lock.release", args: []mcpGroupArg{mcpArgFile}, flags: "token", example: `{"file":"C:\\work\\build.lock","token":"<from lock_acquire>"}`},
			{name: "split", command: "split", args: []mcpGroupArg{mcpArgFile, {name: "folder", pos: true, kind: mcpKindAnyPath, text: "Folder for the parts."}}, flags: "size no-checksum verified dry-run", example: `{"file":"C:\\work\\big.iso","size":"2GB"}`},
			{name: "combine", command: "combine", args: []mcpGroupArg{{name: "first", pos: true, required: true, kind: mcpKindPath, text: "First part or the checksum list."}, {name: "to", pos: true, kind: mcpKindAnyPath, text: "Target folder or file."}}, flags: "verified dry-run", example: `{"first":"C:\\work\\big.iso.001"}`},
		}},
	{name: "archive", title: "Archives and backups",
		description: "List, test, create, extend and extract archives; back up, restore, mirror and offload folders. The command line's confirmations apply.",
		actions: []mcpGroupAction{
			{name: "list", command: "archive.list", args: []mcpGroupArg{mcpArgFile}, flags: "hash read-entry ignore-case encoding max-bytes", readOnly: true, example: `{"file":"C:\\work\\a.zip"}`},
			{name: "test", command: "archive.test", args: []mcpGroupArg{mcpArgFile}, readOnly: true, example: `{"file":"C:\\work\\a.zip"}`},
			{name: "create", command: "archive", args: []mcpGroupArg{{name: "sources", pos: true, required: true, many: true, kind: mcpKindAnyPath, text: "Files, folders or wildcards to pack."}, {name: "to", kind: mcpKindAnyPath, text: "Target folder (existing) or archive file."}}, flags: "to mtime level gen keep-days keep-monthly stem mode keep-zip verify hash skip-links verified dry-run max-files max-bytes", example: `{"sources":["C:\\work\\docs"],"to":"C:\\work\\out","level":6}`},
			{name: "add", command: "archive.add", args: []mcpGroupArg{{name: "zip", pos: true, required: true, kind: mcpKindPath, text: "Zip to add to."}, {name: "sources", pos: true, many: true, kind: mcpKindAnyPath, text: "Files or folders to add."}, {name: "names-from", kind: mcpKindPath}, {name: "from", kind: mcpKindPath}, {name: "entries-from", kind: mcpKindPath}}, flags: "name-in-archive replace create names-from from entry entries-from dry-run", example: `{"zip":"C:\\work\\a.zip","sources":["C:\\work\\note.txt"],"create":true}`},
			{name: "extract", command: "archive.extract", args: []mcpGroupArg{mcpArgFile, {name: "to", kind: mcpKindAnyPath, text: "Target folder."}, {name: "out", kind: mcpKindPath}, {name: "entries-from", kind: mcpKindPath}}, flags: "to out entry entries-from replace reject-links max-ratio ignore-case max-files max-bytes dry-run", example: `{"file":"C:\\work\\a.zip","to":"C:\\work\\out","reject-links":true}`},
			{name: "backup", command: "backup", args: []mcpGroupArg{{name: "source", pos: true, required: true, kind: mcpKindAnyPath, text: "Folder or drive to back up."}, {name: "to", kind: mcpKindAnyPath, text: "Folder for the archive."}}, flags: "to level include-root root skip-links gen keep-days keep-monthly stem exclude-dir exclude-file hash yes verified dry-run", example: `{"source":"C:\\work\\docs","to":"D:\\backup","gen":7}`},
			{name: "backup_verify", command: "backup.verify", args: []mcpGroupArg{mcpArgFile}, readOnly: true, example: `{"file":"D:\\backup\\docs.zip"}`},
			{name: "restore", command: "restore", args: []mcpGroupArg{mcpArgFile, {name: "to", kind: mcpKindAnyPath, text: "Folder to restore into."}}, flags: "to into-existing suffix yes on-conflict dry-run", example: `{"file":"D:\\backup\\docs.zip","to":"C:\\work\\restored"}`},
			{name: "mirror", command: "mirror", args: []mcpGroupArg{{name: "source", pos: true, required: true, kind: mcpKindAnyPath, text: "Folder to copy."}, {name: "destination", pos: true, required: true, kind: mcpKindAnyPath, text: "Folder to make equal to it."}}, flags: "strategy prune verify by-hash allow-empty-source keep-empty-dirs yes verified dry-run max-files max-bytes max-duration", example: `{"source":"C:\\work\\docs","destination":"D:\\mirror","dry-run":true}`},
			{name: "offload", command: "offload", args: []mcpGroupArg{{name: "source", pos: true, required: true, kind: mcpKindAnyPath, text: "Folder to move away."}, {name: "destination", pos: true, required: true, kind: mcpKindAnyPath, text: "Where it goes."}}, flags: "strategy reclaim keep-empty-dirs yes verified dry-run max-files max-bytes max-duration", example: `{"source":"C:\\work\\old","destination":"D:\\archive","dry-run":true}`},
		}},
	{name: "task", title: "Scheduled tasks",
		description: "Show, register and remove Windows scheduled tasks. Register runs a program, so the owner's program switch and rules apply; the task runs without elevation.",
		actions: []mcpGroupAction{
			{name: "show", command: "task.show", args: []mcpGroupArg{{name: "name", pos: true, required: true, kind: mcpKindWord}}, readOnly: true, example: `{"name":"\\FileDO\\nightly"}`},
			{name: "register", command: "task.register", args: []mcpGroupArg{{name: "name", pos: true, required: true, kind: mcpKindWord}, {name: "program", tail: true, required: true, kind: mcpKindWord}, {name: "args", tail: true, many: true, kind: mcpKindRaw}, {name: "start-in", kind: mcpKindAnyPath}}, flags: "daily days logon start-in start-when-available time-limit priority description run-only-if-idle idle-duration idle-wait stop-on-idle-end no-stop-on-idle-end restart-on-idle no-restart-on-idle replace dry-run", example: `{"name":"nightly","daily":"03:00","program":"C:\\Tools\\sync.exe","args":["--quiet"],"dry-run":true}`},
			{name: "remove", command: "task.remove", args: []mcpGroupArg{{name: "name", pos: true, required: true, kind: mcpKindWord}}, flags: "yes dry-run", example: `{"name":"nightly","yes":true}`},
		}},
	{name: "vm", title: "Virtual machines",
		description: "Start, stop, save, restart and resume Hyper-V virtual machines under the owner's switch.",
		actions: []mcpGroupAction{
			{name: "start", command: "vm.start", args: []mcpGroupArg{mcpArgGuest}, flags: "wait", example: `{"guest":"TEST","wait":"2m"}`},
			{name: "stop", command: "vm.stop", args: []mcpGroupArg{mcpArgGuest}, flags: "wait", example: `{"guest":"TEST"}`},
			{name: "save", command: "vm.save", args: []mcpGroupArg{mcpArgGuest}, flags: "wait", example: `{"guest":"TEST"}`},
			{name: "restart", command: "vm.restart", args: []mcpGroupArg{mcpArgGuest}, flags: "force wait", example: `{"guest":"TEST"}`},
			{name: "resume", command: "vm.resume", args: []mcpGroupArg{mcpArgGuest}, flags: "wait", example: `{"guest":"TEST"}`},
		}},
	{name: "desktop", title: "Desktop and shell",
		description: "Open files/URLs, reveal items, manage shortcuts, Recycle Bin, handlers, mapped drives and guarded local clipboard.",
		actions: []mcpGroupAction{
			{name: "open", command: "shell.open", args: []mcpGroupArg{{name: "target", pos: true, required: true, kind: mcpKindWord}, {name: "working-dir", kind: mcpKindAnyPath}}, flags: "verb params working-dir show dry-run", example: `{"target":"https://example.com","dry-run":true}`},
			{name: "reveal", command: "shell.reveal", args: []mcpGroupArg{{name: "path", pos: true, required: true, kind: mcpKindAnyPath}}, flags: "app dry-run", example: `{"path":"C:\\work\\a.txt","app":"explorer","dry-run":true}`},
			{name: "shortcut_read", command: "shell.shortcut.read", args: []mcpGroupArg{{name: "path", pos: true, required: true, kind: mcpKindPath}}, readOnly: true, example: `{"path":"C:\\work\\app.lnk"}`},
			{name: "shortcut_create", command: "shell.shortcut.create", args: []mcpGroupArg{{name: "path", pos: true, required: true, kind: mcpKindPath}, {name: "target", required: true, kind: mcpKindAnyPath}, {name: "working-dir", kind: mcpKindAnyPath}, {name: "icon", kind: mcpKindPath}}, flags: "target args working-dir description icon icon-index window-style overwrite dry-run", example: `{"path":"C:\\work\\app.lnk","target":"C:\\Windows\\notepad.exe","dry-run":true}`},
			{name: "shortcut_update", command: "shell.shortcut.update", args: []mcpGroupArg{{name: "path", pos: true, required: true, kind: mcpKindPath}, {name: "target", kind: mcpKindAnyPath}, {name: "args", kind: mcpKindRaw}, {name: "working-dir", kind: mcpKindAnyPath}, {name: "description", kind: mcpKindRaw}, {name: "icon", kind: mcpKindPath}}, flags: "target args working-dir description icon icon-index window-style dry-run", example: `{"path":"C:\\work\\app.lnk","description":"Notes","dry-run":true}`},
			{name: "recycle_list", command: "shell.recycle.list", args: []mcpGroupArg{{name: "drive", kind: mcpKindDrive}}, flags: "drive match limit", readOnly: true, example: `{"limit":10}`},
			{name: "recycle_restore", command: "shell.recycle.restore", args: []mcpGroupArg{{name: "target-dir", kind: mcpKindAnyPath}, {name: "drive", kind: mcpKindDrive}}, flags: "id original-path target-dir drive dry-run", example: `{"id":"C:ABC123","dry-run":true}`},
			{name: "recycle_empty", command: "shell.recycle.empty", args: []mcpGroupArg{{name: "drive", kind: mcpKindDrive}}, flags: "drive confirm dry-run", example: `{"dry-run":true}`},
			{name: "handler", command: "shell.handler", args: []mcpGroupArg{{name: "target", pos: true, required: true, kind: mcpKindWord}}, flags: "verb", readOnly: true, example: `{"target":".txt"}`},
			{name: "drive_list", command: "shell.drive.list", readOnly: true, example: `{}`},
			{name: "drive_connect", command: "shell.drive.connect", args: []mcpGroupArg{{name: "remote", pos: true, required: true, kind: mcpKindWord}}, flags: "drive username password-env persistent dry-run", example: `{"remote":"\\\\server\\share","drive":"Z:","password-env":"SHARE_PW","dry-run":true}`},
			{name: "drive_disconnect", command: "shell.drive.disconnect", args: []mcpGroupArg{{name: "target", pos: true, required: true, kind: mcpKindWord}}, flags: "update-profile force dry-run", example: `{"target":"Z:","dry-run":true}`},
			{name: "clipboard_read", command: "shell.clipboard.read", flags: "format max-bytes max-files secret-mode", readOnly: true, example: `{"format":"auto"}`},
			{name: "clipboard_write", command: "shell.clipboard.write", args: []mcpGroupArg{{name: "file", kind: mcpKindPath}}, flags: "text file format max-bytes max-files secret-mode private dry-run", example: `{"text":"hello","dry-run":true}`},
			{name: "clipboard_clear", command: "shell.clipboard.clear", flags: "dry-run", example: `{"dry-run":true}`},
		}},
}

var mcpArgGuest = mcpGroupArg{name: "guest", pos: true, required: true, kind: mcpKindWord}

func isMCPGroupTool(name string) bool {
	return slices.ContainsFunc(mcpGroupDefs, func(d mcpGroupDef) bool { return d.name == name })
}

// mcpGroupParam is one argument of an action, resolved against the command database.
type mcpGroupParam struct {
	mcpGroupArg
	spelling string
	min, max any
}

type mcpGroupVerb struct {
	mcpGroupAction
	params []mcpGroupParam // positional words first, then the options
	help   *helpCommand
}

type mcpGroup struct {
	name    string
	actions []mcpGroupVerb
}

func (g *mcpGroup) actionNames() []string {
	names := make([]string, 0, len(g.actions)+1)
	for _, a := range g.actions {
		names = append(names, a.name)
	}
	return append(names, mcpGroupHelpWord)
}

// mcpGroupTools builds the grouped functions; an action or an argument the database does not know stops the list.
func mcpGroupTools(cat *helpCatalog, commands map[string]*helpCommand) ([]mcpTool, error) {
	tools := make([]mcpTool, 0, len(mcpGroupDefs))
	for _, d := range mcpGroupDefs {
		g := &mcpGroup{name: d.name}
		for _, a := range d.actions {
			c := commands[a.command]
			if c == nil || !c.Capabilities.SupportsJSON {
				return nil, fmt.Errorf("function %s: no command %q with --json in the command database", d.name, a.command)
			}
			v := mcpGroupVerb{mcpGroupAction: a, help: c}
			override := map[string]mcpGroupArg{}
			var words []mcpGroupArg
			for _, arg := range a.args {
				if arg.pos || arg.tail {
					words = append(words, arg)
					continue
				}
				override[arg.name] = arg
			}
			for _, arg := range words {
				p := mcpGroupParam{mcpGroupArg: arg}
				if found, tooltip, ok := mcpCatalogParam(cat, c, arg.name); ok {
					p.min, p.max, p.spelling = found.min, found.max, found.spelling
					if p.kind == "" {
						p.kind = found.kind
					}
					if p.text == "" {
						p.text = tooltip
					}
				}
				if p.kind == "" {
					return nil, fmt.Errorf("function %s: argument %q of %q has no kind", d.name, arg.name, a.command)
				}
				v.params = append(v.params, p)
			}
			for _, id := range strings.Fields(a.flags) {
				if slices.ContainsFunc(v.params, func(p mcpGroupParam) bool { return p.name == id }) {
					continue // already a positional word
				}
				found, tooltip, ok := mcpCatalogParam(cat, c, id)
				if !ok {
					return nil, fmt.Errorf("function %s: the command database has no parameter %q of %q", d.name, id, a.command)
				}
				arg := override[id]
				arg.name = id
				p := mcpGroupParam{mcpGroupArg: arg, spelling: found.spelling, min: found.min, max: found.max}
				if p.kind == "" {
					p.kind = found.kind
				}
				if p.values == nil {
					p.values = found.values
				}
				p.many = p.many || found.many
				if p.text == "" {
					p.text = tooltip
				}
				v.params = append(v.params, p)
			}
			g.actions = append(g.actions, v)
		}
		schema := map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"action": map[string]interface{}{"type": "string", "enum": g.actionNames()},
				"args":   map[string]interface{}{"type": "object", "description": mcpGroupArgsText},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		}
		tools = append(tools, mcpTool{
			mcpFunc:     mcpFunc{name: d.name, title: d.title, command: mcpGroupRunCommand, description: d.description},
			inputSchema: schema,
			group:       g,
		})
	}
	return tools, nil
}
