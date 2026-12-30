//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"filedo/cmdmask"
	"filedo/shellops"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

// `filedo shell` (FILEDO-2027) exposes the Windows shellops package over the
// unified CLI outcome/JSON contract with dry-run previews, non-bypassable
// confirmations, credential-safe drive connect, and history payload redaction.

const (
	shellUsage = "Expected shell open|reveal|shortcut|recycle|handler|drive|clipboard ... Run filedo help shell"
)

// Injectable seams defaulting to shellops.* so CLI tests never launch GUI
// windows or mutate host desktop state unexpectedly.
var (
	shellOpenFn               = shellops.Open
	shellRevealFn             = shellops.Reveal
	shellQueryHandlerFn       = shellops.QueryHandler
	shellReadShortcutFn       = shellops.ReadShortcut
	shellCreateShortcutFn     = shellops.CreateShortcut
	shellUpdateShortcutFn     = shellops.UpdateShortcut
	shellListRecycleBinFn     = shellops.ListRecycleBin
	shellRestoreRecycleItemFn = shellops.RestoreRecycleItem
	shellEmptyRecycleBinFn    = shellops.EmptyRecycleBin
	shellListMappedDrivesFn   = shellops.ListMappedDrives
	shellConnectDriveFn       = shellops.ConnectMappedDrive
	shellDisconnectDriveFn    = shellops.DisconnectMappedDrive
	shellReadClipboardFn      = shellops.ReadClipboard
	shellWriteClipboardFn     = shellops.WriteClipboard
	shellClearClipboardFn     = shellops.ClearClipboard
	shellPromptPasswordFn     = defaultShellPromptPassword
)

func defaultShellPromptPassword(username, remote string) (string, error) {
	if jsonOutputMode || !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", &jsonRefusalError{
			code:   12,
			reason: reasonNeedsPerson,
			err:    errors.New("interactive password prompt requires a terminal; use --password-env <VAR> instead"),
		}
	}
	label := remote
	if username != "" {
		label = username + "@" + remote
	}
	fmt.Fprintf(os.Stderr, "Password for %s: ", label)
	pw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	defer clear(pw)
	return string(pw), nil
}

// mapShellOpsError translates shellops sentinel errors into outcome.go exit
// codes and machine-readable refusal reasons.
func mapShellOpsError(err error) error {
	if err == nil {
		return nil
	}
	var jr *jsonRefusalError
	if errors.As(err, &jr) {
		return err
	}
	var ec *exitClassError
	if errors.As(err, &ec) {
		return err
	}
	switch {
	case errors.Is(err, shellops.ErrConfirmationRequired):
		return &jsonRefusalError{code: 10, reason: reasonNeedsConfirmation, err: err}
	case errors.Is(err, shellops.ErrInvalidTarget):
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: err}
	case errors.Is(err, shellops.ErrNotFound):
		return &jsonRefusalError{code: 11, reason: "not-found", err: err}
	case errors.Is(err, shellops.ErrOversized):
		return &jsonRefusalError{code: 10, reason: reasonFileTooLarge, err: err}
	case errors.Is(err, shellops.ErrSecretDetected):
		return &jsonRefusalError{code: 12, reason: "secret-detected", err: err}
	case errors.Is(err, windows.ERROR_ACCESS_DENIED), errors.Is(err, os.ErrPermission):
		return &jsonRefusalError{code: 12, reason: reasonPermission, err: err}
	case errors.Is(err, shellops.ErrRefused):
		msg := strings.ToLower(err.Error())
		reason := reasonProtectedTarget
		if strings.Contains(msg, "already exists") || strings.Contains(msg, "overwrite") {
			reason = reasonConflict
		}
		return &jsonRefusalError{code: 10, reason: reason, err: err}
	default:
		return err
	}
}

func shellStructToMap(v interface{}) (map[string]interface{}, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func shellStripNoHist(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	saw := false
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			out = append(out, tok)
			continue
		}
		if !endOpts && isNoHistToken(tok) {
			saw = true
			continue
		}
		out = append(out, tok)
	}
	return out, saw
}

