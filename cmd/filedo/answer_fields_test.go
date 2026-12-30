package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"filedo/privops"
	"filedo/servwire"
	"filedo/sessionhost"
	"filedo/shellops"
	"filedo/sizehist"
	"filedo/statedir"
)

// FILEDO-1316: every member of `data`, `numbers` and `items` a command answers
// with is described in catalog/commands.json (answerFields). A further command
// needs its field list there and one entry in answerFieldCases.
var answerFieldCases = map[string][][]string{
	"list": {
		{"list", "src"},
		{"list", "src", "src2"},
		{"list", "src", "--dirs"},
		{"list", "--items-from", "items.txt"},
		{"list", "src", "--min-size", "1", "--limit", "1"},
	},
	"read-text": {
		{"read-text", "a.txt"},
		{"read-text", "bad.txt"},
		{"read-text", "a.txt", "src/b.txt", "absent.txt"},
		{"read-text", "a.txt", "--offset", "0", "--length", "4"},
		{"read-text", "a.txt", "--offset", "0", "--length", "4", "--base64"},
		{"read-text", "absent.txt", "--if-exists"},
	},
	"copy": {
		{"copy", "src", "dry", "--dry-run"},
		{"copy", "src", "out", "--exclude-file", "*.tmp"},
		{"copy", "src", "out", "replace"},
		{"copy", "a.txt", "src/b.txt", "many"},
		{"copy", "a.txt", "src/b.txt", "many-dry", "--dry-run"},
		{"copy", "src", "out", "replace", "--dry-run"},
		{"copy", "--items-from", "items.txt", "picked"},
		{"copy", "src", "plan", "--dry-run", "--plan-out", "plan.json"},
		{"copy", "src", "atom", "--atomic"},
		{"copy", "a.txt", "absent.txt", "partly"},
	},
	"delete": {
		{"delete", "a.txt", "--dry-run"},
		{"delete", "src", "--dry-run", "--plan-out", "delete-plan.json"},
		{"delete", "a.txt", "--permanent", "--yes"},
		{"delete", "hollow", "--empty-only", "--dry-run"},
		{"delete", "hollow", "--empty-only", "--yes", "--permanent"},
		{"delete", "--items-from", "items.txt", "--dry-run"},
		{"delete", "src2", "--permanent", "--yes"},
		{"delete", "--items-from", "items.txt", "--permanent", "--yes"},
	},
	"hash": {
		{"hash", "a.txt"},
		{"hash", "a.txt", "--md5", "--expect", "00000000000000000000000000000000"},
		{"hash", "src", "--write", "planned.sha256", "--dry-run"},
		{"hash", "src", "--write", "sums.sha256"},
		{"hash", "src", "--check", "sums.sha256"},
		{"hash", "--items-from", "items.txt"},
	},
	"write-text": {
		{"write-text", "w.txt", "--text", "a\nb\n"},
		{"write-text", "w.txt", "--text", "c", "--append"},
		{"write-text", "w.txt", "--text", "d", "--at", "0", "--replace"},
		{"write-text", "w.bin", "--text", "aGk=", "--base64"},
		{"write-text", "w.txt", "--text", "e", "--replace", "--expect-version", "sha256:" + strings.Repeat("0", 64)},
		{"write-text", "--writes-from", "w.jsonl"},
	},
	"find-text": {
		{"find-text", "src", "--pattern", "b", "--context", "1", "--list-out", "found.txt"},
		{"find-text", "src", "--pattern", "b", "--pattern", "c", "--context", "1"},
		{"find-text", "src", "--pattern", "b", "--files-only"},
		{"find-text", "src", "--pattern", "b", "--max-file-bytes", "1"},
	},
	"sizes": {
		{"sizes", "."},
		{"sizes", "src2", "--depth", "2", "--limit", "1"},
	},
	"wait": {
		{"wait", "--for", "10ms"},
		{"wait", "a.txt", "--exists", "--timeout", "1s"},
		{"wait", "a.txt", "--contains", "two", "--from-start", "--timeout", "1s"},
		{"wait", "a.txt", "--unlocked", "--timeout", "1s"},
		{"wait", "a.txt", "--stable", "50ms", "--timeout", "1s", "--poll", "20ms"},
		{"wait", "--pid", "4294967000", "--allow-missing", "--timeout", "1s"},
		{"wait", "--name", "no-such-program.exe", "--absent", "--timeout", "1s"},
		{"wait", "--device", "no-such-device", "--absent", "--timeout", "1s"},
		{"wait", "--port", "127.0.0.1:1", "--absent", "--timeout", "1s", "--probe-timeout", "200ms"},
		{"wait", "--url", "http://127.0.0.1:1/", "--timeout", "100ms"},
	},
	"data validate": {
		{"data", "validate", "t.csv"},
		{"data", "validate", "ragged.csv"},
		{"data", "validate", "j.jsonl"},
	},
	"data get": {
		{"data", "get", "t.csv", "[0]"},
		{"data", "get", "t.csv", "[0].a"},
		{"data", "get", "t.csv", "[0].zz"},
		{"data", "get", "i.ini", "s.k"},
	},
	"data query": {
		{"data", "query", "t.csv"},
		{"data", "query", "t.csv", "--count"},
		{"data", "query", "t.csv", "--columns", "zz"},
		{"data", "query", "j.jsonl"},
	},
	"query processes": {
		{"query", "processes"},
		{"query", "processes", "--details", "--pid", "SELF"},
		{"query", "processes", "--tree", "--pid", "SELF"},
		{"query", "processes", "--top", "cpu", "--sample", "100ms", "--limit", "3"},
	},
	"query system":   {{"query", "system"}},
	"query cpu":      {{"query", "cpu"}},
	"query firmware": {{"query", "firmware"}},
	"query memory":   {{"query", "memory", "--limit", "2"}},
	"query ports": {
		{"query", "ports", "--listen"},
		{"query", "ports", "--free"},
	},
	"query adapters":  {{"query", "adapters", "--all"}},
	"query neighbors": {{"query", "neighbors"}},
	"query dns":       {{"query", "dns", "localhost", "--timeout", "1s"}},
	"query drives":    {{"query", "drives"}},
	"query devices":   {{"query", "devices"}},
	"query git":       {{"query", "git", "a.txt"}},
	"power":           {{"power", "status"}},
	"query past": {
		{"query", "past", "processes"},
		{"query", "past", "load"},
		{"query", "past", "folders"},
	},
	"query path":         {{"query", "path"}, {"query", "path", "cmd"}},
	"query env":          {{"query", "env", "--match", "FD_ANSWER"}},
	"query certificates": {{"query", "certificates", "--store", "Root"}},
	"query apps":         {{"query", "apps"}},
	"query registry":     {{"query", "registry", `HKCU\Environment`}, {"query", "registry", `HKCU\Environment`, "--value", "TEMP"}, {"query", "registry", `HKCU\Console`, "--recurse"}},
	"query services":     {{"query", "services"}},
	"query tasks":        {{"query", "tasks"}},
	"query events":       {{"query", "events", "--limit", "3"}},
	"task show":          {{"task", "show", `\Microsoft\Windows\Defrag\ScheduledDefrag`}},
	// The preview only: a real run adds a task to the computer.
	"task register": {{"task", "register", "filedo-fixture-task", "--daily", "03:30", "--dry-run", "--", "cmd.exe"}},
	"info":          {{"src", "info"}, {"a.txt", "info"}, {"a.txt", "info", "--acl", "--also", "src", "--also", "none"}},
	"exists":        {{"exists", "a.txt", "src", "absent.txt"}, {"exists", "a.txt", "--resolve"}},
	"compare": {
		{"compare", "src", "src2"},
		{"compare", "a.txt", "src/b.txt"},
		{"compare", "src", "src2", "--strict"},
		{"compare", "src", "src2", "--sync-plan", "--plan-out", "sync.json"},
		{"compare", "src", "same", "delete", "source", "--dry-run"},
		{"compare", "src", "same", "delete", "source", "--yes", "--atomic"},
		{"compare", "src", "same", "delete", "source", "--yes"},
	},
	"check": {{"check", "src"}, {"check", "src", "--dry-run"}},
	"check-duplicates": {
		{"src", "cd"},
		{"dups", "cd"},
		{"dups", "cd", "del", "old", "--dry-run"},
		{"dups", "cd", "del", "old", "--yes", "--atomic"},
	},
	"split": {
		{"split", "a.txt", "parts", "--size", "4", "--dry-run"},
		{"split", "a.txt", "parts", "--size", "4", "--atomic"},
	},
	"combine": {
		{"combine", "made/a.txt.001", "joined", "--dry-run"},
		{"combine", "made/a.txt.001", "joined", "--atomic"},
	},
	"attrib":  {{"attrib", "a.txt", "+r", "--dry-run"}, {"attrib", "a.txt", "+r"}, {"attrib", "a.txt", "-r"}, {"attrib", "a.txt", "+h", "--atomic"}},
	"touch":   {{"touch", "a.txt", "--date", "2020-01-02", "--dry-run"}, {"touch", "a.txt", "--date", "2020-01-02"}, {"touch", "a.txt", "--date", "2021-01-02", "--atomic"}},
	"unblock": {{"unblock", "a.txt", "--dry-run"}, {"unblock", "a.txt"}, {"unblock", "a.txt", "--atomic"}},
	"rehash":  {{"rehash", "pics", "--dry-run"}, {"rehash", "pics"}, {"rehash", "src"}, {"rehash", "src", "--atomic"}},
	"replace-text": {
		{"replace-text", "a.txt", "--old-file", "old.txt", "--new-file", "new.txt", "--dry-run"},
		{"replace-text", "a.txt", "--old-file", "old.txt", "--new-file", "new.txt", "--expect", "5"},
		{"replace-text", "a.txt", "--old-file", "old.txt", "--new-file", "new.txt", "--atomic"},
		{"replace-text", "a.txt", "--line-endings", "crlf"},
		{"replace-text", "a.txt", "--old", `\r\n`, "--new", "x", "--regex"},
	},
	"text-info": {{"text-info", "."}, {"text-info", "a.txt"}},
	"holders":   {{"holders", "a.txt"}, {"holders", "src"}},
	"lock acquire": {
		{"lock", "acquire", "l.lock", "--reason", "r"},
		{"lock", "acquire", "l.lock"},
	},
	"lock status": {
		{"lock", "status", "free.lock"},
		{"lock", "status", "held.lock"},
		{"lock", "status", "a.txt"},
	},
	"lock release": {
		{"lock", "release", "held.lock", "--token", "0123456789abcdef0123456789abcdef"},
	},
	"agents list": {
		{"agents", "list"},
	},
	"agents send": {
		{"agents", "send", "--kind", "attention", "--to-agent", "recv-1", "--text", "hi", "--ticket", "T-1", "--path", "a.txt", "--ttl-minutes", "10", "--agent-id", "sender-1", "--agent-name", "S1", "--program", "cli", "--project", "p1", "--sender-ticket", "T-1"},
	},
	"agents read": {
		{"agents", "read", "--agent-id", "recv-1"},
	},
	"agents confirm": {
		{"agents", "confirm", "msg-seed-1", "--note", "ok", "--agent-id", "recv-1"},
	},
	"agents ask": {
		{"agents", "ask", "--to-agent", "agent-b", "--ticket", "T-2", "--text", "question?", "--max-rounds", "2", "--agent-id", "agent-a", "--agent-name", "A", "--program", "cli", "--project", "p1", "--sender-ticket", "T-2"},
	},
	"agents answer": {
		{"agents", "answer", "--exchange", "EXCHANGE_ID", "--text", "answer.", "--agent-id", "agent-ans", "--agent-name", "Ans", "--program", "cli", "--project", "p1", "--ticket", "T-1"},
	},
	"agents exchanges": {
		{"agents", "exchanges", "--ticket", "T-1", "--status", "open"},
	},
	"session start": {
		{"session", "start", "--profile", "worker", "--cwd", ".", "--prompt", "hi", "--title", "demo", "--model", "m1", "--env", "ALLOWED_KEY=val", "--sender", "tester", "--agent-id", "agent-1", "--project", "proj-1", "--ticket", "T-1"},
	},
	"session list": {
		{"session", "list", "--all"},
	},
	"session status": {
		{"session", "status", "SESS_ID"},
	},
	"session output": {
		{"session", "output", "SESS_ID", "--offset", "0", "--max-bytes", "4096", "--follow", "2s"},
	},
	"session message": {
		{"session", "message", "SESS_ID", "--text", "ping", "--sender", "tester"},
	},
	"session interrupt": {
		{"session", "interrupt", "SESS_ID"},
	},
	"session stop": {
		{"session", "stop", "SESS_ID", "--grace", "500ms"},
	},
	"session resources": {
		{"session", "resources"},
	},
	"devices": {
		{"devices", "--fresh", "--kind", "windows"},
		{"devices", "list", "--fresh", "--kind", "windows"},
	},
	"devices claim": {
		{"devices", "claim", "node:seed-free", "--session", "sess-seed", "--holder", "h1", "--project", "demo", "--reason", "check", "--owner-pid", "4242", "--transcript", "t.jsonl"},
		{"devices", "claim", "node:seed-free", "--session", "sess-seed", "--holder", "h1", "--owner-pid", "4242"},
		{"devices", "claim", "node:seed-busy", "--session", "sess-seed", "--holder", "h1", "--owner-pid", "4242"},
	},
	"devices release": {
		{"devices", "release", "node:seed-own", "--session", "sess-seed"},
		{"devices", "release", "node:seed-absent", "--session", "sess-seed"},
		{"devices", "release", "node:seed-busy", "--session", "sess-seed"},
	},
	"devices renew": {
		{"devices", "renew", "node:seed-own", "--session", "sess-seed"},
		{"devices", "renew", "node:seed-absent", "--session", "sess-seed"},
		{"devices", "renew", "node:seed-busy", "--session", "sess-seed"},
	},
	"devices sweep": {
		{"devices", "sweep"},
	},
	"receipt verify": {
		{"receipt", "verify", "r.json"},
		{"receipt", "verify", "r.json", "--check-files"},
		{"receipt", "verify", "a.txt"},
	},
	"hist":        {{"hist"}},
	"data append": {{"data", "append", "j.jsonl", "--record", "{\"a\":2}"}},
	"data patch": {
		{"data", "patch", "c.json", "--set", "a=2", "--dry-run"},
		{"data", "patch", "c.json", "--set", "a=1", "--dry-run"},
		{"data", "patch", "c.json", "--set", "a=2"},
		{"data", "patch", "c.json", "--set", "a=2"},
	},
	"fastcopy":  {{"fastcopy", "src", "v"}, {"fastcopy", "src", "v", "--dry-run"}},
	"synccopy":  {{"synccopy", "src", "v"}},
	"balanced":  {{"balanced", "src", "v"}},
	"maxcopy":   {{"maxcopy", "src", "v"}},
	"smartcopy": {{"smartcopy", "src", "v"}},
	"safecopy":  {{"safecopy", "src", "v"}},
	"move": {
		{"move", "src", "moved", "--dry-run"},
		{"move", "src", "plan", "--dry-run", "--plan-out", "move-plan.json"},
		{"move", "a.txt", "moved.txt", "--yes"},
		{"move", "src", "moved", "--yes"},
		{"move", "--items-from", "items.txt", "picked", "--yes"},
	},
	"mkdir": {
		{"mkdir", "n/m", "--dry-run"},
		{"mkdir", "n/m", "--dry-run", "--plan-out", "mkdir-plan.json"},
		{"mkdir", "n/m"},
		{"mkdir", "n/m"},
	},
	"undo": {
		{"undo", "list"},
		{"undo", "1", "--dry-run"},
		{"undo", "1"},
		{"undo", "list"},
	},
	"link": {
		{"link", "j", "src", "--dry-run"},
		{"link", "j", "src"},
	},
	"offload": {
		{"offload", "src", "off", "--dry-run"},
		{"offload", "src", "off", "--yes"},
		{"offload", "src2", "off2", "--reclaim", "--permanent", "--yes"},
		{"offload", "hollow", "off3", "--yes"},
	},
	"mirror": {
		{"mirror", "src", "mir", "--dry-run"},
		{"mirror", "src", "mir", "--verify"},
		{"mirror", "src2", "mir", "--prune", "--dry-run"},
		{"mirror", "src2", "mir", "--prune", "--permanent", "--yes"},
		{"mirror", "hollow", "mir2"},
	},
	"select": {
		{"select", "src", "--then", "delete", "--dry-run"},
		{"select", "src", "--then", "copy", "sel"},
		{"select", "src", "--then", "move", "sel2"},
		{"select", "src2", "--then", "delete", "--permanent", "--yes"},
	},
	"apply": {
		{"apply", "copy-plan.json", "--dry-run"},
		{"apply", "copy-plan.json"},
		{"apply", "del-plan.json", "--yes"},
		{"apply", "mkdir-plan.json"},
	},
	"from": {
		{"from", "ok.lst"},
		{"from", "bad.lst"},
		{"from", "bad.lst", "--atomic"},
	},
	"chain": {
		{"chain", "--step", "src info", "--as", "i"},
		{"chain", "--step", "mkdir c1", "--step", "copy absent.txt c2"},
		{"chain", "--atomic", "--step", "mkdir c3", "--step", "copy absent.txt c4"},
	},
	"wipe": {
		{"wipe", "--items-from", "items.txt", "--dry-run"},
		{"wipe", "--items-from", "items.txt", "--yes"},
		{"a.txt", "wipe", "--dry-run"},
		{"src", "wipe", "--dry-run"},
		{"a.txt", "wipe", "--yes"},
		{"src", "wipe", "--yes"},
	},
	"prune": {
		{"prune", "src", "--keep-newest", "0"},
		{"prune", "src", "--keep-newest", "0", "--apply", "--yes"},
		{"prune", "src2", "--keep-newest", "0", "--apply", "--permanent", "--yes"},
	},
	"backup": {
		{"backup", "src", "to", "bk.zip", "--dry-run"},
		{"backup", "src", "to", "bk.zip"},
		{"backup", "src", "to", "hollow", "gen", "2"},
		{"backup", "src", "to", "hollow", "gen", "2"},
	},
	"backup verify": {{"backup", "verify", "made.zip"}},
	"backup set": {
		{"backup", "set", "create", "s2", "--add", "src"},
		{"backup", "set", "show", "s1"},
		{"backup", "set", "list"},
		{"backup", "set", "plan", "s1"},
		{"backup", "set", "run", "s1", "to", "set2.zip", "--dry-run"},
		{"backup", "set", "run", "s1", "to", "set2.zip"},
		{"backup", "set", "map", "set.zip"},
		{"backup", "set", "restore", "set.zip", "--dry-run"},
		{"backup", "set", "restore", "set.zip"},
		{"backup", "set", "delete", "s1", "--yes"},
	},
	"archive": {
		{"archive", "src", "to", "new.zip", "--dry-run"},
		{"archive", "src", "to", "new.zip", "verify"},
		{"archive", "src2", "to", "gone.zip", "del", "--permanent", "-y"},
		{"archive", "src", "to", "new.tar.gz"},
	},
	"archive list": {{"archive", "list", "made.zip"}, {"archive", "list", "made.tar.gz"}},
	"archive extract": {
		{"archive", "extract", "made.zip", "to", "x1", "--dry-run"},
		{"archive", "extract", "made.zip", "to", "x1"},
		{"archive", "extract", "made.zip", "to", "x1", "--replace"},
		{"archive", "extract", "made.zip", "--entry", "b.txt", "--out", "one.txt"},
		{"archive", "extract", "made.zip", "--entry", "b.txt", "--entry", "absent.txt", "--text"},
		{"archive", "extract", "made.zip", "--entry", "b.txt", "--base64"},
		{"archive", "extract", "made.tar.gz", "to", "x2"},
	},
	"archive test": {{"archive", "test", "made.zip"}},
	"archive add": {
		{"archive", "add", "made.zip", "a.txt", "--dry-run"},
		{"archive", "add", "made.zip", "a.txt"},
		{"archive", "add", "made.zip", "a.txt", "--replace"},
		{"archive", "add", "copied.zip", "--from", "made.zip", "--entry", "b.txt", "--create"},
	},
	"restore": {
		{"restore", "made.zip", "to", "r1", "--dry-run"},
		{"restore", "made.zip", "to", "r1"},
		{"restore", "made.zip", "to", "r1"},
	},
	"secure": {
		{"a.txt", "secure", "to", "one.fd-sec", "pe:FD_ANSWER_PW", "--dry-run"},
		{"a.txt", "secure", "to", "one.fd-sec", "pe:FD_ANSWER_PW"},
		{"src", "secure", "to", "tree2.fd-sec", "pe:FD_ANSWER_PW"},
		{"secure", "--items-from", "items.txt", "pe:FD_ANSWER_PW"},
	},
	"unsecure": {
		{"f.fd-sec", "unsecure", "to", "u1", "pe:FD_ANSWER_PW", "--dry-run"},
		{"f.fd-sec", "unsecure", "to", "u1", "pe:FD_ANSWER_PW"},
		{"f.fd-sec", "unsecure", "to", "u1", "pe:FD_ANSWER_PW", "-y"},
		{"t.fd-sec", "unsecure", "to", "u2", "pe:FD_ANSWER_PW"},
	},
	// The preview only: a real reveal opens a program.
	"reveal":       {{"f.fd-sec", "reveal", "pe:FD_ANSWER_PW", "--dry-run"}},
	"fdsec info":   {{"fdsec", "info", "f.fd-sec", "pe:FD_ANSWER_PW"}, {"fdsec", "info", "t.fd-sec", "pe:FD_ANSWER_PW"}},
	"fdsec verify": {{"fdsec", "verify", "f.fd-sec", "pe:FD_ANSWER_PW"}, {"fdsec", "verify", "t.fd-sec", "pe:FD_ANSWER_PW"}},
	"fdsec list":   {{"fdsec", "list", "f.fd-sec", "pe:FD_ANSWER_PW"}, {"fdsec", "list", "t.fd-sec", "pe:FD_ANSWER_PW"}},
	"fdsec extract": {
		{"fdsec", "extract", "t.fd-sec", "to", "e1", "pe:FD_ANSWER_PW"},
		{"fdsec", "extract", "t.fd-sec", "to", "e1", "pe:FD_ANSWER_PW", "--on-conflict", "rename"},
	},
	// Drive commands: small files in the scratch folder or a dry run only.
	"speed": {{"src", "speed", "1", "short"}},
	"fill":  {{"src", "fill", "--dry-run"}},
	"clean": {{"src", "clean", "--dry-run"}, {"src", "clean", "--yes"}},
	"test":  {{"src", "test", "--dry-run"}},
	"run":   {{"run", "--", "cmd", "/c", "echo error one"}, {"run", "--lock", "r.lock", "--", "cmd", "/c", "exit 0"}},
	"process stop": {
		{"process", "stop", "--name", "no-such-program.exe"},
		{"process", "stop", "--pid", "SELF", "--started", "2000-01-01T00:00:00Z", "--dry-run"},
	},
	"process watch":   {{"process", "watch", "--pid", "SELF", "--duration", "300ms", "--interval", "100ms"}},
	"watch":           {{"watch", "src", "--duration", "100ms"}},
	"tail":            {{"tail", "a.txt", "--from-start", "--duration", "100ms"}},
	"tempdir":         {{"tempdir"}},
	"tempdir set":     {{"tempdir", "set", "newtemp", "--dry-run"}},
	"tempdir restore": {{"tempdir", "restore", "--dry-run"}},
	"probe-port":      {{"probe-port", "127.0.0.1:1", "--timeout", "200ms"}},
	"ping":            {{"ping", "127.0.0.1", "--count", "1", "--timeout", "1s"}},
	"fetch check":     {{"fetch", "check", "URL"}},
	"fetch get":       {{"fetch", "get", "URL", "got.txt"}},
	// Virtual disk files: a small container in the scratch folder, never mounted.
	"vd new":     {{"vd", "new", "n.fdd", "64M"}},
	"vd run":     {{"vd", "run", "v.fdd", "--step", "query system", "--dry-run"}},
	"vd info":    {{"vd", "info", "v.fdd"}, {"vd", "info", "v.fdd", "w.fdd"}},
	"vd verify":  {{"vd", "verify", "v.fdd"}, {"vd", "verify", "v.fdd", "w.fdd"}},
	"vd export":  {{"vd", "export", "v.fdd", "v.img", "raw"}},
	"vd compact": {{"vd", "compact", "v.fdd"}},
	"vd grow":    {{"vd", "grow", "v.fdd", "128M"}},
	"vd seal":    {{"vd", "seal", "v.fdd", "sealed.fdd"}},
	"vd clone":   {{"vd", "clone", "v.fdd", "cloned.fdd"}},
	"vd pass":    {{"vd", "pass", "x.fdd", "pe:FD_ANSWER_PW", "new", "pe:FD_ANSWER_PW2"}},
	"vd destroy": {{"vd", "destroy", "v.fdd", "force"}},
	// The registry here is FileDO's own file in the isolated state folder.
	"vd add":        {{"vd", "add", "v.fdd", "as", "disk1"}},
	"vd forget":     {{"vd", "forget", "disk1"}},
	"vd list":       {{"vd", "list"}},
	"vd status":     {{"vd", "status"}},
	"vd stop":       {{"vd", "stop"}},
	"vd autorepair": {{"vd", "autorepair"}},
	"vd disks":      {{"vd", "disks"}},
	"vd guard":      {{"vd", "guard", "status"}},
	"priv status": {
		{"priv", "status"},
		{"priv", "status"},
	},
	"priv service": {
		{"priv", "service", "startup", "Spooler", "manual"},
		{"priv", "service", "start", "RefusedSvc"},
	},
	"priv env": {
		{"priv", "env", "set", "DEMO_VAR", "value"},
		{"priv", "env", "remove", "REFUSED_VAR"},
	},
	"priv firewall": {
		{"priv", "firewall", "list"},
		{"priv", "firewall", "add", "demo-rule", "--direction", "in", "--action", "allow", "--protocol", "tcp", "--local-ports", "8080"},
		{"priv", "firewall", "remove", "refused-rule"},
	},
	"priv hosts": {
		{"priv", "hosts", "set", "demo-block", "--entry", "127.0.0.1=demo.local"},
		{"priv", "hosts", "remove", "refused-block"},
	},
	"priv installer": {
		{"priv", "installer", "run", `C:\temp\setup.exe`, "--sha256", strings.Repeat("a", 64)},
		{"priv", "installer", "run", `C:\temp\refused.exe`, "--sha256", strings.Repeat("b", 64)},
	},
	"priv run": {
		{"priv", "run", `C:\temp\tool.exe`},
		{"priv", "run", `C:\temp\refused.exe`},
	},
	"priv rollback": {
		{"priv", "rollback", "list"},
		{"priv", "rollback", "restore", "snap-1"},
		{"priv", "rollback", "restore", "snap-refused"},
	},
	// seedShellAnswerEnv stubs shellops: no window, shortcut, drive, Recycle Bin
	// or clipboard of this computer is touched.
	"shell open":             {{"shell", "open", "a.txt"}},
	"shell reveal":           {{"shell", "reveal", "a.txt"}},
	"shell handler":          {{"shell", "handler", ".txt"}},
	"shell shortcut read":    {{"shell", "shortcut", "read", "app.lnk"}},
	"shell shortcut create":  {{"shell", "shortcut", "create", "app.lnk", "--target", "a.txt"}},
	"shell shortcut update":  {{"shell", "shortcut", "update", "app.lnk", "--description", "demo"}},
	"shell recycle list":     {{"shell", "recycle", "list"}},
	"shell recycle restore":  {{"shell", "recycle", "restore", "--id", "demo-id"}},
	"shell recycle empty":    {{"shell", "recycle", "empty"}},
	"shell drive list":       {{"shell", "drive", "list"}},
	"shell drive connect":    {{"shell", "drive", "connect", `\\server\share`}},
	"shell drive disconnect": {{"shell", "drive", "disconnect", "Z:"}},
	"shell clipboard read":   {{"shell", "clipboard", "read"}},
	"shell clipboard write":  {{"shell", "clipboard", "write", "--text", "demo"}},
	"shell clipboard clear":  {{"shell", "clipboard", "clear"}},
}

