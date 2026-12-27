package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

type helpTargetKind struct {
	ID            string   `json:"id"`
	Label         string   `json:"label"`
	Description   string   `json:"description"`
	GrammarPrefix string   `json:"grammarPrefix"`
	DetectionRule string   `json:"detectionRule"`
	Constraints   []string `json:"constraints"`
}

type helpSharedOption struct {
	ID            string   `json:"id"`
	Spelling      string   `json:"spelling"`
	Aliases       []string `json:"aliases"`
	Kind          string   `json:"kind"`
	Min           any      `json:"min"`
	Max           any      `json:"max"`
	Unit          string   `json:"unit"`
	Values        []string `json:"values"`
	Default       any      `json:"default"`
	ConflictsWith []string `json:"conflictsWith"`
	Requires      []string `json:"requires"`
	Label         string   `json:"label"`
	Tooltip       string   `json:"tooltip"`
	Help          string   `json:"help"`
}

type helpExitCode struct {
	Code    int    `json:"code"`
	Verdict string `json:"verdict"`
	Label   string `json:"label"`
}

type helpGroup struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type helpFamily struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Exe     string `json:"exe"`
	Help    string `json:"help"`
}

type helpTargetSpec struct {
	Kind        string   `json:"kind"`
	Role        string   `json:"role"`
	Cardinality string   `json:"cardinality"`
	Required    bool     `json:"required"`
	Constraints []string `json:"constraints"`
}

type helpParameter struct {
	ID               string   `json:"id"`
	Spelling         string   `json:"spelling"`
	Aliases          []string `json:"aliases"`
	Position         string   `json:"position"`
	Kind             string   `json:"kind"`
	Min              any      `json:"min"`
	Max              any      `json:"max"`
	Unit             string   `json:"unit"`
	Values           []string `json:"values"`
	Default          any      `json:"default"`
	Required         bool     `json:"required"`
	Repeatable       bool     `json:"repeatable"`
	ConflictsWith    []string `json:"conflictsWith"`
	Requires         []string `json:"requires"`
	AppliesToTargets []string `json:"appliesToTargets"`
	Label            string   `json:"label"`
	Tooltip          string   `json:"tooltip"`
	Help             string   `json:"help"`
}

type helpRunModes struct {
	Turbo      bool `json:"turbo"`
	Background bool `json:"background"`
	Verified   bool `json:"verified"`
}

type helpGuardrails struct {
	MaxFiles    bool `json:"maxFiles"`
	MaxBytes    bool `json:"maxBytes"`
	MaxDuration bool `json:"maxDuration"`
}

type helpCapabilities struct {
	SupportsJSON   bool           `json:"supportsJson"`
	RunModes       helpRunModes   `json:"runModes"`
	Guardrails     helpGuardrails `json:"guardrails"`
	DryRun         bool           `json:"dryRun"`
	PlanOut        bool           `json:"planOut"`
	LockRetry      bool           `json:"lockRetry"`
	Atomic         bool           `json:"atomic"`
	ConflictPolicy bool           `json:"conflictPolicy"`
	Receipt        bool           `json:"receipt"`
	Undoable       bool           `json:"undoable"`
	Resume         bool           `json:"resume"`
	Nohist         bool           `json:"nohist"`
	Judges         bool           `json:"judges"`
}

type helpSafety struct {
	Risk             string   `json:"risk"`
	Reversibility    string   `json:"reversibility"`
	IsDestructive    bool     `json:"isDestructive"`
	DestructiveWhen  []string `json:"destructiveWhen"`
	NeedsElevation   bool     `json:"needsElevation"`
	ConfirmationWord string   `json:"confirmationWord"`
	StoreHidden      bool     `json:"storeHidden"`
}

type helpCmdExitCode struct {
	Code    int    `json:"code"`
	Meaning string `json:"meaning"`
}

type helpExample struct {
	Shell  string `json:"shell"`
	Line   string `json:"line"`
	Expect string `json:"expect"`
}

type helpCommand struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Family           string            `json:"family"`
	Group            string            `json:"group"`
	Grammar          string            `json:"grammar"`
	Aliases          []string          `json:"aliases"`
	Exe              string            `json:"exe"`
	Audience         string            `json:"audience"`
	Synopsis         string            `json:"synopsis"`
	Short            string            `json:"short"`
	Summary          string            `json:"summary"`
	WhatItDoes       string            `json:"whatItDoes"`
	WhenToUse        string            `json:"whenToUse"`
	WhatItChanges    string            `json:"whatItChanges"`
	Targets          []helpTargetSpec  `json:"targets"`
	SharedOptionRefs []string          `json:"sharedOptionRefs"`
	Parameters       []helpParameter   `json:"parameters"`
	Capabilities     helpCapabilities  `json:"capabilities"`
	Safety           helpSafety        `json:"safety"`
	ExitCodes        []helpCmdExitCode `json:"exitCodes"`
	Examples         []helpExample     `json:"examples"`
}

type helpCatalog struct {
	SchemaVersion int                `json:"schemaVersion"`
	Product       string             `json:"product"`
	CLIVersion    string             `json:"cliVersion"`
	TargetKinds   []helpTargetKind   `json:"targetKinds"`
	SharedOptions []helpSharedOption `json:"sharedOptions"`
	ExitCodes     []helpExitCode     `json:"exitCodes"`
	SafetyBadges  map[string]string  `json:"safetyBadges"`
	Groups        []helpGroup        `json:"groups"`
	Families      []helpFamily       `json:"families"`
	Commands      []helpCommand      `json:"commands"`
	Reasons       []helpReason       `json:"reasons"`
	ExitCodeNotes []string           `json:"exitCodeNotes"`

	targetByID map[string]*helpTargetKind
	sharedByID map[string]*helpSharedOption
	groupLabel map[string]string
}

