package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestHelpCatalog_AllCommandsRender(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatalf("loadHelpCatalog failed: %v", err)
	}
	if len(cat.Commands) < 100 {
		t.Fatalf("expected at least 100 commands in catalog, got %d", len(cat.Commands))
	}
	for _, cmd := range cat.Commands {
		card, ok := renderHelpForQuery(strings.Fields(cmd.Name))
		if !ok {
			t.Fatalf("renderHelpForQuery(%q) returned false", cmd.Name)
		}
		for _, section := range []string{"SYNOPSIS:", "DESCRIPTION:", "APPLICABLE OBJECT KINDS:", "CAPABILITIES:", "SAFETY & REQUIREMENTS:"} {
			if !strings.Contains(card, section) {
				t.Errorf("%s help card missing section %s", cmd.Name, section)
			}
		}
	}
}

func TestHelpCatalog_SpecificCards(t *testing.T) {
	cases := []struct {
		query []string
		want  []string
	}{
		{
			query: []string{"backup"},
			want:  []string{"APPLICABLE OBJECT KINDS:", "Folder (folder)", "level", "0..9", "1..999", "Conflicts with: keep-days", "EXAMPLES:"},
		},
		{
			query: []string{"archive"},
			want:  []string{"File mask (mask)", "Conflicts with: del, permanent", "Confirmation word: WIPE", "EXIT CODES:"},
		},
		{
			query: []string{"select"},
			want:  []string{"--min-size", "--then", "archive|copy|move|delete|hash|replace-text"},
		},
		{
			query: []string{"vd", "mount"},
			want:  []string{"Virtual disk (.fdd)", "Requires Administrator", "EXAMPLES:"},
		},
		{
			query: []string{"offload"},
			want:  []string{"--strategy", "auto|balanced|fast|sync|max|safe|rescue", "--reclaim"},
		},
		{
			query: []string{"apply"},
			want:  []string{"List or plan file (list-file)", "--dry-run"},
		},
		{
			query: []string{"receipt", "verify"},
			want:  []string{"--check-files", "--background"},
		},
		{
			query: []string{"check-duplicates"},
			want:  []string{"old, new, abc, xyz", "from list", "archive-del"},
		},
		{
			query: []string{"status"},
			want:  []string{"No target (none)", "EXIT CODES:"},
		},
	}
	for _, tc := range cases {
		card, ok := renderHelpForQuery(tc.query)
		if !ok {
			t.Fatalf("renderHelpForQuery(%v) returned false", tc.query)
		}
		for _, needle := range tc.want {
			if !strings.Contains(card, needle) {
				t.Errorf("help(%v) missing %q\n%s", tc.query, needle, card)
			}
		}
	}
}

func TestHelpCatalog_AliasesFamiliesAndTargetFirst(t *testing.T) {
	for _, tc := range []struct {
		query []string
		want  string
	}{
		{[]string{"cp"}, "FileDO - copy"},
		{[]string{"cd"}, "FileDO - check-duplicates"},
		{[]string{"pack"}, "FileDO - archive"},
		{[]string{"receipt"}, "FileDO - receipt verify"},
		{[]string{"mount"}, "FileDO - vd mount"},
		{[]string{"D:", "speed"}, "FileDO - speed"},
		{[]string{"device", "D:", "test"}, "FileDO - test"},
		{[]string{"work.fdd", "mount"}, "FileDO - vd mount"},
		{[]string{"vd"}, "FileDO - vd commands"},
		{[]string{"query"}, "FileDO - query commands"},
	} {
		out, ok := renderHelpForQuery(tc.query)
		if !ok {
			t.Fatalf("renderHelpForQuery(%v) failed", tc.query)
		}
		if !strings.Contains(out, tc.want) {
			t.Errorf("renderHelpForQuery(%v) missing %q", tc.query, tc.want)
		}
	}
	if _, ok := renderHelpForQuery([]string{"definitely-not-a-command"}); ok {
		t.Fatal("expected unknown command lookup to fail")
	}
}