// answerFieldSetups makes what the runs of a command start from; their answers
// belong to other commands and are not checked.
var answerFieldSetups = map[string][][]string{
	"backup verify":   {{"backup", "src", "to", "made.zip"}},
	"restore":         {{"backup", "src", "to", "made.zip"}},
	"backup set":      {{"backup", "set", "create", "s1", "--add", "src"}, {"backup", "set", "run", "s1", "to", "set.zip"}},
	"archive list":    {{"archive", "src", "to", "made.zip"}, {"archive", "src", "to", "made.tar.gz"}},
	"archive extract": {{"archive", "src", "to", "made.zip"}, {"archive", "src", "to", "made.tar.gz"}},
	"archive test":    {{"archive", "src", "to", "made.zip"}},
	"archive add":     {{"archive", "src", "to", "made.zip"}},
	"unsecure":        {{"a.txt", "secure", "to", "f.fd-sec", "pe:FD_ANSWER_PW"}, {"src", "secure", "to", "t.fd-sec", "pe:FD_ANSWER_PW"}},
	"reveal":          {{"a.txt", "secure", "to", "f.fd-sec", "pe:FD_ANSWER_PW"}, {"src", "secure", "to", "t.fd-sec", "pe:FD_ANSWER_PW"}},
	"fdsec info":      {{"a.txt", "secure", "to", "f.fd-sec", "pe:FD_ANSWER_PW"}, {"src", "secure", "to", "t.fd-sec", "pe:FD_ANSWER_PW"}},
	"fdsec verify":    {{"a.txt", "secure", "to", "f.fd-sec", "pe:FD_ANSWER_PW"}, {"src", "secure", "to", "t.fd-sec", "pe:FD_ANSWER_PW"}},
	"fdsec list":      {{"a.txt", "secure", "to", "f.fd-sec", "pe:FD_ANSWER_PW"}, {"src", "secure", "to", "t.fd-sec", "pe:FD_ANSWER_PW"}},
	"fdsec extract":   {{"a.txt", "secure", "to", "f.fd-sec", "pe:FD_ANSWER_PW"}, {"src", "secure", "to", "t.fd-sec", "pe:FD_ANSWER_PW"}},
	"undo":            {{"mkdir", "u"}},
	"compare":         {{"copy", "src", "same"}},
	"combine":         {{"split", "a.txt", "made", "--size", "4"}},
	"lock status":     {{"lock", "acquire", "held.lock"}},
	"lock release":    {{"lock", "acquire", "held.lock"}},
	"receipt verify":  {{"copy", "src", "rc", "--receipt", "r.json"}},
	"vd run":          {{"vd", "new", "v.fdd", "64M"}},
	"vd export":       {{"vd", "new", "v.fdd", "64M"}},
	"vd compact":      {{"vd", "new", "v.fdd", "64M"}},
	"vd grow":         {{"vd", "new", "v.fdd", "64M"}},
	"vd seal":         {{"vd", "new", "v.fdd", "64M"}},
	"vd clone":        {{"vd", "new", "v.fdd", "64M"}},
	"vd destroy":      {{"vd", "new", "v.fdd", "64M"}},
	"vd add":          {{"vd", "new", "v.fdd", "64M"}},
	"vd forget":       {{"vd", "new", "v.fdd", "64M"}, {"vd", "add", "v.fdd", "as", "disk1"}},
	"vd list":         {{"vd", "new", "v.fdd", "64M"}, {"vd", "add", "v.fdd", "as", "disk1"}},
	"vd status":       {{"vd", "new", "v.fdd", "64M"}, {"vd", "add", "v.fdd", "as", "disk1"}},
	"vd info":         {{"vd", "new", "v.fdd", "64M"}, {"vd", "new", "w.fdd", "64M"}},
	"vd verify":       {{"vd", "new", "v.fdd", "64M"}, {"vd", "new", "w.fdd", "64M"}},
	"vd pass":         {{"vd", "new", "x.fdd", "64M", "pe:FD_ANSWER_PW"}},
	"apply": {
		{"copy", "src", "ap", "--dry-run", "--plan-out", "copy-plan.json"},
		{"delete", "a.txt", "--dry-run", "--plan-out", "del-plan.json"},
		{"mkdir", "n/m", "--dry-run", "--plan-out", "mkdir-plan.json"},
	},
}

