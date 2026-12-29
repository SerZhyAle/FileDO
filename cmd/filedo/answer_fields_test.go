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

	"filedo/servwire"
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
		{"write-text", "--writes-from", "w.jsonl"},
	},
	"find-text": {
		{"find-text", "src", "--pattern", "b", "--context", "1", "--list-out", "found.txt"},
		{"find-text", "src", "--pattern", "b", "--pattern", "c", "--context", "1"},
		{"find-text", "src", "--pattern", "b", "--files-only"},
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
	"query drives":  {{"query", "drives"}},
	"query devices": {{"query", "devices"}},
	"query git":     {{"query", "git", "a.txt"}},
	"power": {{"power", "status"}},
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