func TestHelpCatalog_ExtractCommandHelpQuery(t *testing.T) {
	if q, ok := extractCommandHelpQuery([]string{"backup", "--help"}); !ok || strings.Join(q, " ") != "backup" {
		t.Fatalf("got (%v, %v), want ([backup], true)", q, ok)
	}
	if q, ok := extractCommandHelpQuery([]string{"vd", "mount", "-?"}); !ok || strings.Join(q, " ") != "vd mount" {
		t.Fatalf("got (%v, %v), want ([vd mount], true)", q, ok)
	}
	if q, ok := extractCommandHelpQuery([]string{"replace-text", "a.txt", "--old", "--help", "--new", "x"}); ok {
		t.Fatalf("mid-command value --help should not trigger help, got %v", q)
	}
	if q, ok := extractCommandHelpQuery([]string{"list", "dir", "--", "--help"}); ok {
		t.Fatalf("--help after -- should not trigger help, got %v", q)
	}
	if q, ok := extractCommandHelpQuery([]string{"--help"}); ok {
		t.Fatalf("standalone --help should go through isHelpWord, got %v", q)
	}
	// FILEDO-1271: the target, the values and nohist do not hide the command.
	for line, want := range map[string]string{
		"copy a b --help":                 "copy",
		"copy a b --help nohist":          "copy",
		"hash list --help":                "hash",
		"C: speed 100 --help":             "speed",
		"D:\\x cd del --help":             "cd",
		"query past processes --help":     "query past",
		"vd status x.fdd --help":          "vd status",
		"backup set add x --help":         "backup set",
		"wipe D:\\x --yes --help":         "wipe",
		"nonsense thing --help":           "nonsense thing",
		"find-text f --pattern --help":    "",
		"run --timeout 5s -- prog --help": "",
	} {
		q, _ := extractCommandHelpQuery(strings.Fields(line))
		if strings.Join(q, " ") != want {
			t.Errorf("%q asks for the help of %q, want %q", line, strings.Join(q, " "), want)
		}
	}
}

func TestHelpCatalog_ShortAndFullUsageContracts(t *testing.T) {
	if strings.Contains(shortUsage, "%!") {
		t.Fatalf("shortUsage contains fmt formatting error: %s", shortUsage)
	}
	for _, needle := range []string{
		"MAIN OPERATIONS:", "COPY MODES:", "Virtual disks:",
		"archive", "offload", "mirror", "select", "chain", "apply", "receipt",
		"list", "sizes", "hash",
	} {
		if !strings.Contains(shortUsage, needle) {
			t.Errorf("shortUsage missing %q", needle)
		}
	}
	full := fullUsageText()
	for _, needle := range []string{
		"DEVICE OPERATIONS", "VIRTUAL DISKS", "use 'filedo hash'", "use 'filedo rehash'",
		"-y (or --yes)",
	} {
		if !strings.Contains(full, needle) {
			t.Errorf("fullUsageText() missing %q", needle)
		}
	}
}

// filedo -? (shortUsage) and filedo help (fullUsageText) must name every shared switch of the catalog,
// --events included, so neither text can lose a common switch silently.
func TestHelpCatalog_SharedSwitchesAgree(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatalf("loadHelpCatalog failed: %v", err)
	}
	full := fullUsageText()
	for _, so := range cat.SharedOptions {
		if !strings.Contains(shortUsage, so.Spelling) {
			t.Errorf("filedo -? does not list shared switch %q", so.Spelling)
		}
		if !strings.Contains(full, so.Spelling) {
			t.Errorf("filedo help does not list shared switch %q", so.Spelling)
		}
	}
	if !strings.Contains(shortUsage, "--events") || !strings.Contains(full, "--events") {
		t.Errorf("--events must be listed by both filedo -? and filedo help")
	}
}

// FILEDO-1319: every supervised command (everything that reaches InitEventManager in main.go)
// references the shared option "events", so `filedo help <command>` and its JSON card list --events.
// Non-supervised commands (app, developer, mcp, can, copies) exit before InitEventManager and do not.
func TestHelpCatalog_EventsSharedOptionRefs(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatalf("loadHelpCatalog failed: %v", err)
	}
	nonSupervised := map[string]bool{
		"can":          true,
		"copies":       true,
		"mcp":          true,
		"engine serve": true,
	}
	var supervisedCount, excludedCount int
	for _, cmd := range cat.Commands {
		wantEvents := cmd.Family != "app" && cmd.Family != "developer" && !nonSupervised[cmd.Name]
		hasEvents := false
		for _, ref := range cmd.SharedOptionRefs {
			if ref == "events" {
				hasEvents = true
				break
			}
		}
		if hasEvents != wantEvents {
			t.Errorf("%s (family=%s): sharedOptionRefs has events=%v, want %v", cmd.Name, cmd.Family, hasEvents, wantEvents)
		}
		if wantEvents {
			supervisedCount++
			card, ok := renderHelpForQuery(strings.Fields(cmd.Name))
			if !ok {
				t.Fatalf("renderHelpForQuery(%q) returned false", cmd.Name)
			}
			if !strings.Contains(card, "SHARED OPTIONS:") || !strings.Contains(card, "--events") {
				t.Errorf("%s help card must list --events under SHARED OPTIONS:\n%s", cmd.Name, card)
			}
		} else {
			excludedCount++
		}
	}
	if supervisedCount == 0 || excludedCount == 0 {
		t.Fatalf("unexpected command counts: supervised=%d excluded=%d", supervisedCount, excludedCount)
	}
}