// answerFieldSourceOnly are the commands whose field list is read from the
// source alone: running them writes the registry, loads or removes a drive,
// starts a program or a guest, or their answer does not pass the dispatcher.
var answerFieldSourceOnly = map[string]bool{
	"fdsec register": true, "fdsec unregister": true,
	"fill verify": true, "checkup": true, "probe": true, "recover": true, "eject": true,
	"vd mount": true, "vd unmount": true, "vd save": true, "vd format": true, "vd chkdsk": true,
	"vd auto": true, "vd share": true, "vd open": true, "vd close": true, "vd autostart": true,
	"vd image": true, "vd adopt": true, "vd register": true, "vd unregister": true,
	"assistant": true, "query vm": true, "vm start": true, "vm stop": true, "vm save": true, "vm restart": true, "vm resume": true, "can": true, "copies": true, "mcp": true, "engine serve": true,
	// A run needs a scheduled task of its own, and a real one removes it.
	"task remove": true,
	// Running these commands requires an adb-connected Android device.
	"android log": true, "android packages": true,
	// Gateway status/stop reach the live control pipe; enable/disable are covered by TestGatewayCatalogAnswerFields.
	"gateway status": true, "gateway stop": true, "gateway enable": true, "gateway disable": true,
}

type answerFieldSet struct {
	// SameAs names the command whose field list this one answers with.
	SameAs     string            `json:"sameAs"`
	Numbers    map[string]string `json:"numbers"`
	Data       map[string]string `json:"data"`
	Items      map[string]string `json:"items"`
	RepeatedIn []string          `json:"repeatedIn"`
	// Recursive names a member whose elements have the shape of the list it
	// stands in: "tree[].children" holds nodes like "tree[]".
	Recursive []string `json:"recursive"`
	// Open names a data member whose own member names come from the file read,
	// such as the columns of a row.
	Open []string `json:"open"`
}