var (
	helpCatalogOnce sync.Once
	helpCatalogData *helpCatalog
	helpCatalogErr  error
)

// loadHelpCatalog lazily parses the embedded English command database once,
// only when detailed or per-command help is requested.
func loadHelpCatalog() (*helpCatalog, error) {
	helpCatalogOnce.Do(func() {
		var cat helpCatalog
		if err := json.Unmarshal(commandHelpCatalogBytes(), &cat); err != nil {
			helpCatalogErr = err
			return
		}
		cat.targetByID = make(map[string]*helpTargetKind, len(cat.TargetKinds))
		for i := range cat.TargetKinds {
			cat.targetByID[cat.TargetKinds[i].ID] = &cat.TargetKinds[i]
		}
		cat.sharedByID = make(map[string]*helpSharedOption, len(cat.SharedOptions))
		for i := range cat.SharedOptions {
			cat.sharedByID[cat.SharedOptions[i].ID] = &cat.SharedOptions[i]
		}
		cat.groupLabel = make(map[string]string, len(cat.Groups))
		for _, g := range cat.Groups {
			cat.groupLabel[g.ID] = g.Label
		}
		helpCatalogData = &cat
	})
	return helpCatalogData, helpCatalogErr
}

// isCommandHelpFlag reports whether tok is a trailing per-command help flag.
func isCommandHelpFlag(tok string) bool {
	switch strings.ToLower(strings.TrimSpace(tok)) {
	case "--help", "-help", "-?", "/?", "-h":
		return true
	}
	return false
}

// extractCommandHelpQuery detects `<command> [subcommand] --help` (plus -help,
// -?, /?, -h) before `--`. Requiring the help flag at the end prevents
// hijacking value arguments such as `--old --help`; the word nohist after it
// changes nothing.
func extractCommandHelpQuery(args []string) ([]string, bool) {
	end := len(args)
	for i, a := range args {
		if a == "--" {
			end = i
			break
		}
	}
	for end > 0 && isNoHistToken(args[end-1]) {
		end--
	}
	if end < 2 || !isCommandHelpFlag(args[end-1]) || optionTakesValue(args[end-2]) {
		return nil, false
	}
	return commandWordsOf(args[:end-1]), true
}

// commandWordsOf finds the command in a line that also has its target, values and options
// (`copy a b`, `C: speed 100`, `query past processes`): the longest name at the first word that begins
// one. A line without a command comes back as it is, for the message.
func commandWordsOf(line []string) []string {
	cat, err := loadHelpCatalog()
	if err != nil {
		return line
	}
	const longestName = 3 // words
	for start := range line {
		for end := min(start+longestName, len(line)); end > start; end-- {
			if helpEntryNamed(cat, line[start:end]) {
				return line[start:end]
			}
		}
	}
	return line
}

// helpEntryNamed reports whether the words are a command, a family or a group of commands themselves,
// not a target followed by one.
func helpEntryNamed(cat *helpCatalog, words []string) bool {
	if _, _, _, ok := lookupHelpEntry(cat, words); !ok {
		return false
	}
	if len(words) == 1 {
		return true
	}
	_, _, _, tail := lookupHelpEntry(cat, words[1:])
	name := strings.Join(words, " ")
	return !tail || slices.ContainsFunc(cat.Commands, func(c helpCommand) bool {
		return strings.EqualFold(c.Name, name) || slices.ContainsFunc(c.Aliases, func(a string) bool { return strings.EqualFold(a, name) })
	})
}

func formatHelpScalar(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x))
		}
		return fmt.Sprintf("%g", x)
	default:
		return fmt.Sprintf("%v", x)
	}
}

func formatRangeBounds(minVal, maxVal any, unit string) string {
	minStr := formatHelpScalar(minVal)
	maxStr := formatHelpScalar(maxVal)
	if minStr == "" && maxStr == "" {
		return ""
	}
	var span string
	switch {
	case minStr != "" && maxStr != "":
		span = minStr + ".." + maxStr
	case minStr != "":
		span = ">= " + minStr
	default:
		span = "<= " + maxStr
	}
	if unit != "" && !strings.Contains(span, unit) && !strings.HasSuffix(minStr, "B") && !strings.HasSuffix(minStr, "ms") && !strings.HasSuffix(minStr, "s") {
		span += " " + unit
	}
	return span
}