// FILEDO-1839: every supervised command (everything that passes extractGlobalFlags and WatchStopFile in main.go)
// declares stop-file in sharedOptionRefs, --stop-file in the manifest's options[] (commands --json), and --stop-file
// in synopsis (WINDOWS-FILE-ENGINE rule 3). Non-supervised commands exit earlier and must not declare it.
func TestHelpCatalog_StopFileDeclared(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatalf("loadHelpCatalog failed: %v", err)
	}
	manifest, err := loadAppCmdManifest()
	if err != nil {
		t.Fatalf("loadAppCmdManifest failed: %v", err)
	}
	manifestOps := make(map[string]appCmdFamilyOp)
	for _, fam := range manifest.Families {
		for _, op := range fam.Operations {
			manifestOps[op.Name] = op
		}
	}
	nonSupervised := map[string]bool{
		"can":          true,
		"copies":       true,
		"mcp":          true,
		"engine serve": true,
	}
	keyOps := map[string]bool{
		"archive":         false,
		"archive list":    false,
		"archive extract": false,
		"hash":            false,
		"copy":            false,
		"move":            false,
		"delete":          false,
	}
	var supervisedCount, excludedCount int
	for _, cmd := range cat.Commands {
		wantStop := cmd.Family != "app" && cmd.Family != "developer" && !nonSupervised[cmd.Name]
		hasShared := false
		for _, ref := range cmd.SharedOptionRefs {
			if ref == "stop-file" {
				hasShared = true
				break
			}
		}
		if hasShared != wantStop {
			t.Errorf("%s (family=%s): sharedOptionRefs has stop-file=%v, want %v", cmd.Name, cmd.Family, hasShared, wantStop)
		}
		if wantStop {
			supervisedCount++
			card, ok := renderHelpForQuery(strings.Fields(cmd.Name))
			if !ok {
				t.Fatalf("renderHelpForQuery(%q) returned false", cmd.Name)
			}
			if !strings.Contains(card, "SHARED OPTIONS:") || !strings.Contains(card, "--stop-file") {
				t.Errorf("%s help card must list --stop-file under SHARED OPTIONS:\n%s", cmd.Name, card)
			}
			op, ok := manifestOps[cmd.Name]
			if !ok {
				t.Errorf("%s missing from manifest families[].operations[]", cmd.Name)
				continue
			}
			hasOpt := false
			for _, opt := range op.Options {
				if opt == "--stop-file" {
					hasOpt = true
					break
				}
			}
			if !hasOpt {
				t.Errorf("%s: manifest options[] missing --stop-file", cmd.Name)
			}
			if !strings.Contains(op.Synopsis, "--stop-file") {
				t.Errorf("%s: manifest synopsis missing --stop-file", cmd.Name)
			}
			if _, tracked := keyOps[cmd.Name]; tracked {
				keyOps[cmd.Name] = true
			}
		} else {
			excludedCount++
			if op, ok := manifestOps[cmd.Name]; ok {
				for _, opt := range op.Options {
					if opt == "--stop-file" {
						t.Errorf("non-supervised %s must not list --stop-file in manifest options[]", cmd.Name)
					}
				}
				if strings.Contains(op.Synopsis, "--stop-file") {
					t.Errorf("non-supervised %s must not list --stop-file in manifest synopsis", cmd.Name)
				}
			}
		}
	}
	if supervisedCount == 0 || excludedCount == 0 {
		t.Fatalf("unexpected command counts: supervised=%d excluded=%d", supervisedCount, excludedCount)
	}
	for name, seen := range keyOps {
		if !seen {
			t.Errorf("key operation %q was not checked", name)
		}
	}
}