// answerMembers names every leaf member below v, "a.b" for an object and
// "a[].b" for the objects of a list.
func answerMembers(prefix string, v interface{}, out map[string]bool) {
	switch t := v.(type) {
	case map[string]interface{}:
		for k, child := range t {
			name := k
			if prefix != "" {
				name = prefix + "." + k
			}
			answerMembers(name, child, out)
		}
		return
	case []interface{}:
		objects := false
		for _, e := range t {
			if m, ok := e.(map[string]interface{}); ok {
				answerMembers(prefix+"[]", m, out)
				objects = true
			}
		}
		if objects {
			return
		}
	}
	if prefix != "" {
		out[prefix] = true
	}
}

// describedMember says whether name is described; an empty list or object is
// described by any of its members.
func describedMember(name string, described ...map[string]string) bool {
	for _, set := range described {
		for k := range set {
			if k == name || strings.HasPrefix(k, name+".") || strings.HasPrefix(k, name+"[]") {
				return true
			}
		}
	}
	return false
}

// seedAnswerRepo commits a.txt, so that query git answers with its history.
func seedAnswerRepo(t *testing.T) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "a.txt"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "seed"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// seedPastHistory answers query past in place of the service, every member set.
func seedPastHistory(t *testing.T) {
	t.Helper()
	saved := askPastService
	t.Cleanup(func() { askPastService = saved })
	askPastService = func(context.Context, servwire.Request) (*servwire.Answer, error) {
		now := time.Now().UTC()
		head := servwire.PastHead{From: now.Add(-time.Hour), To: now, AsOf: now, KeptFrom: now.Add(-time.Hour),
			Gaps: []servwire.PastGap{{From: now, To: now, Reason: "paused", Vol: "C:"}}, Damaged: 1, Matched: 1}
		code := uint32(1)
		entity := []servwire.LoadEntity{{PID: 1, Name: "a.exe"}}
		return &servwire.Answer{OK: true,
			PastProcesses: &servwire.PastProcesses{PastHead: head, Rows: []servwire.PastProcess{{PID: 2, Start: now, End: now,
				PPID: 1, PName: "p.exe", PStart: now, Name: "a.exe", Cmd: "a", Cut: true, Code: &code, State: servwire.ProcessEnded}}},
			PastLoad: &servwire.PastLoad{PastHead: head, StepSeconds: 60, MemTotal: 1, CommitLimit: 1,
				Steps: []servwire.LoadStep{{From: now, To: now, TopMemory: entity, TopCPU: entity}},
				Peak:  []servwire.LoadPeak{{PID: 1, Name: "a.exe"}}, Grew: []servwire.LoadGrowth{{PID: 1, Name: "a.exe"}}},
			PastFolders: &servwire.PastFolders{PastHead: head, Hidden: 1, Rows: []servwire.PastFolder{{Path: `C:\x`}}},
		}, nil
	}
}