func lookupHelpEntry(cat *helpCatalog, tokens []string) (*helpCommand, *helpFamily, []helpCommand, bool) {
	if cat == nil || len(tokens) == 0 {
		return nil, nil, nil, false
	}
	query := strings.ToLower(strings.Join(tokens, " "))
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil, nil, false
	}
	if query == "fill-verify" {
		query = "fill verify"
	}

	// 1. Exact command name or id match.
	for i := range cat.Commands {
		c := &cat.Commands[i]
		if strings.EqualFold(c.Name, query) || strings.EqualFold(c.ID, query) {
			return c, nil, nil, true
		}
	}

	// 2. Family match (e.g. `vd`, `query`, `fdsec`).
	if len(tokens) == 1 {
		for i := range cat.Families {
			f := &cat.Families[i]
			if strings.EqualFold(f.Name, query) {
				var famCmds []helpCommand
				for _, c := range cat.Commands {
					if strings.EqualFold(c.Family, f.Name) {
						famCmds = append(famCmds, c)
					}
				}
				return nil, f, famCmds, true
			}
		}
	}

	// 3. Exact alias match (skip parameterized app aliases containing '{').
	for i := range cat.Commands {
		c := &cat.Commands[i]
		for _, al := range c.Aliases {
			if strings.Contains(al, "{") {
				continue
			}
			if strings.EqualFold(al, query) {
				return c, nil, nil, true
			}
		}
	}

	// 4. Single-token prefix match (`receipt` -> `receipt verify`, `job` -> `job list` + `job stop`).
	if len(tokens) == 1 {
		prefix := query + " "
		var prefixed []helpCommand
		for _, c := range cat.Commands {
			if strings.HasPrefix(strings.ToLower(c.Name), prefix) {
				prefixed = append(prefixed, c)
			}
		}
		if len(prefixed) == 1 {
			c := prefixed[0]
			return &c, nil, nil, true
		}
		if len(prefixed) > 1 {
			return nil, &helpFamily{
				Name:    tokens[0],
				Summary: fmt.Sprintf("Subcommands starting with %q.", tokens[0]),
			}, prefixed, true
		}

		// 5. Fallback for bare `vd` subverb (`mount`, `unmount`, `disks`, ..).
		vdName := "vd " + query
		for i := range cat.Commands {
			c := &cat.Commands[i]
			if strings.EqualFold(c.Name, vdName) {
				return c, nil, nil, true
			}
			if strings.EqualFold(c.Family, "vd") {
				for _, al := range c.Aliases {
					if strings.EqualFold(al, query) {
						return c, nil, nil, true
					}
				}
			}
		}
	}

	// 5b. Unambiguous shorthand aliases (FILEDO-1559) kept out of primary catalog listings.
	switch query {
	case "processes":
		return lookupHelpEntry(cat, []string{"query", "processes"})
	case "query load":
		return lookupHelpEntry(cat, []string{"query", "past"})
	case "dir":
		return lookupHelpEntry(cat, []string{"list"})
	}
	if len(tokens) == 1 {
		if v := verbOf(query); v != "" && !strings.EqualFold(v, query) &&
			v != "device" && v != "folder" && v != "file" && v != "network" {
			return lookupHelpEntry(cat, []string{v})
		}
	}

	// 6. Target-first command line (`D: speed --help`, `device D: test --help`, `work.fdd mount --help`).
	if len(tokens) >= 2 {
		if cmd, fam, cmds, ok := lookupHelpEntry(cat, tokens[1:]); ok {
			return cmd, fam, cmds, true
		}
	}

	return nil, nil, nil, false
}

