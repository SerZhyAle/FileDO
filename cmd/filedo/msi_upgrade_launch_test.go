package main

// Finish-page launch guard for FileDO Commander during major upgrades (FILEDO-1519).
//
// On a major upgrade, ProductCode changes so MSI's Installed property is false while
// WIX_UPGRADE_DETECTED is set. If ExitDialog still shows and runs the finish-page
// "Start FileDO Commander now" checkbox (Wix4UnelevatedShellExec_X64), Finish launches a
// second Commander window alongside Windows Restart Manager, which is restarting the
// running Commander process itself.
//
// The check parses packaging/wix/FileDO.wxs as XML and inspects every Publish row involved
// in setting up or executing the finish-page launch. The second test mutates the real wxs
// text to prove the check fails on each realistic regression.

import (
	"encoding/xml"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type msiPublish struct {
	Dialog    string `xml:"Dialog,attr"`
	Control   string `xml:"Control,attr"`
	Property  string `xml:"Property,attr"`
	Event     string `xml:"Event,attr"`
	Value     string `xml:"Value,attr"`
	Condition string `xml:"Condition,attr"`
	Order     string `xml:"Order,attr"`
}

type msiUpgradeLaunchDoc struct {
	Publishes []msiPublish `xml:"Package>UI>Publish"`
}

var (
	msiOrWordRe  = regexp.MustCompile(`(?i)\bOR\b`)
	msiAndWordRe = regexp.MustCompile(`(?i)\bAND\b`)
)

func normalizeMSIClause(s string) string {
	return strings.ToUpper(strings.Join(strings.Fields(s), " "))
}

func checkMSIConditionClauses(cond string, required []string) []string {
	if msiOrWordRe.MatchString(cond) {
		return []string{fmt.Sprintf("condition %q uses OR, want pure AND guard", cond)}
	}
	parts := msiAndWordRe.Split(cond, -1)
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		if norm := normalizeMSIClause(p); norm != "" {
			seen[norm] = true
		}
	}
	var missing []string
	for _, req := range required {
		if !seen[normalizeMSIClause(req)] {
			missing = append(missing, req)
		}
	}
	if len(missing) > 0 {
		return []string{fmt.Sprintf("condition %q missing required AND clause(s): %s", cond, strings.Join(missing, ", "))}
	}
	return nil
}

// msiCommanderUpgradeLaunchProblems returns every way the wxs text violates the
// finish-page Commander launch guard on major upgrades; none means it holds.
func msiCommanderUpgradeLaunchProblems(raw string) []string {
	var doc msiUpgradeLaunchDoc
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		return []string{"FileDO.wxs does not parse: " + err.Error()}
	}
	type expectation struct {
		label     string
		match     func(msiPublish) bool
		wantValue string
		clauses   []string
	}
	expectations := []expectation{
		{
			label: "VerifyReadyDlg/Install -> WixUnelevatedShellExecTarget",
			match: func(p msiPublish) bool {
				return p.Dialog == "VerifyReadyDlg" && p.Control == "Install" && p.Property == "WixUnelevatedShellExecTarget"
			},
			wantValue: `[COMMANDERFOLDER]filedo_commander.exe`,
			clauses:   []string{"&Commander = 3", "NOT Installed", "NOT WIX_UPGRADE_DETECTED"},
		},
		{
			label: "VerifyReadyDlg/Install -> WIXUI_EXITDIALOGOPTIONALCHECKBOXTEXT",
			match: func(p msiPublish) bool {
				return p.Dialog == "VerifyReadyDlg" && p.Control == "Install" && p.Property == "WIXUI_EXITDIALOGOPTIONALCHECKBOXTEXT"
			},
			wantValue: `!(loc.CommanderStartNow)`,
			clauses:   []string{"&Commander = 3", "NOT Installed", "NOT WIX_UPGRADE_DETECTED"},
		},
		{
			label: "ExitDialog/Finish -> Wix4UnelevatedShellExec_X64",
			match: func(p msiPublish) bool {
				return p.Dialog == "ExitDialog" && p.Control == "Finish" && p.Event == "DoAction" && p.Value == "Wix4UnelevatedShellExec_X64"
			},
			wantValue: "Wix4UnelevatedShellExec_X64",
			clauses:   []string{"WIXUI_EXITDIALOGOPTIONALCHECKBOX = 1", "WIXUI_EXITDIALOGOPTIONALCHECKBOXTEXT", "NOT Installed", "NOT WIX_UPGRADE_DETECTED"},
		},
	}

	var problems []string
	for _, exp := range expectations {
		var matches []msiPublish
		for _, p := range doc.Publishes {
			if exp.match(p) {
				matches = append(matches, p)
			}
		}
		if len(matches) != 1 {
			problems = append(problems, fmt.Sprintf("%s: want exactly 1 Publish row, found %d", exp.label, len(matches)))
			continue
		}
		got := matches[0]
		if got.Value != exp.wantValue {
			problems = append(problems, fmt.Sprintf("%s: Value=%q, want %q", exp.label, got.Value, exp.wantValue))
		}
		for _, cp := range checkMSIConditionClauses(got.Condition, exp.clauses) {
			problems = append(problems, fmt.Sprintf("%s: %s", exp.label, cp))
		}
	}
	return problems
}

