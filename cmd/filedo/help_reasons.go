package main

import (
	"fmt"
	"strings"
)

// helpReason is one entry of the catalog's reason token list (FILEDO-1314).
type helpReason struct {
	Token   string `json:"token"`
	Meaning string `json:"meaning"`
}

// isReasonsQuery reports whether the help query asks for the reason tokens.
func isReasonsQuery(tokens []string) bool {
	return len(tokens) == 1 && strings.EqualFold(strings.TrimSpace(tokens[0]), "reasons")
}

// renderReasonsHelp is the text of `filedo help reasons`.
func renderReasonsHelp(cat *helpCatalog) string {
	var b strings.Builder
	b.WriteString("REASON TOKENS - the word FileDO writes where an answer says why:\n\n")
	for _, r := range cat.Reasons {
		fmt.Fprintf(&b, "  %-28s %s\n", r.Token, r.Meaning)
	}
	return b.String()
}

// reasonsHelpPayload is `data` and `numbers` of `filedo help reasons --json`.
func reasonsHelpPayload(cat *helpCatalog) (map[string]interface{}, map[string]interface{}) {
	data := map[string]interface{}{
		"kind":       "reasons",
		"query":      "reasons",
		"product":    cat.Product,
		"cliVersion": cat.CLIVersion,
		"reasons":    cat.Reasons,
	}
	return data, map[string]interface{}{"reasonCount": len(cat.Reasons)}
}