func renderCommandHelpCard(cmd *helpCommand, cat *helpCatalog) string {
	var b strings.Builder

	fmt.Fprintf(&b, "\nFileDO - %s\n", cmd.Name)
	b.WriteString(strings.Repeat("=", 79) + "\n")
	if len(cmd.Aliases) > 0 {
		var clean []string
		for _, al := range cmd.Aliases {
			if al != "" {
				clean = append(clean, al)
			}
		}
		if len(clean) > 0 {
			fmt.Fprintf(&b, "Aliases: %s\n", strings.Join(clean, ", "))
		}
	}
	groupName := cmd.Group
	if gl, ok := cat.groupLabel[cmd.Group]; ok && gl != "" {
		groupName = fmt.Sprintf("%s (%s)", gl, cmd.Group)
	}
	fmt.Fprintf(&b, "Family: %s | Group: %s | Grammar: %s\n", cmd.Family, groupName, cmd.Grammar)

	b.WriteString("\nSYNOPSIS:\n")
	fmt.Fprintf(&b, "  %s\n", cmd.Synopsis)

	b.WriteString("\nDESCRIPTION:\n")
	fmt.Fprintf(&b, "  %s\n", cmd.Summary)
	if cmd.WhatItDoes != "" && cmd.WhatItDoes != cmd.Summary {
		fmt.Fprintf(&b, "  %s\n", cmd.WhatItDoes)
	}
	if cmd.WhenToUse != "" {
		fmt.Fprintf(&b, "  When to use: %s\n", cmd.WhenToUse)
	}
	if cmd.WhatItChanges != "" {
		fmt.Fprintf(&b, "  What it changes: %s\n", cmd.WhatItChanges)
	}

	b.WriteString("\nAPPLICABLE OBJECT KINDS:\n")
	for _, t := range cmd.Targets {
		label := t.Kind
		desc := ""
		rule := ""
		if tk, ok := cat.targetByID[t.Kind]; ok {
			if tk.Label != "" {
				label = fmt.Sprintf("%s (%s)", tk.Label, t.Kind)
			}
			desc = tk.Description
			rule = tk.DetectionRule
		}
		reqText := "optional"
		if t.Required {
			reqText = "required"
		}
		fmt.Fprintf(&b, "  - %-28s role: %-11s count: %-4s (%s)\n", label, t.Role, t.Cardinality, reqText)
		if desc != "" {
			fmt.Fprintf(&b, "      %s\n", desc)
		}
		if rule != "" {
			fmt.Fprintf(&b, "      Match: %s\n", rule)
		}
		if len(t.Constraints) > 0 {
			fmt.Fprintf(&b, "      Constraints: %s\n", strings.Join(t.Constraints, ", "))
		}
	}

	if len(cmd.Parameters) > 0 {
		b.WriteString("\nPARAMETERS:\n")
		for _, p := range cmd.Parameters {
			var meta []string
			meta = append(meta, p.Kind)
			if p.Position != "" {
				meta = append(meta, p.Position)
			}
			if p.Required {
				meta = append(meta, "required")
			}
			if p.Repeatable {
				meta = append(meta, "repeatable")
			}
			if rng := formatRangeBounds(p.Min, p.Max, p.Unit); rng != "" {
				meta = append(meta, "range: "+rng)
			}
			if len(p.Values) > 0 {
				meta = append(meta, "values: "+strings.Join(p.Values, "|"))
			}
			if def := formatHelpScalar(p.Default); def != "" {
				meta = append(meta, "default: "+def)
			}
			fmt.Fprintf(&b, "  %-20s [%s]\n", p.Spelling, strings.Join(meta, "; "))
			if len(p.Aliases) > 0 {
				fmt.Fprintf(&b, "      Aliases: %s\n", strings.Join(p.Aliases, ", "))
			}
			if len(p.ConflictsWith) > 0 {
				fmt.Fprintf(&b, "      Conflicts with: %s\n", strings.Join(p.ConflictsWith, ", "))
			}
			if len(p.Requires) > 0 {
				fmt.Fprintf(&b, "      Requires: %s\n", strings.Join(p.Requires, ", "))
			}
			detail := p.Help
			if detail == "" {
				detail = p.Tooltip
			}
			if detail != "" {
				fmt.Fprintf(&b, "      %s\n", detail)
			}
		}
	}

	if len(cmd.SharedOptionRefs) > 0 {
		b.WriteString("\nSHARED OPTIONS:\n")
		for _, ref := range cmd.SharedOptionRefs {
			so, ok := cat.sharedByID[ref]
			if !ok {
				fmt.Fprintf(&b, "  - %s\n", ref)
				continue
			}
			var meta []string
			meta = append(meta, so.Kind)
			if rng := formatRangeBounds(so.Min, so.Max, so.Unit); rng != "" {
				meta = append(meta, "range: "+rng)
			}
			if len(so.Values) > 0 {
				meta = append(meta, "values: "+strings.Join(so.Values, "|"))
			}
			if def := formatHelpScalar(so.Default); def != "" && so.Kind != "bool" {
				meta = append(meta, "default: "+def)
			}
			if len(so.Aliases) > 0 {
				meta = append(meta, "aliases: "+strings.Join(so.Aliases, ", "))
			}
			fmt.Fprintf(&b, "  %-20s [%s]\n", so.Spelling, strings.Join(meta, "; "))
			if len(so.ConflictsWith) > 0 {
				fmt.Fprintf(&b, "      Conflicts with: %s\n", strings.Join(so.ConflictsWith, ", "))
			}
			if len(so.Requires) > 0 {
				fmt.Fprintf(&b, "      Requires: %s\n", strings.Join(so.Requires, ", "))
			}
			if so.Help != "" {
				fmt.Fprintf(&b, "      %s\n", so.Help)
			}
		}
	}

	b.WriteString("\nCAPABILITIES:\n")
	var modes []string
	if cmd.Capabilities.RunModes.Turbo {
		modes = append(modes, "--turbo")
	}
	if cmd.Capabilities.RunModes.Background {
		modes = append(modes, "--background")
	}
	if cmd.Capabilities.RunModes.Verified {
		modes = append(modes, "--verified")
	}
	modeStr := "none"
	if len(modes) > 0 {
		modeStr = strings.Join(modes, ", ")
	}
	var caps []string
	if cmd.Capabilities.Guardrails.MaxFiles {
		caps = append(caps, "--max-files")
	}
	if cmd.Capabilities.Guardrails.MaxBytes {
		caps = append(caps, "--max-bytes")
	}
	if cmd.Capabilities.Guardrails.MaxDuration {
		caps = append(caps, "--max-duration")
	}
	capStr := "none"
	if len(caps) > 0 {
		capStr = strings.Join(caps, ", ")
	}
	var extras []string
	if cmd.Capabilities.SupportsJSON {
		extras = append(extras, "json")
	}
	if cmd.Capabilities.DryRun {
		extras = append(extras, "dry-run")
	}
	if cmd.Capabilities.PlanOut {
		extras = append(extras, "plan-out")
	}
	if cmd.Capabilities.LockRetry {
		extras = append(extras, "retry-locked")
	}
	if cmd.Capabilities.Atomic {
		extras = append(extras, "atomic")
	}
	if cmd.Capabilities.ConflictPolicy {
		extras = append(extras, "on-conflict")
	}
	if cmd.Capabilities.Receipt {
		extras = append(extras, "receipt")
	}
	if cmd.Capabilities.Undoable {
		extras = append(extras, "undoable")
	}
	if cmd.Capabilities.Resume {
		extras = append(extras, "resume")
	}
	if cmd.Capabilities.Judges {
		extras = append(extras, "judges-target (Passed/Failed)")
	}
	extraStr := "none"
	if len(extras) > 0 {
		extraStr = strings.Join(extras, ", ")
	}
	fmt.Fprintf(&b, "  Run modes: %s\n", modeStr)
	fmt.Fprintf(&b, "  Execution caps: %s\n", capStr)
	fmt.Fprintf(&b, "  Features: %s\n", extraStr)

	b.WriteString("\nSAFETY & REQUIREMENTS:\n")
	revLabel := cmd.Safety.Reversibility
	if lbl, ok := cat.SafetyBadges[cmd.Safety.Reversibility]; ok && lbl != "" {
		revLabel = fmt.Sprintf("%s (%s)", lbl, cmd.Safety.Reversibility)
	}
	fmt.Fprintf(&b, "  Risk: %s | Reversibility: %s\n", cmd.Safety.Risk, revLabel)
	if cmd.Safety.IsDestructive {
		b.WriteString("  Destructive: yes (requires confirmation)\n")
	} else if len(cmd.Safety.DestructiveWhen) > 0 {
		fmt.Fprintf(&b, "  Destructive when: %s\n", strings.Join(cmd.Safety.DestructiveWhen, ", "))
	}
	if cmd.Safety.NeedsElevation {
		b.WriteString("  Elevation: Requires Administrator\n")
	}
	if cmd.Safety.ConfirmationWord != "" {
		fmt.Fprintf(&b, "  Confirmation word: %s\n", cmd.Safety.ConfirmationWord)
	}
	if cmd.Safety.StoreHidden {
		b.WriteString("  Store build: unavailable in packaged Microsoft Store edition\n")
	}

	if len(cmd.ExitCodes) > 0 {
		b.WriteString("\nEXIT CODES:\n")
		for _, ec := range cmd.ExitCodes {
			fmt.Fprintf(&b, "  %-3d %s\n", ec.Code, ec.Meaning)
		}
	}

	if len(cmd.Examples) > 0 {
		b.WriteString("\nEXAMPLES:\n")
		for _, ex := range cmd.Examples {
			fmt.Fprintf(&b, "  %s\n", ex.Line)
			if ex.Expect != "" {
				fmt.Fprintf(&b, "      → %s\n", ex.Expect)
			}
		}
	}

	return b.String()
}