func TestHelpCatalog_CapabilityTablesMatchCatalog(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatalf("loadHelpCatalog failed: %v", err)
	}
	for _, cmd := range cat.Commands {
		rm := runModeCapsFor(cmd.Name)
		if rm.Turbo != cmd.Capabilities.RunModes.Turbo ||
			rm.Background != cmd.Capabilities.RunModes.Background ||
			rm.Verified != cmd.Capabilities.RunModes.Verified {
			t.Errorf("runModeCapsFor(%q) = (%v,%v,%v), catalog = (%v,%v,%v)",
				cmd.Name, rm.Turbo, rm.Background, rm.Verified,
				cmd.Capabilities.RunModes.Turbo, cmd.Capabilities.RunModes.Background, cmd.Capabilities.RunModes.Verified)
		}
		gf, gb, gd := guardrailSupport(cmd.Name)
		if gf != cmd.Capabilities.Guardrails.MaxFiles ||
			gb != cmd.Capabilities.Guardrails.MaxBytes ||
			gd != cmd.Capabilities.Guardrails.MaxDuration {
			t.Errorf("guardrailSupport(%q) = (%v,%v,%v), catalog = (%v,%v,%v)",
				cmd.Name, gf, gb, gd,
				cmd.Capabilities.Guardrails.MaxFiles, cmd.Capabilities.Guardrails.MaxBytes, cmd.Capabilities.Guardrails.MaxDuration)
		}
	}
}

func TestHelpCatalog_DispatchHelpAndUnknown(t *testing.T) {
	resetRunStateForModeTest(t)
	prevNoHist := noHistoryFlag
	noHistoryFlag = true
	defer func() { noHistoryFlag = prevNoHist }()

	hl := NewHistoryLogger([]string{"filedo", "help", "backup"})
	if err := dispatchLine([]string{"help", "backup"}, hl, false); err != nil {
		t.Fatalf("dispatchLine(help backup) failed: %v", err)
	}
	if err := dispatchLine([]string{"backup", "--help"}, hl, false); err != nil {
		t.Fatalf("dispatchLine(backup --help) failed: %v", err)
	}
	if err := dispatchLine([]string{"help", "nonexistent-verb-xyz"}, hl, false); err == nil {
		t.Fatal("expected error for unknown command help")
	}
}

func TestHelpCatalog_JSONPayloadCompleteness(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatalf("loadHelpCatalog failed: %v", err)
	}
	for _, cmd := range cat.Commands {
		data, numbers, found, err := buildHelpQueryPayload(strings.Fields(cmd.Name))
		if err != nil || !found {
			t.Fatalf("buildHelpQueryPayload(%q) = found:%v err:%v", cmd.Name, found, err)
		}
		if data["kind"] != "command" {
			t.Errorf("%s payload kind=%v, want command", cmd.Name, data["kind"])
		}
		if got, ok := data["command"].(*helpCommand); !ok || got.Name != cmd.Name {
			t.Errorf("%s payload command mismatch: %#v", cmd.Name, data["command"])
		}
		if _, ok := data["sharedOptions"].([]helpSharedOption); !ok {
			t.Errorf("%s payload sharedOptions missing", cmd.Name)
		}
		if _, ok := data["targetKinds"].([]helpTargetKind); !ok {
			t.Errorf("%s payload targetKinds missing", cmd.Name)
		}
		if numbers["parameterCount"] != len(cmd.Parameters) {
			t.Errorf("%s parameterCount=%v, want %d", cmd.Name, numbers["parameterCount"], len(cmd.Parameters))
		}
	}
}