func shellNextFlagValue(args []string, i *int, flagName string, hasEq bool, eqVal string) (string, error) {
	if hasEq {
		return eqVal, nil
	}
	if *i+1 >= len(args) {
		return "", exitClassf(10, "%s requires a value", flagName)
	}
	*i++
	return args[*i], nil
}

func shellParseShowCmd(raw string) (int32, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "normal":
		return shellops.ShowCmdNormal, nil
	case "minimized", "min":
		return shellops.ShowCmdMinimized, nil
	case "maximized", "max":
		return shellops.ShowCmdMaximized, nil
	case "hidden", "hide":
		return shellops.ShowCmdHidden, nil
	default:
		return 0, exitClassf(10, "invalid --show value %q (expected normal, minimized, maximized, or hidden)", raw)
	}
}

func shellBegin(hl *HistoryLogger, command, safeTarget string, fullArgs []string, noHist bool, readOnly bool) (func(), error) {
	if noHist && hl != nil {
		hl.enabled = false
	}
	hl.SetCommand("shell", safeTarget, command)
	beginRun(runActs, command, safeTarget, append([]string{"shell"}, fullArgs...))
	if readOnly && isDryRun() {
		return func() {}, refuseDryRunOnReadOnly(command, command+" is read-only")
	}
	if err := refusePlanOutUnsupported(command); err != nil {
		return func() {}, err
	}
	restoreModes, rmErr := applyPendingRunModes(command)
	if rmErr != nil {
		return func() {}, rmErr
	}
	return restoreModes, nil
}

func handleShellCommand(rawArgs []string, hl *HistoryLogger) error {
	args, noHist := shellStripNoHist(rawArgs)
	if len(args) == 0 {
		usageFailure("shell", append([]string{"shell"}, rawArgs...), "%s", shellUsage)
		return exitClassf(10, "%s", shellUsage)
	}
	sub := strings.ToLower(args[0])
	rest := args[1:]

	switch sub {
	case "open":
		return handleShellOpen(rest, rawArgs, noHist, hl)
	case "reveal":
		return handleShellReveal(rest, rawArgs, noHist, hl)
	case "handler":
		return handleShellHandler(rest, rawArgs, noHist, hl)
	case "shortcut":
		if len(rest) == 0 {
			usageFailure("shell shortcut", append([]string{"shell"}, rawArgs...), "Expected shell shortcut read|create|update ...")
			return exitClassf(10, "Expected shell shortcut read|create|update ...")
		}
		action := strings.ToLower(rest[0])
		switch action {
		case "read":
			return handleShellShortcutRead(rest[1:], rawArgs, noHist, hl)
		case "create":
			return handleShellShortcutCreate(rest[1:], rawArgs, noHist, hl)
		case "update":
			return handleShellShortcutUpdate(rest[1:], rawArgs, noHist, hl)
		default:
			usageFailure("shell shortcut", append([]string{"shell"}, rawArgs...), "Unknown shell shortcut action %q (expected read, create, or update)", rest[0])
			return exitClassf(10, "Unknown shell shortcut action %q (expected read, create, or update)", rest[0])
		}
	case "recycle":
		if len(rest) == 0 {
			usageFailure("shell recycle", append([]string{"shell"}, rawArgs...), "Expected shell recycle list|restore|empty ...")
			return exitClassf(10, "Expected shell recycle list|restore|empty ...")
		}
		action := strings.ToLower(rest[0])
		switch action {
		case "list":
			return handleShellRecycleList(rest[1:], rawArgs, noHist, hl)
		case "restore":
			return handleShellRecycleRestore(rest[1:], rawArgs, noHist, hl)
		case "empty":
			return handleShellRecycleEmpty(rest[1:], rawArgs, noHist, hl)
		default:
			usageFailure("shell recycle", append([]string{"shell"}, rawArgs...), "Unknown shell recycle action %q (expected list, restore, or empty)", rest[0])
			return exitClassf(10, "Unknown shell recycle action %q (expected list, restore, or empty)", rest[0])
		}
	case "drive":
		if len(rest) == 0 {
			usageFailure("shell drive", append([]string{"shell"}, rawArgs...), "Expected shell drive list|connect|disconnect ...")
			return exitClassf(10, "Expected shell drive list|connect|disconnect ...")
		}
		action := strings.ToLower(rest[0])
		switch action {
		case "list":
			return handleShellDriveList(rest[1:], rawArgs, noHist, hl)
		case "connect":
			return handleShellDriveConnect(rest[1:], rawArgs, noHist, hl)
		case "disconnect":
			return handleShellDriveDisconnect(rest[1:], rawArgs, noHist, hl)
		default:
			usageFailure("shell drive", append([]string{"shell"}, rawArgs...), "Unknown shell drive action %q (expected list, connect, or disconnect)", rest[0])
			return exitClassf(10, "Unknown shell drive action %q (expected list, connect, or disconnect)", rest[0])
		}
	case "clipboard":
		if len(rest) == 0 {
			usageFailure("shell clipboard", append([]string{"shell"}, rawArgs...), "Expected shell clipboard read|write|clear ...")
			return exitClassf(10, "Expected shell clipboard read|write|clear ...")
		}
		action := strings.ToLower(rest[0])
		switch action {
		case "read":
			return handleShellClipboardRead(rest[1:], rawArgs, noHist, hl)
		case "write":
			return handleShellClipboardWrite(rest[1:], rawArgs, noHist, hl)
		case "clear":
			return handleShellClipboardClear(rest[1:], rawArgs, noHist, hl)
		default:
			usageFailure("shell clipboard", append([]string{"shell"}, rawArgs...), "Unknown shell clipboard action %q (expected read, write, or clear)", rest[0])
			return exitClassf(10, "Unknown shell clipboard action %q (expected read, write, or clear)", rest[0])
		}
	default:
		usageFailure("shell", append([]string{"shell"}, rawArgs...), "Unknown shell subcommand %q. %s", args[0], shellUsage)
		return exitClassf(10, "Unknown shell subcommand %q. %s", args[0], shellUsage)
	}
}