func renderFamilyHelpCard(fam *helpFamily, cmds []helpCommand) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\nFileDO - %s commands\n", fam.Name)
	b.WriteString(strings.Repeat("=", 79) + "\n")
	if fam.Summary != "" {
		fmt.Fprintf(&b, "%s\n\n", fam.Summary)
	}
	for _, c := range cmds {
		fmt.Fprintf(&b, "  %-20s %s\n", c.Name, c.Short)
		fmt.Fprintf(&b, "      %s\n", c.Synopsis)
	}
	b.WriteString("\nRun 'filedo help <command>' or 'filedo <command> --help' for target types, option ranges, safety and examples.\n")
	return b.String()
}

// sameWordSiblingCommands finds separate verb-first commands invoked with the
// same bare CLI word as a single-word target-first command (e.g. `probe` ->
// `probe-port`, whose synopsis is `filedo probe <host:port>..`).
func sameWordSiblingCommands(cat *helpCatalog, cmd *helpCommand) []helpCommand {
	if cat == nil || cmd == nil || strings.Contains(cmd.Name, " ") {
		return nil
	}
	synPrefix := "filedo " + strings.ToLower(cmd.Name) + " "
	namePrefix := strings.ToLower(cmd.Name) + " "
	var out []helpCommand
	for _, other := range cat.Commands {
		if strings.EqualFold(other.Name, cmd.Name) {
			continue
		}
		if strings.HasPrefix(strings.ToLower(other.Name), namePrefix) {
			continue
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(other.Synopsis)), synPrefix) {
			out = append(out, other)
		}
	}
	return out
}

func renderHelpForQuery(tokens []string) (string, bool) {
	cat, err := loadHelpCatalog()
	if err != nil {
		return "", false
	}
	if isReasonsQuery(tokens) {
		return renderReasonsHelp(cat), true
	}
	if isExitCodesQuery(tokens) {
		return renderExitCodesHelp(cat), true
	}
	cmd, fam, famCmds, ok := lookupHelpEntry(cat, tokens)
	if !ok {
		return "", false
	}
	if cmd != nil {
		siblings := sameWordSiblingCommands(cat, cmd)
		if len(siblings) == 0 {
			return renderCommandHelpCard(cmd, cat), true
		}
		var b strings.Builder
		fmt.Fprintf(&b, "\nNote: %q names %d commands:\n", cmd.Name, 1+len(siblings))
		fmt.Fprintf(&b, "  %s  -> %s\n", cmd.Synopsis, cmd.Short)
		for _, sib := range siblings {
			fmt.Fprintf(&b, "  %s  -> %s (also: 'filedo help %s')\n", sib.Synopsis, sib.Short, sib.Name)
		}
		b.WriteString(renderCommandHelpCard(cmd, cat))
		for i := range siblings {
			b.WriteString(renderCommandHelpCard(&siblings[i], cat))
		}
		return b.String(), true
	}
	return renderFamilyHelpCard(fam, famCmds), true
}

