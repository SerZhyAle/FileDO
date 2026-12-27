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
	"firmware":  queryFirmware,
	"processes": queryProcesses,
	"memory":    queryMemory,
	"drives":    queryDrives,
	"devices":   queryDevices,
	"git":       queryGit,
	"vm":        queryVM,
	"past":      queryPast,
	"path":      queryPath,
	"env":       queryEnv,
	"apps":      queryApps,
	"registry":  queryRegistry,
	"services":  queryServices,
	"tasks":     queryTasks,
	"events":    queryEvents,
	"ports":     queryPorts,
	"adapters":  queryAdapters,
	"neighbors": queryNeighbors,
	"dns":       queryDNS,

	"certificates": queryCertificates,
}

// queryValueOptions are the query options that take the next word as their value.
var queryValueOptions = map[string]bool{
	"--name": true, "--class": true, "--limit": true, "--last": true, "--from": true, "--to": true,
	"--text": true, "--path": true, "--match": true, "--scope": true, "--source": true, "--value": true,
	"--state": true, "--log": true, "--level": true, "--id": true,
	"--cmdline": true, "--pid": true, "--top": true, "--sample": true,
	"--protocol": true, "--port": true, "--address": true, "--range": true, "--host": true,
	"--type": true, "--timeout": true, "--group": true,
	"--store": true, "--subject": true,
}

// stripQueryNoHist drops bare nohist / no_history tokens from query arguments
// before any "--" separator while keeping the values of queryValueOptions intact
// (FILEDO-0338, FILEDO-1029).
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
			if queryValueOptions[strings.ToLower(tok)] && i+1 < len(args) {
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
	if len(args) > 0 && strings.EqualFold(args[0], "load") {
		args = append([]string{"past", "load"}, args[1:]...)
	}
	if len(args) == 1 && (strings.EqualFold(args[0], "help") || isHelpWord(args[0])) {
		if hl != nil {
			hl.enabled = false
		}
		if !pendingRunModes.IsDefault() {
			err := validateRunModes("query", pendingRunModes)
			beginRun(runActs, "query", "", append([]string{"query"}, args...))
			return err
		}
		if jsonOutputMode {
			_, err := recordHelpQueryJSON([]string{"query"}, append([]string{"query"}, args...))
			return err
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
		case "system", "cpu", "firmware", "drives":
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
