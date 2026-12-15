package main

import (
	"context"
	"fmt"
	"strings"
)

type queryCollector func(context.Context, []string) (map[string]any, []string, error)

var queryCollectors = map[string]queryCollector{
	"system":    querySystem,
	"cpu":       queryCPU,
	"processes": queryProcesses,
	"drives":    queryDrives,
	"devices":   queryDevices,
	"git":       queryGit,
	"vm":        queryVM,
}

// stripQueryNoHist drops bare nohist / no_history tokens from query arguments
// before any "--" separator while keeping values of value-taking query options
// (--name, --class, --limit) intact (FILEDO-0338).
func stripQueryNoHist(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	endOpts := false
	sawNoHist := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			out = append(out, tok)
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				sawNoHist = true
				continue
			}
			low := strings.ToLower(tok)
			if (low == "--name" || low == "--class" || low == "--limit") && i+1 < len(args) {
				out = append(out, tok, args[i+1])
				i++
				continue
			}
		}
		out = append(out, tok)
	}
	return out, sawNoHist
}

func handleQueryCommand(args []string, hl *HistoryLogger) error {
	args, sawNoHist := stripQueryNoHist(args)
	if sawNoHist && hl != nil {
		hl.enabled = false
	}
	if len(args) == 1 && (strings.EqualFold(args[0], "help") || isHelpWord(args[0])) {
		if !pendingRunModes.IsDefault() {
			err := validateRunModes("query", pendingRunModes)
			beginRun(runActs, "query", "", append([]string{"query"}, args...))
			return err
		}
		if jsonOutputMode {
			return refuseUnsupportedJSON("query", args, "Use filedo commands --json for machine-readable help")
		}
		if text, ok := renderHelpForQuery([]string{"query"}); ok {
			fmt.Println(text)
		}
		return nil
	}

	topic := ""
	if len(args) > 0 {
		topic = strings.ToLower(args[0])
	}
	command := strings.TrimSpace("query " + topic)
	hl.SetCommand("query", topic, command)
	beginRun(runActs, command, "", append([]string{"query"}, args...))
	if isDryRun() {
		return refuseDryRunOnReadOnly("query", "reading system facts is read-only")
	}
	if perr := refusePlanOutUnsupported("query"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes(command)
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err := queryRequest(topic, args); err != nil {
		return err
	}
	ctx := inspectContext()
	if ctx.Err() != nil {
		return nil
	}

	data, lines, err := queryCollectors[topic](ctx, args[1:])
	runSetData(data)
	if !jsonOutputMode {
		for _, line := range lines {
			fmt.Println(line)
		}
	}
	if ctx.Err() != nil {
		return nil // finishRun records the caller stop
	}
	return err
}

func queryRequest(topic string, args []string) error {
	if queryCollectors[topic] == nil {
		return exitClassf(10, "Unknown query topic %q. Run filedo query help", topic)
	}
	if len(args) > 1 {
		switch topic {
		case "system", "cpu", "drives":
			return exitClassf(10, "query %s accepts no arguments. Run filedo query help", topic)
		}
	}
	return nil
}

func queryFilter(args []string, option string) (string, error) {
	if len(args) == 0 {
		return "", nil
	}
	if len(args) != 2 || !strings.EqualFold(args[0], option) || strings.TrimSpace(args[1]) == "" {
		return "", exitClassf(10, "Expected %s with one non-empty value. Run filedo query help", option)
	}
	return args[1], nil
}