func fullUsageText() string {
	cat, err := loadHelpCatalog()
	if err != nil {
		return shortUsage
	}

	var b strings.Builder
	fmt.Fprintf(&b, "\n                            FileDO v%s\n", version)
	b.WriteString("                    Advanced File & Storage Operations Tool\n")
	b.WriteString("               Author: Serhii Zhyhunenko - https://sza.od.ua\n")
	b.WriteString(strings.Repeat("═", 79) + "\n")
	b.WriteString("OVERVIEW:\n")
	b.WriteString("  FileDO is a storage verification, performance testing, file management,\n")
	b.WriteString("  backup, checksum, text editing, .fd-sec container and virtual disk tool.\n")
	b.WriteString("  Run 'filedo help <command>' or 'filedo <command> --help' for full per-command\n")
	b.WriteString("  details (object types, option ranges, conflicts, safety, exit codes).\n\n")
	b.WriteString("BASIC USAGE:\n")
	b.WriteString("  filedo.exe <target> [operation] [options]\n")
	b.WriteString("  filedo.exe <command> [target] [options]\n\n")

	b.WriteString(strings.Repeat("═", 79) + "\n")
	b.WriteString("DEVICE OPERATIONS (Hard drives, USB drives, SD cards)\n")
	b.WriteString("  filedo.exe C:                    → Show device information (instant)\n")
	b.WriteString("  filedo.exe device D: info        → Full drive scan (counts files and folders)\n")
	b.WriteString("  filedo.exe C: health             → Drive health counters only (no file count)\n")
	b.WriteString("  filedo.exe C: speed 100          → Test write speed with 100MB file\n")
	b.WriteString("  filedo.exe C: test               → Test for fake capacity (100 files, 95% space)\n")
	b.WriteString("  filedo.exe D: probe              → Fast raw-disk probe (Administrator, ~1 min)\n")
	b.WriteString("  filedo.exe D: recover            → Recover drive after probe (chkdsk/format)\n")
	b.WriteString("  filedo.exe E: fill 500 del       → Fill free space and delete test files\n")
	b.WriteString("  filedo.exe E: clean --yes        → Delete FileDO test files\n\n")

	b.WriteString("FOLDER OPERATIONS & FILE OPERATIONS & NETWORK OPERATIONS:\n")
	b.WriteString("  filedo.exe .                     → Current folder summary (filedo <file> info for files)\n")
	b.WriteString("  filedo.exe folder D:\\Data speed 200 short → Folder write speed test\n")
	b.WriteString("  filedo.exe network \\\\server\\share info   → Network share summary\n\n")

	for _, g := range cat.Groups {
		if g.ID == "disks" {
			b.WriteString(strings.Repeat("═", 79) + "\n")
			b.WriteString("VIRTUAL DISKS (.fdd containers & FileDO GPT partitions)\n")
		} else {
			b.WriteString(strings.Repeat("═", 79) + "\n")
			fmt.Fprintf(&b, "%s\n", strings.ToUpper(g.Label))
		}
		for i := range cat.Commands {
			c := &cat.Commands[i]
			if c.Group != g.ID {
				continue
			}
			aliasPart := ""
			if len(c.Aliases) > 0 {
				var clean []string
				for _, al := range c.Aliases {
					if al != "" && !strings.Contains(al, "{") {
						clean = append(clean, al)
					}
				}
				if len(clean) > 0 {
					aliasPart = " (aliases: " + strings.Join(clean, ", ") + ")"
				}
			}
			fmt.Fprintf(&b, "\n  %s%s\n", c.Name, aliasPart)
			fmt.Fprintf(&b, "    Usage: %s\n", c.Synopsis)
			fmt.Fprintf(&b, "    %s\n", c.Summary)
			if c.WhenToUse != "" {
				fmt.Fprintf(&b, "    Note: %s\n", c.WhenToUse)
			}
			var kindLabels []string
			for _, t := range c.Targets {
				kindLabels = append(kindLabels, t.Kind)
			}
			if len(kindLabels) > 0 {
				fmt.Fprintf(&b, "    Targets: %s\n", strings.Join(kindLabels, ", "))
			}
			if len(c.Parameters) > 0 {
				var pSummaries []string
				for _, p := range c.Parameters {
					s := p.Spelling
					if rng := formatRangeBounds(p.Min, p.Max, p.Unit); rng != "" {
						s += " (" + rng + ")"
					} else if len(p.Values) > 0 {
						s += " (" + strings.Join(p.Values, "|") + ")"
					}
					pSummaries = append(pSummaries, s)
				}
				fmt.Fprintf(&b, "    Options: %s\n", strings.Join(pSummaries, ", "))
			}
			if c.Name == "check-duplicates" {
				b.WriteString("    Rules:\n")
				b.WriteString("      old → remove the older copies, keep the newest (the default)\n")
				b.WriteString("      new → remove the newer copies, keep the oldest\n")
				b.WriteString("      abc → keep the alphabetically last name, remove the others\n")
				b.WriteString("      xyz → keep the alphabetically first name, remove the others\n")
				b.WriteString("    Confirmation: -y (or --yes) answers yes for all prompts without bypassing root/system guards.\n")
			}
		}
		b.WriteString("\n")
	}

	// The rules of the sealed containers that a command card's one-line summary
	// does not carry: they are what a person has to know before the first
	// password, not after.
	b.WriteString(strings.Repeat("═", 79) + "\n")
	b.WriteString("SECRET FILES (.fd-sec containers):\n")
	b.WriteString("  The true name, the real size and the dates are sealed inside the container.\n")
	b.WriteString("  A forgotten password cannot be recovered.\n")
	b.WriteString("  Password sources: p:<password> (visible in the process list), pf:<file>,\n")
	b.WriteString("  pe:<VAR>, k:<keyfile>; with none of them FileDO asks without echo.\n")
	b.WriteString("  An EMPTY password is accepted and means obfuscation only - NO SECRECY.\n")
	b.WriteString("  wipe overwrites the original, then removes it. On SSDs and on copy-on-write\n")
	b.WriteString("  or journaled volumes that does not guarantee erasure.\n")
	b.WriteString("  reveal keeps its read-only copy in %LOCALAPPDATA%\\FileDO\\reveal\\<random>\\\n")
	b.WriteString("  and removes it when the program lets go of it, or at the next FileDO start.\n")
	b.WriteString("  Executables and scripts are never started: they are only extracted.\n\n")

	b.WriteString(strings.Repeat("═", 79) + "\n")
	b.WriteString("CROSS-CUTTING OPTIONS & RUN MODES:\n")
	for _, so := range cat.SharedOptions {
		meta := so.Kind
		if rng := formatRangeBounds(so.Min, so.Max, so.Unit); rng != "" {
			meta += ", " + rng
		} else if len(so.Values) > 0 {
			meta += ": " + strings.Join(so.Values, "|")
		}
		fmt.Fprintf(&b, "  %-18s (%s) → %s\n", so.Spelling, meta, so.Tooltip)
	}

	b.WriteString("\nEXIT CODES (unified across all operations):\n")
	for _, ec := range cat.ExitCodes {
		fmt.Fprintf(&b, "  %-3d → %s\n", ec.Code, ec.Label)
	}
	for _, note := range cat.ExitCodeNotes {
		fmt.Fprintf(&b, "  %s\n", note)
	}

	b.WriteString("\nHELP & SUPPORT:\n")
	b.WriteString("  filedo.exe -?                  → Show quick help summary\n")
	b.WriteString("  filedo.exe help                → Show full reference (this screen)\n")
	b.WriteString("  filedo.exe help <command>      → Detailed card for one command\n")
	b.WriteString("  filedo.exe <command> --help    → Detailed card for one command\n")
	b.WriteString("  filedo.exe help reasons        → Every reason word of an answer, with its meaning\n")
	b.WriteString("  filedo.exe help exit-codes     → Exit codes with their verdict words\n")
	b.WriteString("  Website: https://serzhyale.github.io/FileDO/\n")
	b.WriteString("  GitHub:  https://github.com/SerZhyAle/FileDO\n")
	return b.String()
}

// helpCommandSummary is the compact per-command index entry emitted by family
// and top-level `help --json` responses; callers inspect full parameter schemas,
// targets, safety metadata, exit codes and examples with `filedo help <cmd> --json`.
type helpCommandSummary struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Family       string   `json:"family"`
	Group        string   `json:"group"`
	Grammar      string   `json:"grammar"`
	Aliases      []string `json:"aliases"`
	Synopsis     string   `json:"synopsis"`
	Short        string   `json:"short"`
	Summary      string   `json:"summary"`
	SupportsJSON bool     `json:"supportsJson"`
}