func handleShellOpen(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell open"
	var req shellops.OpenRequest
	var words []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			key, eqVal, hasEq := strings.Cut(tok, "=")
			lk := strings.ToLower(key)
			switch lk {
			case "--verb":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Verb = v
			case "--params", "--parameters":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Parameters = v
			case "--working-dir", "--workdir":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.WorkingDir = v
			case "--show":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				sc, err := shellParseShowCmd(v)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.ShowCmd = sc
			default:
				err := exitClassf(10, "unknown option %q for %s", tok, cmd)
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			continue
		}
		words = append(words, tok)
	}
	if len(words) != 1 {
		err := exitClassf(10, "usage: filedo shell open <target> [--verb <v>] [--params <p>] [--working-dir <d>] [--show <normal|minimized|maximized|hidden>] [--dry-run]")
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	req.Target = words[0]
	req.DryRun = isDryRun()
	safeTarget := cmdmask.Mask(req.Target)
	restore, err := shellBegin(hl, cmd, safeTarget, rawArgs, noHist, false)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellOpenFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runSetData(data)
	if !jsonOutputMode {
		verb := res.Verb
		if verb == "" {
			verb = shellops.DefaultVerb
		}
		if res.DryRun {
			fmt.Printf("Dry run: would open %s (%s)\n", res.Resolved, verb)
		} else {
			fmt.Printf("Opened %s (%s)\n", res.Resolved, verb)
		}
		if res.Session.HeadlessWarning != "" {
			fmt.Fprintf(os.Stderr, "Warning: %s\n", res.Session.HeadlessWarning)
		}
	}
	return nil
}

