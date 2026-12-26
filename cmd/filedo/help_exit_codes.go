package main

import (
	"fmt"
	"strings"
)

// isExitCodesQuery reports whether the help query asks for the exit codes (FILEDO-1315).
func isExitCodesQuery(tokens []string) bool {
	return len(tokens) == 1 && strings.EqualFold(strings.TrimSpace(tokens[0]), "exit-codes")
}

// renderExitCodesHelp is the text of `filedo help exit-codes`.
func renderExitCodesHelp(cat *helpCatalog) string {
	var b strings.Builder
	b.WriteString("EXIT CODES - the process code and the verdict word that goes with it:\n\n")
	for _, ec := range cat.ExitCodes {
		fmt.Fprintf(&b, "  %-3d %-12s %s\n", ec.Code, ec.Verdict, ec.Label)
	}
	b.WriteString("\n")
	for _, note := range cat.ExitCodeNotes {
		fmt.Fprintf(&b, "  %s\n", note)
	}
	return b.String()
}

// exitCodesHelpPayload is `data` and `numbers` of `filedo help exit-codes --json`.
func exitCodesHelpPayload(cat *helpCatalog) (map[string]interface{}, map[string]interface{}) {
	data := map[string]interface{}{
		"kind":       "exit-codes",
		"query":      "exit-codes",
		"product":    cat.Product,
		"cliVersion": cat.CLIVersion,
		"exitCodes":  cat.ExitCodes,
		"notes":      cat.ExitCodeNotes,
	}
	return data, map[string]interface{}{"exitCodeCount": len(cat.ExitCodes)}
}