// seedSizesLook keeps an empty earlier look, so that sizes answers with the
// growth members too.
func seedSizesLook(t *testing.T, root string) {
	t.Helper()
	state, err := statedir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	look := &sizehist.Look{Root: root, TakenAt: time.Now().Add(-time.Hour), Depth: sizehist.Depth}
	if err := sizehist.Save(sizehist.Dir(state, root, volumeSerialOf(root)), look); err != nil {
		t.Fatal(err)
	}
}

// seedAgentsAnswerEnv configures isolated agents activityRoots and messagesDir
// inside the test state directory and seeds one activity record, message, and
// open Q&A exchange.
func seedAgentsAnswerEnv(t *testing.T, dir string) string {
	t.Helper()
	pipePath, mutexName := newUniqueSessionTestPipe()
	oldFactory := agentsDeliverClientFactory
	t.Cleanup(func() { agentsDeliverClientFactory = oldFactory })
	noAutoStart := false
	agentsDeliverClientFactory = func() (*sessionhost.Client, error) {
		return sessionhost.NewClient(sessionhost.ClientOptions{
			PipePath:       pipePath,
			MutexName:      mutexName,
			AutoStart:      &noAutoStart,
			DialTimeout:    50 * time.Millisecond,
			RequestTimeout: 200 * time.Millisecond,
		})
	}
	state, err := statedir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "agents-root")
	msgDir := filepath.Join(dir, "agents-msgs")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": msgDir,
			"activityRoots": []map[string]string{
				{"project": "proj", "path": root},
			},
		},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, cliSettingsFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	writeAgentsTestProgress(t, root, "agent-1", "AgentOne", "cli", "T-1", "step", "run", "note", now)
	acfg, err := parseAgentsConfig(raw, filepath.Join(state, cliSettingsFileName))
	if err != nil {
		t.Fatal(err)
	}
	res := sendAgentMessageAt(acfg, agentSendRequest{
		Kind:      agentMsgKindInfo,
		ToAgent:   "recv-1",
		Sender:    agentIdentity{ID: "sender-1", Name: "SenderOne", Program: "cli", Project: "proj", Ticket: "T-1"},
		Text:      "seeded",
		Ticket:    "T-1",
		Paths:     []string{"a.txt"},
		MsgID:     "msg-seed-1",
		ExpiresAt: now.Add(time.Hour).Format(time.RFC3339Nano),
	}, now)
	if res.Status != agentsStatusOK {
		t.Fatalf("seed message failed: %+v", res)
	}
	_ = confirmAgentMessageAt(acfg, agentConfirmRequest{
		MsgID:    "msg-seed-1",
		Receiver: agentIdentity{ID: "other-1", Name: "OtherOne"},
		Note:     "seen",
	}, now)
	qaRes := askAgentQuestionAt(acfg, agentAskRequest{
		ToAgent:   "agent-ans",
		Ticket:    "T-1",
		Text:      "seeded question?",
		MaxRounds: 2,
		Sender:    agentIdentity{ID: "agent-ask", Name: "AskOne", Program: "cli", Project: "proj", Ticket: "T-1"},
	}, now)
	if qaRes.Status != agentsStatusOK || qaRes.Exchange == nil {
		t.Fatalf("seed exchange failed: %+v", qaRes)
	}
	return qaRes.Exchange.ID
}

// seedSessionAnswerEnv starts an isolated in-process session host with the
// helper worker profile, starts one session, and sends one message so all
// session answerFields cases return populated data.
func seedSessionAnswerEnv(t *testing.T, _ string) string {
	t.Helper()
	state, err := statedir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	prof := helperSessionProfileMap()
	prof["slots"] = []string{"agents"}
	memSample := sessionhost.OKMemorySample(8192*1024*1024, 16384*1024*1024)
	cpuSample := sessionhost.OKCPUSample(15.0, 25*time.Millisecond)
	env := startSessionCmdTestHostWithReaders(
		t,
		state,
		map[string]any{
			"enabled":         true,
			"maxSessions":     4,
			"maxDepth":        2,
			"minFreeMemoryMB": 512,
			"slots":           map[string]any{"agents": 2},
			"profiles": map[string]any{
				"worker": prof,
			},
		},
		func() sessionhost.MemorySample { return memSample },
		func(context.Context, time.Duration) sessionhost.CPUSample { return cpuSample },
	)
	oldMem, oldCPU, oldDevs := sessionSampleMemory, sessionSampleCPU, sessionCollectDevices
	sessionSampleMemory = func() sessionhost.MemorySample { return memSample }
	sessionSampleCPU = func(context.Context, time.Duration) sessionhost.CPUSample { return cpuSample }
	ageSec := int64(5)
	sessionCollectDevices = func(context.Context, DevicesSnapshotOptions) (DevicesSnapshot, error) {
		return DevicesSnapshot{
			LeasesStatus: devicesLeasesStatusOK,
			ADBStatus:    devicesADBStatusOK,
			ProbeCached:  false,
			ProbeAgeMs:   0,
			CheckedAt:    "2026-12-29T08:00:00Z",
			Devices: []DeviceStatus{
				{
					Name:            "seed-phone",
					Kind:            remoteHostKindAndroid,
					Configured:      true,
					Serial:          "emulator-5554",
					AVD:             "seed_avd",
					Model:           "Pixel",
					Product:         "sdk",
					LeaseKey:        "emulator-5554",
					Connected:       true,
					ConnectionState: devicesConnConnected,
					CheckedAt:       "2026-12-29T08:00:00Z",
					ProbeAgeMs:      0,
					ProbeCached:     false,
					Use:             devicesUseInUse,
					Lease: &deviceLease{
						ID:                     "emulator-5554",
						SessionID:              "sess-seed",
						Holder:                 "seed-holder",
						Project:                "demo",
						Host:                   "local",
						PID:                    1234,
						Reason:                 "seed-test",
						ClaimedAt:              "2026-12-29T07:59:00Z",
						LastSeenAt:             "2026-12-29T08:00:00Z",
						LastActivityAt:         "2026-12-29T08:00:00Z",
						LastActivityAgeSeconds: &ageSec,
						OwnerProcessAlive:      devicesOwnerAliveYes,
					},
				},
			},
		}, nil
	}
	client, err := sessionNewClient()
	if err != nil {
		t.Fatal(err)
	}
	info, err := client.Start(context.Background(), sessionhost.StartRequest{
		Profile: "worker",
		Title:   "seeded",
		Model:   "helper-v1",
		AgentID: "seed-agent",
		Project: "seed-proj",
		Ticket:  "T-SEED",
	}, "seed-user", sessionhost.SenderRoleOwner)
	if err != nil {
		t.Fatalf("seed session start failed: %v", err)
	}
	if _, err := client.Message(context.Background(), info.ID, "seed-user", sessionhost.SenderRoleOwner, "seed-msg"); err != nil {
		t.Fatalf("seed session message failed: %v", err)
	}
	t.Cleanup(func() {
		sessionSampleMemory = oldMem
		sessionSampleCPU = oldCPU
		sessionCollectDevices = oldDevs
		_, _ = client.Stop(context.Background(), info.ID, 200*time.Millisecond)
		env.stopHost()
	})
	return info.ID
}