func summarizeHelpCommand(c *helpCommand) helpCommandSummary {
	aliases := c.Aliases
	if aliases == nil {
		aliases = []string{}
	}
	return helpCommandSummary{
		ID:           c.ID,
		Name:         c.Name,
		Family:       c.Family,
		Group:        c.Group,
		Grammar:      c.Grammar,
		Aliases:      aliases,
		Synopsis:     c.Synopsis,
		Short:        c.Short,
		Summary:      c.Summary,
		SupportsJSON: c.Capabilities.SupportsJSON,
	}
}

func resolveCommandSharedOptions(cmd *helpCommand, cat *helpCatalog) []helpSharedOption {
	out := make([]helpSharedOption, 0, len(cmd.SharedOptionRefs))
	for _, ref := range cmd.SharedOptionRefs {
		if so, ok := cat.sharedByID[ref]; ok && so != nil {
			out = append(out, *so)
		}
	}
	return out
}

func resolveCommandTargetKinds(cmd *helpCommand, cat *helpCatalog) []helpTargetKind {
	seen := make(map[string]bool, len(cmd.Targets))
	out := make([]helpTargetKind, 0, len(cmd.Targets))
	for _, t := range cmd.Targets {
		if seen[t.Kind] {
			continue
		}
		if tk, ok := cat.targetByID[t.Kind]; ok && tk != nil {
			seen[t.Kind] = true
			out = append(out, *tk)
		}
	}
	return out
}

// buildHelpQueryPayload builds the structured `data` and `numbers` maps for
// `filedo help <query> --json`, `filedo <query> --help --json`, `filedo query help --json`,
// and `filedo <app-command> --help --json`.
func buildHelpQueryPayload(tokens []string) (map[string]interface{}, map[string]interface{}, bool, error) {
	cat, err := loadHelpCatalog()
	if err != nil {
		return nil, nil, false, err
	}
	if isReasonsQuery(tokens) {
		data, numbers := reasonsHelpPayload(cat)
		return data, numbers, true, nil
	}
	if isExitCodesQuery(tokens) {
		data, numbers := exitCodesHelpPayload(cat)
		return data, numbers, true, nil
	}
	cmd, fam, famCmds, ok := lookupHelpEntry(cat, tokens)
	if !ok {
		return nil, nil, false, nil
	}
	query := strings.TrimSpace(strings.Join(tokens, " "))
	if cmd != nil {
		sharedOpts := resolveCommandSharedOptions(cmd, cat)
		targetKinds := resolveCommandTargetKinds(cmd, cat)
		groupLabel := cat.groupLabel[cmd.Group]
		data := map[string]interface{}{
			"kind":          "command",
			"query":         query,
			"product":       cat.Product,
			"cliVersion":    cat.CLIVersion,
			"groupLabel":    groupLabel,
			"command":       cmd,
			"sharedOptions": sharedOpts,
			"targetKinds":   targetKinds,
		}
		if siblings := sameWordSiblingCommands(cat, cmd); len(siblings) > 0 {
			related := make([]helpCommandSummary, 0, len(siblings))
			for i := range siblings {
				related = append(related, summarizeHelpCommand(&siblings[i]))
			}
			data["relatedCommands"] = related
		}
		numbers := map[string]interface{}{
			"parameterCount":    len(cmd.Parameters),
			"sharedOptionCount": len(sharedOpts),
			"exampleCount":      len(cmd.Examples),
		}
		return data, numbers, true, nil
	}
	summaries := make([]helpCommandSummary, 0, len(famCmds))
	for i := range famCmds {
		summaries = append(summaries, summarizeHelpCommand(&famCmds[i]))
	}
	data := map[string]interface{}{
		"kind":       "family",
		"query":      query,
		"product":    cat.Product,
		"cliVersion": cat.CLIVersion,
		"family":     fam,
		"commands":   summaries,
	}
	numbers := map[string]interface{}{
		"commandCount": len(summaries),
	}
	return data, numbers, true, nil
}

// buildHelpOverviewPayload builds the structured `data` and `numbers` maps for
// bare `filedo help --json` (`mode: "full"`) and short help `filedo ?|-?|/?|--help --json`
// (`mode: "short"`).
func buildHelpOverviewPayload(short bool) (map[string]interface{}, map[string]interface{}, error) {
	cat, err := loadHelpCatalog()
	if err != nil {
		return nil, nil, err
	}
	mode := "full"
	if short {
		mode = "short"
	}
	summaries := make([]helpCommandSummary, 0, len(cat.Commands))
	for i := range cat.Commands {
		summaries = append(summaries, summarizeHelpCommand(&cat.Commands[i]))
	}
	data := map[string]interface{}{
		"kind":          "overview",
		"mode":          mode,
		"product":       cat.Product,
		"cliVersion":    cat.CLIVersion,
		"version":       version,
		"groups":        cat.Groups,
		"families":      cat.Families,
		"targetKinds":   cat.TargetKinds,
		"sharedOptions": cat.SharedOptions,
		"exitCodes":     cat.ExitCodes,
		"safetyBadges":  cat.SafetyBadges,
		"commands":      summaries,
	}
	numbers := map[string]interface{}{
		"commandCount":      len(summaries),
		"familyCount":       len(cat.Families),
		"groupCount":        len(cat.Groups),
		"sharedOptionCount": len(cat.SharedOptions),
	}
	return data, numbers, nil
}