func handleShellReveal(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell reveal"
	var req shellops.RevealRequest
	var words []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			key, eqVal, hasEq := strings.Cut(tok, "=")
			switch strings.ToLower(key) {
			case "--app":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.App = v
			default:
				err := exitClassf(10, "unknown option %q for %s", tok, cmd)
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			continue
		}
		words = append(words, tok)
	}
	if len(words) != 1 {
		err := exitClassf(10, "usage: filedo shell reveal <path> [--app <auto|commander|explorer>] [--dry-run]")
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	req.Path = words[0]
	req.DryRun = isDryRun()
	safeTarget := cmdmask.Mask(req.Path)
	restore, err := shellBegin(hl, cmd, safeTarget, rawArgs, noHist, false)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellRevealFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runSetData(data)
	if !jsonOutputMode {
		if res.DryRun {
			fmt.Printf("Dry run: would reveal %s in %s (%s)\n", res.Resolved, res.UsedApp, res.Executable)
		} else {
			fmt.Printf("Revealed %s in %s\n", res.Resolved, res.UsedApp)
		}
		if res.Session.HeadlessWarning != "" {
			fmt.Fprintf(os.Stderr, "Warning: %s\n", res.Session.HeadlessWarning)
		}
	}
	return nil
}

func handleShellHandler(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell handler"
	var req shellops.HandlerRequest
	var words []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			key, eqVal, hasEq := strings.Cut(tok, "=")
			switch strings.ToLower(key) {
			case "--verb":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Verb = v
			default:
				err := exitClassf(10, "unknown option %q for %s", tok, cmd)
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			continue
		}
		words = append(words, tok)
	}
	if len(words) != 1 {
		err := exitClassf(10, "usage: filedo shell handler <target> [--verb <v>]")
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	req.Target = words[0]
	safeTarget := cmdmask.Mask(req.Target)
	restore, err := shellBegin(hl, cmd, safeTarget, rawArgs, noHist, true)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellQueryHandlerFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runSetData(data)
	if !jsonOutputMode {
		fmt.Printf("%s (%s): %s\n", res.QueryKey, res.Verb, firstNonEmpty(res.Executable, res.FriendlyAppName, res.Command, res.ProgID))
	}
	return nil
}

func handleShellShortcutRead(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell shortcut read"
	var words []string
	endOpts := false
	for _, tok := range args {
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			err := exitClassf(10, "unknown option %q for %s", tok, cmd)
			usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
			return err
		}
		words = append(words, tok)
	}
	if len(words) != 1 {
		err := exitClassf(10, "usage: filedo shell shortcut read <path>")
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	safeTarget := cmdmask.Mask(words[0])
	restore, err := shellBegin(hl, cmd, safeTarget, rawArgs, noHist, true)
	if err != nil {
		return err
	}
	defer restore()
	info, err := shellReadShortcutFn(words[0])
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(info)
	if err != nil {
		return err
	}
	runSetData(data)
	if !jsonOutputMode {
		fmt.Println(info.Summary)
	}
	return nil
}