func TestAppCommandHelp_TextAndJSON(t *testing.T) {
	savedOut := appCmdOut
	defer func() { appCmdOut = savedOut }()

	// 1. Text help card on `--help` and `--help --json=false`.
	for _, argv := range [][]string{
		{"status", "--help"},
		{"status", "--help", "--json=false"},
		{"status", "--json=false", "--help"},
	} {
		var buf bytes.Buffer
		appCmdOut = &buf
		e, rest := appCommandOf(argv)
		if e == nil {
			t.Fatalf("appCommandOf(%v) returned nil", argv)
		}
		handled, code := tryAppCommandHelp(e, rest)
		if !handled || code != 0 {
			t.Fatalf("tryAppCommandHelp(%v) = (%v, %d), want (true, 0)", argv, handled, code)
		}
		if !strings.Contains(buf.String(), "FileDO - status") || !strings.Contains(buf.String(), "SYNOPSIS:") {
			t.Errorf("text help for %v unexpected: %s", argv, buf.String())
		}
	}

	// 2. Single-line JSON help card for single-word and multi-word app commands.
	for _, tc := range []struct {
		argv     []string
		wantName string
	}{
		{[]string{"status", "--help", "--json"}, "status"},
		{[]string{"status", "--json", "--help"}, "status"},
		{[]string{"status", "--help", "--json=true"}, "status"},
		{[]string{"job", "list", "--help", "--json"}, "job list"},
	} {
		var buf bytes.Buffer
		appCmdOut = &buf
		e, rest := appCommandOf(tc.argv)
		if e == nil {
			t.Fatalf("appCommandOf(%v) returned nil", tc.argv)
		}
		handled, code := tryAppCommandHelp(e, rest)
		if !handled || code != 0 {
			t.Fatalf("tryAppCommandHelp(%v) = (%v, %d), want (true, 0)", tc.argv, handled, code)
		}
		raw := strings.TrimRight(buf.String(), "\r\n")
		if strings.Contains(raw, "\n") {
			t.Fatalf("expected one JSON line for %v, got %q", tc.argv, raw)
		}
		var ans machineAnswer
		if err := json.Unmarshal([]byte(raw), &ans); err != nil {
			t.Fatalf("invalid JSON for %v: %v (%s)", tc.argv, err, raw)
		}
		if ans.SchemaVersion != SchemaVersion || ans.Command != "help" || ans.Status != "done" || ans.Verdict != string(VerdictDone) || ans.ExitCode != 0 {
			t.Fatalf("unexpected envelope for %v: %+v", tc.argv, ans)
		}
		cmdObj, _ := ans.Data["command"].(map[string]interface{})
		if ans.Data["kind"] != "command" || cmdObj["name"] != tc.wantName {
			t.Errorf("for %v: kind=%v command.name=%v, want command / %q", tc.argv, ans.Data["kind"], cmdObj["name"], tc.wantName)
		}
	}

	// 3. Invalid `--json=<bad>` value refuses with exit 10 JSON line.
	var badBuf bytes.Buffer
	appCmdOut = &badBuf
	e, rest := appCommandOf([]string{"status", "--help", "--json=maybe"})
	handled, code := tryAppCommandHelp(e, rest)
	if !handled || code != 10 {
		t.Fatalf("invalid --json value: got (%v, %d), want (true, 10)", handled, code)
	}
	var badAns machineAnswer
	if err := json.Unmarshal(bytes.TrimSpace(badBuf.Bytes()), &badAns); err != nil {
		t.Fatalf("invalid JSON on bad --json value: %v (%s)", err, badBuf.String())
	}
	if badAns.Status != "refused" || badAns.Reason != reasonBadArgument || badAns.ExitCode != 10 {
		t.Fatalf("unexpected refusal envelope: %+v", badAns)
	}

	// 4. Normal app-command invocation is not intercepted.
	e2, rest2 := appCommandOf([]string{"status", "--json"})
	if handled2, _ := tryAppCommandHelp(e2, rest2); handled2 {
		t.Fatal("status --json should not be intercepted as help")
	}
}

func TestHelpCatalog_ProbeNamesBothCommands(t *testing.T) {
	card, ok := renderHelpForQuery([]string{"probe"})
	if !ok {
		t.Fatal("renderHelpForQuery(probe) returned false")
	}
	for _, needle := range []string{"filedo <drive> probe", "filedo probe <host:port>", "FileDO - probe\n", "FileDO - probe-port\n"} {
		if !strings.Contains(card, needle) {
			t.Errorf("help probe missing %q\n%s", needle, card)
		}
	}

	q, ok := extractCommandHelpQuery([]string{"probe", "--help"})
	if !ok || strings.Join(q, " ") != "probe" {
		t.Fatalf("extractCommandHelpQuery(probe --help) = (%v, %v), want ([probe], true)", q, ok)
	}
	card2, ok := renderHelpForQuery(q)
	if !ok || !strings.Contains(card2, "filedo probe <host:port>") {
		t.Fatalf("probe --help missing port probe:\n%s", card2)
	}

	portCard, ok := renderHelpForQuery([]string{"probe-port"})
	if !ok || !strings.Contains(portCard, "FileDO - probe-port\n") || strings.Contains(portCard, "FileDO - probe\n") {
		t.Fatalf("help probe-port should render only probe-port:\n%s", portCard)
	}

	data, _, found, err := buildHelpQueryPayload([]string{"probe"})
	if err != nil || !found {
		t.Fatalf("buildHelpQueryPayload(probe): found=%v err=%v", found, err)
	}
	if data["kind"] != "command" {
		t.Fatalf("kind=%v, want command", data["kind"])
	}
	cmd, _ := data["command"].(*helpCommand)
	if cmd == nil || cmd.Name != "probe" {
		t.Fatalf("command=%#v, want probe", data["command"])
	}
	related, _ := data["relatedCommands"].([]helpCommandSummary)
	if len(related) != 1 || related[0].Name != "probe-port" || !strings.Contains(related[0].Synopsis, "filedo probe <host:port>") {
		t.Fatalf("relatedCommands=%#v, want probe-port", related)
	}
}