// recordHelpQueryJSON records a structured help query into the active run
// outcome so finishRun emits the uniform one-line `--json` answer. Returns
// (false, nil) when the query matches no command or family.
func recordHelpQueryJSON(tokens, args []string) (bool, error) {
	data, numbers, found, err := buildHelpQueryPayload(tokens)
	if err != nil {
		beginRun(runActs, "help", "", args)
		runFailure(err)
		return true, err
	}
	if !found {
		return false, nil
	}
	beginRun(runActs, "help", "", args)
	for k, v := range numbers {
		runNumber(k, v)
	}
	runSetData(data)
	return true, nil
}

// recordHelpOverviewJSON records the top-level structured help overview into
// the active run outcome so finishRun emits the uniform one-line `--json` answer.
func recordHelpOverviewJSON(short bool, args []string) error {
	data, numbers, err := buildHelpOverviewPayload(short)
	beginRun(runActs, "help", "", args)
	if err != nil {
		runFailure(err)
		return err
	}
	for k, v := range numbers {
		runNumber(k, v)
	}
	runSetData(data)
	return nil
}

func parseOptionalJSONFlag(tok string) (isFlag bool, enabled bool, invalid bool, badVal string) {
	trimmed := strings.TrimSpace(tok)
	low := strings.ToLower(trimmed)
	if low == "--json" {
		return true, true, false, ""
	}
	if strings.HasPrefix(low, "--json=") {
		rawVal := trimmed[len("--json="):]
		switch strings.ToLower(rawVal) {
		case "true":
			return true, true, false, ""
		case "false":
			return true, false, false, ""
		default:
			return true, true, true, rawVal
		}
	}
	return false, false, false, ""
}

func emitStandaloneHelpJSON(out io.Writer, status, verdict string, exitCode int, reason, message string, numbers, data map[string]interface{}, startedAt time.Time) {
	if out == nil {
		return
	}
	now := time.Now()
	elapsedMs := now.Sub(startedAt).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	ans := machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       "help",
		Status:        status,
		Verdict:       verdict,
		ExitCode:      exitCode,
		Reason:        reason,
		Message:       strings.TrimSpace(message),
		ElapsedMs:     elapsedMs,
		StartedAt:     startedAt.UTC().Format(time.RFC3339Nano),
		FinishedAt:    now.UTC().Format(time.RFC3339Nano),
		Numbers:       numbers,
		Data:          data,
		Next:          deriveDefaultNext(Verdict(verdict), exitCode, reason, strings.TrimSpace(message), nil),
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ans); err != nil {
		fallback := machineAnswer{
			SchemaVersion: SchemaVersion,
			Command:       "help",
			Status:        status,
			Verdict:       verdict,
			ExitCode:      exitCode,
			Reason:        reason,
			ElapsedMs:     elapsedMs,
		}
		b.Reset()
		enc = json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(fallback)
	}
	_, _ = io.WriteString(out, b.String())
}

// tryAppCommandHelp handles `<app-command> --help [--json]` (and reversed flag
// order, plus `-help`, `-h`, `-?`, `/?` and `--json=true|false`) ahead of pipe
// forwarding, emitting either the text help card or the uniform one-line
// `machineAnswer` JSON help card on appCmdOut.
func tryAppCommandHelp(e *appCmdEntry, rest []string) (bool, int) {
	if e == nil {
		return false, 0
	}
	// `job stop --id 5 --help`: the options before it do not hide the question.
	var forms []string
	for len(rest)+len(forms) > 2 {
		last := rest[len(rest)-1]
		if isJSON, _, _, _ := parseOptionalJSONFlag(last); isJSON && len(forms) == 0 {
			forms, rest = []string{last}, rest[:len(rest)-1]
			continue
		}
		if !isCommandHelpFlag(last) || slices.Contains(rest, "--") {
			return false, 0
		}
		rest = append([]string{last}, forms...)
		forms = nil
	}
	rest = append(rest[:len(rest):len(rest)], forms...)
	jsonMode := false
	invalidJSON := false
	invalidJSONVal := ""
	switch len(rest) {
	case 1:
		if !isCommandHelpFlag(rest[0]) {
			return false, 0
		}
	case 2:
		if isCommandHelpFlag(rest[0]) {
			isFlag, enabled, invalid, badVal := parseOptionalJSONFlag(rest[1])
			if !isFlag {
				return false, 0
			}
			jsonMode = enabled
			invalidJSON = invalid
			invalidJSONVal = badVal
		} else if isCommandHelpFlag(rest[1]) {
			isFlag, enabled, invalid, badVal := parseOptionalJSONFlag(rest[0])
			if !isFlag && optionTakesValue(rest[0]) {
				return false, 0
			}
			jsonMode = enabled
			invalidJSON = invalid
			invalidJSONVal = badVal
		} else {
			return false, 0
		}
	default:
		return false, 0
	}

	if invalidJSON {
		emitStandaloneHelpJSON(appCmdOut, "refused", string(VerdictNotProven), 10, reasonBadArgument,
			fmt.Sprintf("--json takes true or false, not %q", invalidJSONVal), nil, nil, time.Now())
		return true, 10
	}

	if jsonMode {
		startedAt := time.Now()
		data, numbers, found, err := buildHelpQueryPayload(strings.Fields(e.Name))
		if err != nil {
			emitStandaloneHelpJSON(appCmdOut, "not-proven", string(VerdictNotProven), 2, "not-proven", err.Error(), nil, nil, startedAt)
			return true, 2
		}
		if !found {
			emitStandaloneHelpJSON(appCmdOut, "refused", string(VerdictNotProven), 10, reasonBadArgument,
				fmt.Sprintf("Unknown command %q. Run 'filedo -?' or 'filedo commands' to list commands.", e.Name), nil, nil, startedAt)
			return true, 10
		}
		emitStandaloneHelpJSON(appCmdOut, "done", string(VerdictDone), 0, "", "", numbers, data, startedAt)
		return true, 0
	}

	if card, ok := renderHelpForQuery(strings.Fields(e.Name)); ok {
		fmt.Fprintln(appCmdOut, card)
		return true, 0
	}
	return false, 0
}