func TestMSICommanderUpgradeLaunch_HoldsItsContract(t *testing.T) {
	raw := readSurface(t, repoRoot(t), filepath.Join("packaging", "wix", "FileDO.wxs"))
	for _, p := range msiCommanderUpgradeLaunchProblems(raw) {
		t.Error(p)
	}
}

func TestMSICommanderUpgradeLaunch_TheChecksCanFail(t *testing.T) {
	raw := readSurface(t, repoRoot(t), filepath.Join("packaging", "wix", "FileDO.wxs"))
	regex := func(pattern, repl string) func(string) string {
		re := regexp.MustCompile(pattern)
		return func(s string) string { return re.ReplaceAllString(s, repl) }
	}
	literal := func(from, to string) func(string) string {
		return func(s string) string { return strings.Replace(s, from, to, 1) }
	}
	for _, m := range []struct {
		name   string
		mutate func(string) string
	}{
		{
			name:   "checkbox text drops upgrade guard",
			mutate: literal(`Value="!(loc.CommanderStartNow)"`+"\n"+`               Condition="&amp;Commander = 3 AND NOT Installed AND NOT WIX_UPGRADE_DETECTED"`, `Value="!(loc.CommanderStartNow)"`+"\n"+`               Condition="&amp;Commander = 3 AND NOT Installed"`),
		},
		{
			name:   "exec target drops upgrade guard",
			mutate: literal(`Value="[COMMANDERFOLDER]filedo_commander.exe"`+"\n"+`               Condition="&amp;Commander = 3 AND NOT Installed AND NOT WIX_UPGRADE_DETECTED"`, `Value="[COMMANDERFOLDER]filedo_commander.exe"`+"\n"+`               Condition="&amp;Commander = 3 AND NOT Installed"`),
		},
		{
			name:   "finish action drops upgrade guard",
			mutate: literal(`WIXUI_EXITDIALOGOPTIONALCHECKBOXTEXT AND NOT Installed AND NOT WIX_UPGRADE_DETECTED`, `WIXUI_EXITDIALOGOPTIONALCHECKBOXTEXT AND NOT Installed`),
		},
		{
			name:   "finish action drops installed guard",
			mutate: literal(`WIXUI_EXITDIALOGOPTIONALCHECKBOXTEXT AND NOT Installed AND NOT WIX_UPGRADE_DETECTED`, `WIXUI_EXITDIALOGOPTIONALCHECKBOXTEXT AND NOT WIX_UPGRADE_DETECTED`),
		},
		{
			name:   "finish action uses OR before upgrade guard",
			mutate: literal(`AND NOT Installed AND NOT WIX_UPGRADE_DETECTED`, `AND NOT Installed OR NOT WIX_UPGRADE_DETECTED`),
		},
		{
			name:   "upgrade guard inverted",
			mutate: literal(`WIXUI_EXITDIALOGOPTIONALCHECKBOXTEXT AND NOT Installed AND NOT WIX_UPGRADE_DETECTED`, `WIXUI_EXITDIALOGOPTIONALCHECKBOXTEXT AND NOT Installed AND WIX_UPGRADE_DETECTED`),
		},
		{
			name:   "checkbox text drops Commander feature check",
			mutate: literal(`Value="!(loc.CommanderStartNow)"`+"\n"+`               Condition="&amp;Commander = 3 AND NOT Installed AND NOT WIX_UPGRADE_DETECTED"`, `Value="!(loc.CommanderStartNow)"`+"\n"+`               Condition="NOT Installed AND NOT WIX_UPGRADE_DETECTED"`),
		},
		{
			name:   "finish action removed",
			mutate: regex(`<Publish Dialog="ExitDialog" Control="Finish" Event="DoAction" Value="Wix4UnelevatedShellExec_X64"[^>]*/>`, ``),
		},
	} {
		t.Run(m.name, func(t *testing.T) {
			mutated := m.mutate(raw)
			if mutated == raw {
				t.Fatalf("mutation %q changed nothing - FileDO.wxs no longer matches the pattern", m.name)
			}
			if len(msiCommanderUpgradeLaunchProblems(mutated)) == 0 {
				t.Errorf("mutation %q: no problem reported", m.name)
			}
		})
	}
}