// seedDevicesAnswerEnv stubs device discovery and lease reading so the
// devices answerFields case runs fast without calling adb or ssh.
func seedDevicesAnswerEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SZA_AGENT_ID", "")
	t.Setenv("FILEDO_DEVICE_HOLDER", "")
	oldCfg, oldAgents, oldLeases, oldSSH := devicesLoadConfigFn, devicesLoadAgentsConfigFn, devicesLoadLeasesFn, devicesSSHProbeFn
	oldStoreNow, oldStoreProbe := devicesLeaseStoreNowFn, devicesLeaseStoreProbeProcessFn
	t.Cleanup(func() {
		devicesLoadConfigFn = oldCfg
		devicesLoadAgentsConfigFn = oldAgents
		devicesLoadLeasesFn = oldLeases
		devicesSSHProbeFn = oldSSH
		devicesLeaseStoreNowFn = oldStoreNow
		devicesLeaseStoreProbeProcessFn = oldStoreProbe
	})
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	leasesDir := t.TempDir()
	devicesLeaseStoreNowFn = func() time.Time { return now }
	devicesLeaseStoreProbeProcessFn = func(pid int) (deviceLeaseProcessProbe, error) {
		if pid == 999999 {
			return deviceLeaseProcessProbe{Running: false}, nil
		}
		return deviceLeaseProcessProbe{
			Running:    true,
			HasStart:   true,
			StartedAt:  now.Add(-5 * time.Minute),
			StartTicks: 123456,
		}, nil
	}
	writeLease := func(file string, payload map[string]any) {
		raw, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(leasesDir, file), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeLease("node_seed-busy.json", map[string]any{
		"schema":             1,
		"id":                 "node:seed-busy",
		"sessionId":          "sess-other",
		"holder":             "other-h",
		"project":            "demo",
		"host":               "local",
		"reason":             "busy-seed",
		"claimedAt":          now.Add(-2 * time.Minute).UnixMilli(),
		"lastSeenAt":         now.Add(-30 * time.Second).UnixMilli(),
		"ownerPid":           4242,
		"ownerPidStartTicks": 123456,
	})
	writeLease("node_seed-own.json", map[string]any{
		"schema":             1,
		"id":                 "node:seed-own",
		"sessionId":          "sess-seed",
		"holder":             "",
		"project":            "demo",
		"host":               "local",
		"reason":             "own-seed",
		"claimedAt":          now.Add(-2 * time.Minute).UnixMilli(),
		"lastSeenAt":         now.Add(-60 * time.Second).UnixMilli(),
		"ownerPid":           4242,
		"ownerPidStartTicks": 123456,
	})
	writeLease("node_seed-dead.json", map[string]any{
		"schema":             1,
		"id":                 "node:seed-dead",
		"sessionId":          "sess-dead",
		"holder":             "",
		"claimedAt":          now.Add(-2 * time.Minute).UnixMilli(),
		"lastSeenAt":         now.Add(-60 * time.Second).UnixMilli(),
		"ownerPid":           999999,
		"ownerPidStartTicks": 111,
	})
	writeLease("node_seed-unknown.json", map[string]any{
		"schema": 99,
		"id":     "node:seed-unknown",
	})
	ageSec := int64(5)
	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		dcfg := defaultRemoteDevicesConfig().withLeaseDefaults()
		dcfg.LeasesDir = leasesDir
		dcfg.ProbeTimeoutMs = 500
		dcfg.CacheTTLSeconds = 0
		return remoteHostsConfig{
			Hosts: []remoteHost{
				{Name: "seed-box", Kind: remoteHostKindWindows, SSH: "user@seed-box", LeaseKey: "node:seed-box"},
			},
			Devices: dcfg,
		}, nil
	}
	devicesLoadAgentsConfigFn = func() (agentsConfig, error) {
		return defaultAgentsConfig(""), nil
	}
	devicesSSHProbeFn = func(context.Context, remoteHost, time.Duration) (bool, string) {
		return true, devicesConnConnected
	}
	devicesLoadLeasesFn = func(string) deviceLeaseStore {
		return deviceLeaseStore{
			Status: devicesLeasesStatusOK,
			ByID: map[string]deviceLease{
				"node:seed-box": {
					ID:                     "node:seed-box",
					SessionID:              "sess-seed",
					Holder:                 "seed-holder",
					Project:                "demo",
					Host:                   "local",
					PID:                    1234,
					Reason:                 "seed-test",
					ClaimedAt:              "2026-12-29T07:59:00Z",
					LastSeenAt:             "2026-12-29T08:00:00Z",
					LastActivityAt:         "2026-12-29T08:00:00Z",
					LastActivityAgeSeconds: &ageSec,
					OwnerProcessAlive:      devicesOwnerAliveYes,
				},
			},
		}
	}
}