func handleShellShortcutCreate(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell shortcut create"
	var req shellops.CreateShortcutRequest
	var words []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			key, eqVal, hasEq := strings.Cut(tok, "=")
			switch strings.ToLower(key) {
			case "--target", "--target-path":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.TargetPath = v
			case "--args", "--arguments":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Arguments = v
			case "--working-dir", "--workdir":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.WorkingDir = v
			case "--description", "--desc":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Description = v
			case "--icon", "--icon-path":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.IconPath = v
			case "--icon-index":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				n, perr := strconv.ParseInt(strings.TrimSpace(v), 10, 32)
				if perr != nil {
					err = exitClassf(10, "invalid --icon-index %q: %v", v, perr)
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.IconIndex = int32(n)
			case "--window-style":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.WindowStyle = v
			case "--overwrite":
				if hasEq {
					b, berr := strconv.ParseBool(strings.TrimSpace(eqVal))
					if berr != nil {
						err := exitClassf(10, "invalid --overwrite value %q", eqVal)
						usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
						return err
					}
					req.Overwrite = b
				} else {
					req.Overwrite = true
				}
			default:
				err := exitClassf(10, "unknown option %q for %s", tok, cmd)
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			continue
		}
		words = append(words, tok)
	}
	if len(words) != 1 || strings.TrimSpace(req.TargetPath) == "" {
		err := exitClassf(10, "usage: filedo shell shortcut create <path> --target <p> [--args <a>] [--working-dir <d>] [--description <desc>] [--icon <p>] [--icon-index <n>] [--window-style <normal|minimized|maximized|hidden>] [--overwrite] [--dry-run]")
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	req.Path = words[0]
	req.DryRun = isDryRun()
	safeTarget := cmdmask.Mask(req.Path)
	restore, err := shellBegin(hl, cmd, safeTarget, rawArgs, noHist, false)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellCreateShortcutFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runSetData(data)
	if !jsonOutputMode {
		fmt.Println(res.Summary)
	}
	return nil
}

func handleShellShortcutUpdate(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell shortcut update"
	var req shellops.UpdateShortcutRequest
	changed := false
	var words []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			key, eqVal, hasEq := strings.Cut(tok, "=")
			switch strings.ToLower(key) {
			case "--target", "--target-path":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.TargetPath = &v
				changed = true
			case "--args", "--arguments":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Arguments = &v
				changed = true
			case "--working-dir", "--workdir":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.WorkingDir = &v
				changed = true
			case "--description", "--desc":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Description = &v
				changed = true
			case "--icon", "--icon-path":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.IconPath = &v
				changed = true
			case "--icon-index":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				n, perr := strconv.ParseInt(strings.TrimSpace(v), 10, 32)
				if perr != nil {
					err = exitClassf(10, "invalid --icon-index %q: %v", v, perr)
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				val := int32(n)
				req.IconIndex = &val
				changed = true
			case "--window-style":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.WindowStyle = &v
				changed = true
			default:
				err := exitClassf(10, "unknown option %q for %s", tok, cmd)
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			continue
		}
		words = append(words, tok)
	}
	if len(words) != 1 || !changed {
		err := exitClassf(10, "usage: filedo shell shortcut update <path> (at least one of --target, --args, --working-dir, --description, --icon, --icon-index, --window-style) [--dry-run]")
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	req.Path = words[0]
	req.DryRun = isDryRun()
	safeTarget := cmdmask.Mask(req.Path)
	restore, err := shellBegin(hl, cmd, safeTarget, rawArgs, noHist, false)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellUpdateShortcutFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runSetData(data)
	if !jsonOutputMode {
		fmt.Println(res.Summary)
	}
	return nil
}

func handleShellRecycleList(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell recycle list"
	var req shellops.RecycleListRequest
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !strings.HasPrefix(tok, "-") {
			err := exitClassf(10, "unexpected argument %q for %s", tok, cmd)
			usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
			return err
		}
		key, eqVal, hasEq := strings.Cut(tok, "=")
		switch strings.ToLower(key) {
		case "--drive":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.Drive = v
		case "--match":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.Match = v
		case "--limit":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			n, perr := strconv.Atoi(strings.TrimSpace(v))
			if perr != nil || n < 0 {
				err = exitClassf(10, "invalid --limit %q", v)
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.Limit = n
		default:
			err := exitClassf(10, "unknown option %q for %s", tok, cmd)
			usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
			return err
		}
	}
	restore, err := shellBegin(hl, cmd, req.Drive, rawArgs, noHist, true)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellListRecycleBinFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runNumber("totalCount", res.TotalCount)
	runNumber("totalBytes", res.TotalBytes)
	runSetData(data)
	if !jsonOutputMode {
		fmt.Printf("Recycle Bin: %d item(s), %d bytes\n", res.TotalCount, res.TotalBytes)
		for _, it := range res.Items {
			fmt.Printf("  %s  %d  %s\n", it.ID, it.SizeBytes, it.OriginalPath)
		}
	}
	return nil
}

func handleShellRecycleRestore(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell recycle restore"
	var req shellops.RecycleRestoreRequest
	var words []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			key, eqVal, hasEq := strings.Cut(tok, "=")
			switch strings.ToLower(key) {
			case "--id":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.ID = v
			case "--original-path":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.OriginalPath = v
			case "--target-dir":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.TargetDir = v
			case "--drive":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Drive = v
			default:
				err := exitClassf(10, "unknown option %q for %s", tok, cmd)
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			continue
		}
		words = append(words, tok)
	}
	if len(words) == 1 && req.ID == "" {
		req.ID = words[0]
	} else if len(words) > 0 {
		err := exitClassf(10, "usage: filedo shell recycle restore [--id <id>] [--original-path <path>] [--target-dir <dir>] [--drive <X:>] [--dry-run]")
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	if req.ID == "" && req.OriginalPath == "" {
		err := exitClassf(10, "shell recycle restore requires --id or --original-path")
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	req.DryRun = isDryRun()
	safeTarget := firstNonEmpty(req.ID, cmdmask.Mask(req.OriginalPath))
	restore, err := shellBegin(hl, cmd, safeTarget, rawArgs, noHist, false)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellRestoreRecycleItemFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runSetData(data)
	if !jsonOutputMode {
		if res.DryRun {
			fmt.Printf("Dry run: would restore %s to %s\n", res.Item.ID, res.DestinationPath)
		} else {
			fmt.Printf("Restored %s to %s\n", res.Item.ID, res.DestinationPath)
		}
	}
	return nil
}

func handleShellRecycleEmpty(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell recycle empty"
	var req shellops.RecycleEmptyRequest
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !strings.HasPrefix(tok, "-") {
			err := exitClassf(10, "unexpected argument %q for %s", tok, cmd)
			usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
			return err
		}
		key, eqVal, hasEq := strings.Cut(tok, "=")
		switch strings.ToLower(key) {
		case "--drive":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.Drive = v
		case "--confirm":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.Confirm = v
		case "--force":
			req.Force = true
		case "--yes", "-y":
			req.Yes = true
		default:
			err := exitClassf(10, "unknown option %q for %s", tok, cmd)
			usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
			return err
		}
	}
	req.DryRun = isDryRun()
	restore, err := shellBegin(hl, cmd, req.Drive, rawArgs, noHist, false)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellEmptyRecycleBinFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runNumber("itemCount", res.ItemCount)
	runNumber("totalBytes", res.TotalBytes)
	runSetData(data)
	if !jsonOutputMode {
		if res.DryRun {
			fmt.Printf("Dry run: would empty %d item(s) (%d bytes)\n", res.ItemCount, res.TotalBytes)
		} else {
			fmt.Printf("Emptied Recycle Bin: %d item(s) (%d bytes)\n", res.ItemCount, res.TotalBytes)
		}
	}
	return nil
}

func handleShellDriveList(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell drive list"
	if len(args) > 0 {
		err := exitClassf(10, "unexpected argument %q for %s", args[0], cmd)
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	restore, err := shellBegin(hl, cmd, "", rawArgs, noHist, true)
	if err != nil {
		return err
	}
	defer restore()
	drives, err := shellListMappedDrivesFn()
	if err != nil {
		return mapShellOpsError(err)
	}
	data := map[string]interface{}{
		"drives": drives,
		"count":  len(drives),
	}
	runNumber("count", len(drives))
	runSetData(data)
	if !jsonOutputMode {
		fmt.Printf("Mapped drives: %d\n", len(drives))
		for _, d := range drives {
			fmt.Printf("  %-3s  %s (%s)\n", d.Drive, d.Remote, d.Scope)
		}
	}
	return nil
}

func handleShellDriveConnect(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell drive connect"
	var req shellops.ConnectDriveRequest
	wantPrompt := false
	var words []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			key, eqVal, hasEq := strings.Cut(tok, "=")
			switch strings.ToLower(key) {
			case "--password", "-p", "--pass":
				// Never echo the password value in the error or history.
				if !hasEq && i+1 < len(args) {
					i++
				}
				err := exitClassf(10, "an inline password is not accepted; use --password-env <VAR> or --prompt")
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			case "--drive":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Drive = v
			case "--username", "--user":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Username = v
			case "--password-env":
				v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
				if err != nil {
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.PasswordEnv = v
			case "--persistent":
				if hasEq {
					b, berr := strconv.ParseBool(strings.TrimSpace(eqVal))
					if berr != nil {
						err := exitClassf(10, "invalid --persistent value %q", eqVal)
						usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
						return err
					}
					req.Persistent = b
				} else {
					req.Persistent = true
				}
			case "--prompt":
				wantPrompt = true
			default:
				err := exitClassf(10, "unknown option %q for %s", tok, cmd)
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			continue
		}
		words = append(words, tok)
	}
	if len(words) != 1 {
		err := exitClassf(10, "usage: filedo shell drive connect <remote> [--drive <X:|*>] [--username <u>] [--password-env <VAR>] [--persistent] [--prompt] [--dry-run]")
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	req.Remote = words[0]
	req.DryRun = isDryRun()
	if wantPrompt {
		if req.PasswordEnv != "" {
			err := exitClassf(10, "use either --password-env or --prompt, not both")
			usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
			return err
		}
		if !req.DryRun && (jsonOutputMode || !term.IsTerminal(int(os.Stdin.Fd()))) {
			restore, err := shellBegin(hl, cmd, cmdmask.Mask(req.Remote), rawArgs, noHist, false)
			if err != nil {
				return err
			}
			defer restore()
			return &jsonRefusalError{
				code:   12,
				reason: reasonNeedsPerson,
				err:    errors.New("interactive password prompt requires a terminal; use --password-env <VAR> instead"),
			}
		}
		req.Prompt = shellPromptPasswordFn
	}
	restore, err := shellBegin(hl, cmd, cmdmask.Mask(req.Remote), rawArgs, noHist, false)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellConnectDriveFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runSetData(data)
	if !jsonOutputMode {
		fmt.Println(res.Summary)
	}
	return nil
}

func handleShellDriveDisconnect(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell drive disconnect"
	var req shellops.DisconnectDriveRequest
	var words []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			key, eqVal, hasEq := strings.Cut(tok, "=")
			switch strings.ToLower(key) {
			case "--update-profile":
				if hasEq {
					b, berr := strconv.ParseBool(strings.TrimSpace(eqVal))
					if berr != nil {
						err := exitClassf(10, "invalid --update-profile value %q", eqVal)
						usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
						return err
					}
					req.UpdateProfile = b
				} else {
					req.UpdateProfile = true
				}
			case "--force":
				if hasEq {
					b, berr := strconv.ParseBool(strings.TrimSpace(eqVal))
					if berr != nil {
						err := exitClassf(10, "invalid --force value %q", eqVal)
						usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
						return err
					}
					req.Force = b
				} else {
					req.Force = true
				}
			default:
				err := exitClassf(10, "unknown option %q for %s", tok, cmd)
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			continue
		}
		words = append(words, tok)
	}
	if len(words) != 1 {
		err := exitClassf(10, "usage: filedo shell drive disconnect <target> [--update-profile] [--force] [--dry-run]")
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	req.Target = words[0]
	req.DryRun = isDryRun()
	restore, err := shellBegin(hl, cmd, cmdmask.Mask(req.Target), rawArgs, noHist, false)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellDisconnectDriveFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runSetData(data)
	if !jsonOutputMode {
		fmt.Println(res.Summary)
	}
	return nil
}

func shellGuardrailInt(v int64, flagName string) (int, error) {
	if v <= 0 {
		return 0, nil
	}
	maxInt := int64(^uint(0) >> 1)
	if v > maxInt {
		return 0, exitClassf(10, "%s exceeds maximum supported value", flagName)
	}
	return int(v), nil
}

func handleShellClipboardRead(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell clipboard read"
	var req shellops.ClipboardReadRequest
	caps := activeGuardrails()
	if mb, err := shellGuardrailInt(caps.MaxBytes, "--max-bytes"); err != nil {
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	} else {
		req.MaxBytes = mb
	}
	if mf, err := shellGuardrailInt(caps.MaxFiles, "--max-files"); err != nil {
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	} else {
		req.MaxFiles = mf
	}
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !strings.HasPrefix(tok, "-") {
			err := exitClassf(10, "unexpected argument %q for %s", tok, cmd)
			usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
			return err
		}
		key, eqVal, hasEq := strings.Cut(tok, "=")
		switch strings.ToLower(key) {
		case "--format":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.Format = v
		case "--secret-mode":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.SecretMode = v
		default:
			err := exitClassf(10, "unknown option %q for %s", tok, cmd)
			usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
			return err
		}
	}
	// Never place clipboard content or target into history.json.
	restore, err := shellBegin(hl, cmd, "", rawArgs, noHist, true)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellReadClipboardFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runNumber("byteCount", res.ByteCount)
	runNumber("fileCount", res.FileCount)
	runSetData(data)
	if !jsonOutputMode {
		switch res.Format {
		case shellops.ClipboardFormatEmpty:
			fmt.Println("(clipboard empty)")
		case shellops.ClipboardFormatFiles:
			for _, f := range res.Files {
				fmt.Println(f)
			}
		default:
			fmt.Println(res.Text)
		}
		if res.SecretWarning {
			fmt.Fprintf(os.Stderr, "Warning: possible secret detected (%s)\n", strings.Join(res.SecretCategories, ", "))
		}
	}
	return nil
}

func handleShellClipboardWrite(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell clipboard write"
	var req shellops.ClipboardWriteRequest
	caps := activeGuardrails()
	if mb, err := shellGuardrailInt(caps.MaxBytes, "--max-bytes"); err != nil {
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	} else {
		req.MaxBytes = mb
	}
	if mf, err := shellGuardrailInt(caps.MaxFiles, "--max-files"); err != nil {
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	} else {
		req.MaxFiles = mf
	}
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !strings.HasPrefix(tok, "-") {
			err := exitClassf(10, "unexpected argument %q for %s", tok, cmd)
			usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
			return err
		}
		key, eqVal, hasEq := strings.Cut(tok, "=")
		switch strings.ToLower(key) {
		case "--text":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.Text = v
		case "--file", "--files":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.Files = append(req.Files, v)
		case "--format":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.Format = v
		case "--secret-mode":
			v, err := shellNextFlagValue(args, &i, key, hasEq, eqVal)
			if err != nil {
				usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
				return err
			}
			req.SecretMode = v
		case "--private":
			if hasEq {
				b, berr := strconv.ParseBool(strings.TrimSpace(eqVal))
				if berr != nil {
					err := exitClassf(10, "invalid --private value %q", eqVal)
					usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
					return err
				}
				req.Private = b
			} else {
				req.Private = true
			}
		default:
			err := exitClassf(10, "unknown option %q for %s", tok, cmd)
			usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
			return err
		}
	}
	req.DryRun = isDryRun()
	// Never place clipboard content or target into history.json.
	restore, err := shellBegin(hl, cmd, "", rawArgs, noHist, false)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellWriteClipboardFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runNumber("byteCount", res.ByteCount)
	runNumber("fileCount", res.FileCount)
	runSetData(data)
	if !jsonOutputMode {
		if res.DryRun {
			fmt.Printf("Dry run: would write %s (%d bytes, %d files) to clipboard\n", res.Format, res.ByteCount, res.FileCount)
		} else {
			fmt.Printf("Wrote %s (%d bytes, %d files) to clipboard\n", res.Format, res.ByteCount, res.FileCount)
		}
		if res.SecretWarning {
			fmt.Fprintf(os.Stderr, "Warning: possible secret detected (%s)\n", strings.Join(res.SecretCategories, ", "))
		}
	}
	return nil
}

func handleShellClipboardClear(args, rawArgs []string, noHist bool, hl *HistoryLogger) error {
	const cmd = "shell clipboard clear"
	if len(args) > 0 {
		err := exitClassf(10, "unexpected argument %q for %s", args[0], cmd)
		usageFailure(cmd, append([]string{"shell"}, rawArgs...), "%v", err)
		return err
	}
	req := shellops.ClipboardClearRequest{DryRun: isDryRun()}
	restore, err := shellBegin(hl, cmd, "", rawArgs, noHist, false)
	if err != nil {
		return err
	}
	defer restore()
	res, err := shellClearClipboardFn(req)
	if err != nil {
		return mapShellOpsError(err)
	}
	data, err := shellStructToMap(res)
	if err != nil {
		return err
	}
	runSetData(data)
	if !jsonOutputMode {
		if res.DryRun {
			fmt.Println("Dry run: would clear clipboard")
		} else {
			fmt.Println("Clipboard cleared")
		}
	}
	return nil
}