// seedShellAnswerEnv stubs every shellops seam of the shell verbs, with every
// member of each result set, the optional ones too.
func seedShellAnswerEnv(t *testing.T) {
	t.Helper()
	savedOpen, savedReveal, savedHandler := shellOpenFn, shellRevealFn, shellQueryHandlerFn
	savedRead, savedCreate, savedUpdate := shellReadShortcutFn, shellCreateShortcutFn, shellUpdateShortcutFn
	savedList, savedRestore, savedEmpty := shellListRecycleBinFn, shellRestoreRecycleItemFn, shellEmptyRecycleBinFn
	savedDrives, savedConnect, savedDisconnect := shellListMappedDrivesFn, shellConnectDriveFn, shellDisconnectDriveFn
	savedClipRead, savedClipWrite, savedClipClear := shellReadClipboardFn, shellWriteClipboardFn, shellClearClipboardFn
	t.Cleanup(func() {
		shellOpenFn, shellRevealFn, shellQueryHandlerFn = savedOpen, savedReveal, savedHandler
		shellReadShortcutFn, shellCreateShortcutFn, shellUpdateShortcutFn = savedRead, savedCreate, savedUpdate
		shellListRecycleBinFn, shellRestoreRecycleItemFn, shellEmptyRecycleBinFn = savedList, savedRestore, savedEmpty
		shellListMappedDrivesFn, shellConnectDriveFn, shellDisconnectDriveFn = savedDrives, savedConnect, savedDisconnect
		shellReadClipboardFn, shellWriteClipboardFn, shellClearClipboardFn = savedClipRead, savedClipWrite, savedClipClear
	})

	session := shellops.SessionStatus{SessionID: 1, ActiveConsoleSessionID: 1, InteractiveDesktop: true, HeadlessWarning: "demo"}
	shortcut := shellops.ShortcutInfo{Path: "app.lnk", TargetPath: "a.txt", Arguments: "-x", WorkingDir: "src", Description: "demo", IconPath: "a.ico", IconIndex: 1, WindowStyle: "normal", ShowCmd: 1, Summary: "demo"}
	written := shellops.ShortcutResult{ShortcutInfo: shortcut, Written: true, Overwrote: true, ChangedFields: []string{"description"}}
	item := shellops.RecycleItem{ID: "demo-id", OriginalPath: `C:\demo\a.txt`, SizeBytes: 3, DeletedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), VolumeRoot: `C:\`, PayloadExists: true, InfoVersion: 2}

	shellOpenFn = func(req shellops.OpenRequest) (shellops.OpenResult, error) {
		return shellops.OpenResult{Target: req.Target, Resolved: req.Target, TargetKind: shellops.TargetKindFile, Verb: "open", Parameters: "-x", WorkingDir: "src", Launched: true, Session: session, CommandLine: "demo"}, nil
	}
	shellRevealFn = func(req shellops.RevealRequest) (shellops.RevealResult, error) {
		return shellops.RevealResult{Path: req.Path, Resolved: req.Path, RequestedApp: shellops.RevealAppAuto, UsedApp: shellops.RevealAppExplorer, Executable: "explorer.exe", Args: []string{"/select,"}, Launched: true, Session: session}, nil
	}
	shellQueryHandlerFn = func(req shellops.HandlerRequest) (shellops.HandlerResult, error) {
		return shellops.HandlerResult{Target: req.Target, QueryKey: req.Target, QueryKind: shellops.HandlerKindExtension, Verb: "open", FriendlyAppName: "Demo", Executable: "demo.exe", Command: "demo.exe %1", ProgID: "demo.file", ReadOnly: true}, nil
	}
	shellReadShortcutFn = func(string) (shellops.ShortcutInfo, error) { return shortcut, nil }
	shellCreateShortcutFn = func(shellops.CreateShortcutRequest) (shellops.ShortcutResult, error) { return written, nil }
	shellUpdateShortcutFn = func(shellops.UpdateShortcutRequest) (shellops.ShortcutResult, error) { return written, nil }
	shellListRecycleBinFn = func(shellops.RecycleListRequest) (shellops.RecycleListResult, error) {
		return shellops.RecycleListResult{Items: []shellops.RecycleItem{item}, TotalCount: 1, TotalBytes: 3, Drive: "C:"}, nil
	}
	shellRestoreRecycleItemFn = func(shellops.RecycleRestoreRequest) (shellops.RecycleRestoreResult, error) {
		return shellops.RecycleRestoreResult{Item: item, DestinationPath: item.OriginalPath, Restored: true, CreatedParents: true, InfoRemoved: true}, nil
	}
	shellEmptyRecycleBinFn = func(shellops.RecycleEmptyRequest) (shellops.RecycleEmptyResult, error) {
		return shellops.RecycleEmptyResult{Drive: "C:", ItemCount: 1, TotalBytes: 3, Emptied: true}, nil
	}
	shellListMappedDrivesFn = func() ([]shellops.MappedDrive, error) {
		return []shellops.MappedDrive{{Drive: "Z:", Remote: `\\server\share`, Provider: "demo", Scope: shellops.MappedScopeConnected, Persistent: true}}, nil
	}
	shellConnectDriveFn = func(req shellops.ConnectDriveRequest) (shellops.ConnectDriveResult, error) {
		return shellops.ConnectDriveResult{Drive: "Z:", Remote: req.Remote, Persistent: true, Connected: true, Summary: "demo"}, nil
	}
	shellDisconnectDriveFn = func(req shellops.DisconnectDriveRequest) (shellops.DisconnectDriveResult, error) {
		return shellops.DisconnectDriveResult{Target: req.Target, Names: []string{req.Target}, Disconnected: true, Summary: "demo"}, nil
	}
	shellReadClipboardFn = func(shellops.ClipboardReadRequest) (shellops.ClipboardReadResult, error) {
		return shellops.ClipboardReadResult{Format: shellops.ClipboardFormatText, Text: "demo", Files: []string{"a.txt"}, ByteCount: 4, FileCount: 1, MaxBytes: 1024, MaxFiles: 10, SecretMode: shellops.SecretModeMask, SecretWarning: true, SecretCategory: "demo", SecretCategories: []string{"demo"}, Masked: true, OpenAttempts: 1}, nil
	}
	shellWriteClipboardFn = func(shellops.ClipboardWriteRequest) (shellops.ClipboardWriteResult, error) {
		return shellops.ClipboardWriteResult{Format: shellops.ClipboardFormatText, ByteCount: 4, MaxBytes: 1024, MaxFiles: 10, SecretMode: shellops.SecretModeRefuse, SecretWarning: true, SecretCategory: "demo", SecretCategories: []string{"demo"}, Private: true, PrivacyFormats: []string{"demo"}, Written: true, OpenAttempts: 1}, nil
	}
	shellClearClipboardFn = func(shellops.ClipboardClearRequest) (shellops.ClipboardClearResult, error) {
		return shellops.ClipboardClearResult{Cleared: true, OpenAttempts: 1}, nil
	}
}

// seedPrivAnswerEnv stubs askIndexService so all priv answerFields cases run
// without requiring the live FileDO background service.
func seedPrivAnswerEnv(t *testing.T) {
	t.Helper()
	saved := askIndexService
	t.Cleanup(func() { askIndexService = saved })
	refused := func(cat privops.Category) *servwire.Answer {
		return &servwire.Answer{
			OK:      false,
			Refusal: servwire.RefusalSwitchedOff,
			PrivRefusal: &privops.RefusalError{
				Code:       servwire.RefusalSwitchedOff,
				Category:   cat,
				SwitchName: "CategoryServices",
				SwitchPath: `HKLM\Software\FileDO\PrivilegedOps\Users\S-1-5-21-1-2-3-1001`,
				Detail:     "switched off",
			},
		}
	}
	statusCalls := 0
	askIndexService = func(_ context.Context, req servwire.Request) (*servwire.Answer, error) {
		switch req.Op {
		case servwire.OpPrivStatus:
			statusCalls++
			if statusCalls > 1 {
				return refused(privops.CategoryServices), nil
			}
			return &servwire.Answer{
				OK: true,
				PrivStatus: &privops.StatusResult{
					MasterNoAdmin: false,
					CallerSID:     "S-1-5-21-1-2-3-1001",
					Categories: map[privops.Category]bool{
						privops.CategoryServices:    true,
						privops.CategoryEnv:         true,
						privops.CategoryFirewall:    true,
						privops.CategoryHosts:       true,
						privops.CategoryInstaller:   true,
						privops.CategoryElevatedRun: true,
					},
					ElevatedAllowList: []privops.ElevatedAllowEntry{
						{
							Name:           "demo-tool",
							Program:        `C:\temp\tool.exe`,
							SHA256:         strings.Repeat("c", 64),
							AllowArgs:      true,
							Folders:        []string{`C:\work`},
							TimeoutSeconds: 60,
						},
					},
				},
			}, nil
		case servwire.OpPrivService:
			if req.PrivService.Name == "RefusedSvc" {
				return refused(privops.CategoryServices), nil
			}
			return &servwire.Answer{
				OK: true,
				PrivService: &privops.ServiceResult{
					Action:       req.PrivService.Action,
					Name:         req.PrivService.Name,
					PreviousMode: "automatic",
					Mode:         "manual",
					State:        "running",
					RollbackID:   "snap-svc-1",
				},
			}, nil
		case servwire.OpPrivEnv:
			if req.PrivEnv.Name == "REFUSED_VAR" {
				return refused(privops.CategoryEnv), nil
			}
			return &servwire.Answer{
				OK: true,
				PrivEnv: &privops.EnvResult{
					Action:     req.PrivEnv.Action,
					Name:       req.PrivEnv.Name,
					Existed:    true,
					RollbackID: "snap-env-1",
				},
			}, nil
		case servwire.OpPrivFirewall:
			if req.PrivFirewall.Name == "refused-rule" {
				return refused(privops.CategoryFirewall), nil
			}
			if req.PrivFirewall.Action == "list" {
				return &servwire.Answer{
					OK: true,
					PrivFirewall: &privops.FirewallResult{
						Action: "list",
						Rules: []privops.FirewallRule{
							{
								Name:        "FileDO-demo-rule",
								ShortName:   "demo-rule",
								Direction:   "in",
								Action:      "allow",
								Protocol:    "tcp",
								LocalPorts:  "8080",
								RemotePorts: "any",
								Program:     `C:\temp\app.exe`,
								Profile:     "private",
								Group:       "FileDO",
								Owned:       true,
							},
						},
					},
				}, nil
			}
			return &servwire.Answer{
				OK: true,
				PrivFirewall: &privops.FirewallResult{
					Action: req.PrivFirewall.Action,
					Name:   req.PrivFirewall.Name,
				},
			}, nil
		case servwire.OpPrivHosts:
			if req.PrivHosts.BlockID == "refused-block" {
				return refused(privops.CategoryHosts), nil
			}
			return &servwire.Answer{
				OK: true,
				PrivHosts: &privops.HostsResult{
					Action:     req.PrivHosts.Action,
					BlockID:    req.PrivHosts.BlockID,
					Entries:    1,
					RollbackID: "snap-hosts-1",
				},
			}, nil
		case servwire.OpPrivInstaller:
			if strings.Contains(req.PrivInstaller.Path, "refused") {
				return refused(privops.CategoryInstaller), nil
			}
			return &servwire.Answer{
				OK: true,
				PrivInstaller: &privops.InstallerResult{
					Path:      req.PrivInstaller.Path,
					SHA256:    req.PrivInstaller.SHA256,
					ExitCode:  0,
					TimedOut:  false,
					Stdout:    "ok",
					Stderr:    "",
					Truncated: false,
				},
			}, nil
		case servwire.OpPrivElevatedRun:
			if strings.Contains(req.PrivElevatedRun.Program, "refused") {
				return refused(privops.CategoryElevatedRun), nil
			}
			return &servwire.Answer{
				OK: true,
				PrivElevatedRun: &privops.ElevatedRunResult{
					MatchedName: "demo-tool",
					Program:     req.PrivElevatedRun.Program,
					SHA256:      strings.Repeat("c", 64),
					ExitCode:    0,
					TimedOut:    false,
					Stdout:      "ok",
					Stderr:      "",
					Truncated:   false,
				},
			}, nil
		case servwire.OpPrivRollback:
			if req.PrivRollback.SnapshotID == "snap-refused" {
				return refused(privops.CategoryServices), nil
			}
			if req.PrivRollback.Action == "list" {
				return &servwire.Answer{
					OK: true,
					PrivRollback: &privops.RollbackResult{
						Action: "list",
						Snapshots: []privops.RollbackInfo{
							{
								ID:         "snap-1",
								CreatedAt:  "2026-12-29T08:00:00Z",
								Category:   privops.CategoryServices,
								Action:     "set-startup",
								Target:     "Spooler",
								Restored:   true,
								RestoredAt: "2026-12-29T08:05:00Z",
							},
						},
					},
				}, nil
			}
			return &servwire.Answer{
				OK: true,
				PrivRollback: &privops.RollbackResult{
					Action: "restore",
					Restored: &privops.RollbackRecord{
						ID:       req.PrivRollback.SnapshotID,
						Category: privops.CategoryServices,
						Action:   "set-startup",
						Target:   "Spooler",
						Restored: true,
					},
				},
			}, nil
		default:
			return nil, context.Canceled
		}
	}
}

func TestAnswerFieldsAreDescribed(t *testing.T) {
	raw, err := os.ReadFile("../../catalog/commands.json")
	if err != nil {
		t.Fatal(err)
	}
	var cat struct {
		AnswerFields map[string]answerFieldSet `json:"answerFields"`
	}
	if err := json.Unmarshal(raw, &cat); err != nil {
		t.Fatal(err)
	}
	common := cat.AnswerFields["common"]
	for name := range cat.AnswerFields {
		if name != "common" && !answerFieldSourceOnly[name] && len(answerFieldCases[name]) == 0 {
			t.Errorf("%s has a field list and no test case", name)
		}
	}
	for command, runs := range answerFieldCases {
		own, ok := cat.AnswerFields[command]
		if !ok {
			t.Errorf("%s has no answerFields in the catalog", command)
			continue
		}
		if own.SameAs != "" {
			own = cat.AnswerFields[own.SameAs]
		}
		t.Run(command, func(t *testing.T) {
			dir := manyIsolate(t)
			web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("body"))
			}))
			defer web.Close()
			t.Setenv("FD_ANSWER_PW", "answer-fields-pw")
			t.Setenv("FD_ANSWER_PW2", "answer-fields-pw-2")
			for path, body := range map[string]string{"a.txt": "one\r\ntwo\n", "bad.txt": "text \xff here\n", "src/b.txt": "b\n", "src/c.tmp": "c", "ok.lst": "mkdir f1\n", "bad.lst": "mkdir f2\ncopy absent.txt f3\n", "src2/d.txt": "d", "items.txt": "src\\b.txt\nabsent.txt\n", "t.csv": "a,b\n1,2\n", "ragged.csv": "a,b\n1\n", "w.jsonl": "{\"path\":\"w1.txt\",\"text\":\"x\"}\n", "j.jsonl": "{\"a\":1}\n{\n", "i.ini": "[s]\nk=v\n", "c.json": "{\"a\": 1}\n", "old.txt": "one", "new.txt": "1", "dups/one.txt": "same bytes", "dups/two.txt": "same bytes", "pics/p.jpg": "\xff\xd8\xff\xe0 picture \xff\xd9"} {
				full := filepath.Join(dir, filepath.FromSlash(path))
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				manyWrite(t, full, body)
			}
			if err := os.Mkdir(filepath.Join(dir, "hollow"), 0o755); err != nil {
				t.Fatal(err)
			}
			switch command {
			case "query git":
				seedAnswerRepo(t)
			case "query past":
				seedPastHistory(t)
			}
			if command == "sizes" {
				seedSizesLook(t, dir)
			}
			seededExchangeID := ""
			if strings.HasPrefix(command, "agents ") {
				seededExchangeID = seedAgentsAnswerEnv(t, dir)
			}
			seededSessionID := ""
			if strings.HasPrefix(command, "session ") {
				seededSessionID = seedSessionAnswerEnv(t, dir)
			}
			if command == "devices" || strings.HasPrefix(command, "devices ") {
				seedDevicesAnswerEnv(t)
			}
			if strings.HasPrefix(command, "priv ") {
				seedPrivAnswerEnv(t)
			}
			if strings.HasPrefix(command, "shell ") {
				seedShellAnswerEnv(t)
			}
			for _, args := range answerFieldSetups[command] {
				manyDispatch(t, args...)
			}
			for _, args := range runs {
				args = slices.Clone(args)
				if at := slices.Index(args, "SELF"); at >= 0 {
					args[at] = strconv.Itoa(os.Getpid())
				}
				if at := slices.Index(args, "URL"); at >= 0 {
					args[at] = web.URL + "/f.txt"
				}
				if at := slices.Index(args, "SESS_ID"); at >= 0 {
					args[at] = seededSessionID
				}
				if at := slices.Index(args, "EXCHANGE_ID"); at >= 0 {
					args[at] = seededExchangeID
				}
				ans, _ := manyDispatch(t, args...)
				encoded, err := json.Marshal(ans.Items)
				if err != nil {
					t.Fatal(err)
				}
				var items []interface{}
				if err := json.Unmarshal(encoded, &items); err != nil {
					t.Fatal(err)
				}
				got := map[string]bool{}
				answerMembers("numbers", map[string]interface{}(ans.Numbers), got)
				answerMembers("data", map[string]interface{}(ans.Data), got)
				answerMembers("items", items, got)
				delete(got, "numbers")
				delete(got, "data")
				delete(got, "items")
				if len(ans.Numbers)+len(ans.Data) == 0 {
					t.Errorf("%v: no numbers and no data (exit %d, %s)", args, ans.ExitCode, ans.Message)
				}
				var unknown []string
				for full := range got {
					for _, at := range own.Recursive {
						node, list := "data."+at+"[].", "data."+at[:strings.LastIndex(at, ".")+1]
						for strings.HasPrefix(full, node) {
							full = list + strings.TrimPrefix(full, node)
						}
					}
					known := false
					if name, ok := strings.CutPrefix(full, "numbers."); ok {
						known = describedMember(name, own.Numbers, common.Numbers)
					} else if name, ok := strings.CutPrefix(full, "items[]."); ok {
						known = describedMember(name, own.Items, common.Items)
					} else if name, ok := strings.CutPrefix(full, "data."); ok {
						known = describedMember(name, own.Data, common.Data)
						for _, at := range own.RepeatedIn {
							if rest, ok := strings.CutPrefix(name, at+"."); ok && !known {
								known = describedMember(rest, own.Data, common.Data)
							}
						}
					}
					for _, at := range own.Open {
						if name, ok := strings.CutPrefix(full, "data."+at); ok && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "[].")) {
							known = true
						}
					}
					if !known {
						unknown = append(unknown, full)
					}
				}
				if len(unknown) > 0 {
					slices.Sort(unknown)
					t.Errorf("%v: not described in catalog answerFields: %s", args, strings.Join(unknown, ", "))
				}
			}
		})
	}
}

// TestEveryConsoleCommandHasAnswerFields holds the whole list: every command of
// filedo.exe has its own entry in answerFields, or one with sameAs. The app.*
// commands answer in the app-command envelope and are not console commands.
func TestEveryConsoleCommandHasAnswerFields(t *testing.T) {
	raw, err := os.ReadFile("../../catalog/commands.json")
	if err != nil {
		t.Fatal(err)
	}
	var cat struct {
		AnswerFields map[string]answerFieldSet `json:"answerFields"`
		Commands     []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Exe  string `json:"exe"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(raw, &cat); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, c := range cat.Commands {
		if c.Exe != "filedo.exe" || strings.HasPrefix(c.ID, "app.") {
			continue
		}
		checked++
		own, ok := cat.AnswerFields[c.Name]
		if !ok {
			t.Errorf("%s has neither an answerFields entry nor sameAs", c.Name)
		} else if _, found := cat.AnswerFields[own.SameAs]; own.SameAs != "" && !found {
			t.Errorf("%s is sameAs %q, which has no entry", c.Name, own.SameAs)
		}
	}
	if checked == 0 {
		t.Error("the catalog has no console command")
	}
}
