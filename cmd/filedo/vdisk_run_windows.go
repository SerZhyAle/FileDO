//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fdsec"
	"filedo/vdisk"
)

// Scoped virtual disk run session (`filedo vd run <container> <steps>` /
// `filedo <file.fdd> run <steps>`): mounts the container on an automatic or
// explicit drive letter, runs one FileDO command or an inline chain with
// chain with `{root}`/`{drive}` session bindings, persists changes on success
// (or discards dirty RAM writes via `nosave` on failure/stop), retries busy
// unmount with Restart Manager / PnP holder diagnostics, and optionally
// verifies the container after unmount.

const defaultVdRunUnmountRetry = 5 * time.Second

// vdRunStepError signals that an inner step failed or was stopped after its
// exact verdict and exit code were already recorded onto currentRun via
// executeBatchStepWithHistory. reportVdError avoids overwriting that exit class.
type vdRunStepError struct {
	err error
}

func (e *vdRunStepError) Error() string { return e.err.Error() }
func (e *vdRunStepError) Unwrap() error { return e.err }

// vdRunSessionContext holds the active mount coordinates exposed to inner step
// placeholders (`{root}`, `{vd.root}`, `{drive}`, `{vd.path}`, `{vd.id}`, ..).
type vdRunSessionContext struct {
	ContainerPath string
	ContainerID   string
	DriveLetter   string
	MountPath     string
}

type vdRunLifecycle struct {
	mount       func(path string, info vdisk.Info, letter string, ro bool, cred []byte, credSrc credArg, batch bool) (vdRunMountResult, error)
	save        func(row vdMountRow, batch bool) (vdRunSaveResult, error)
	unmount     func(row vdMountRow, force, nosave, batch bool) (alive bool, how string, res vdResult, err error)
	verify      func(path string, cred fdsec.Credential, credSrc credArg) (vdRunVerifyResult, error)
	now         func() time.Time
	sleep       func(time.Duration)
	findHolders func(mountRoot string) []waitHolder
	letterFree  func(letter string) bool
	isElevated  func() bool
}

var vdRunHooks = vdRunLifecycle{
	mount:       vdMountSession,
	save:        vdSaveSession,
	unmount:     vdUnmountOne,
	verify:      vdVerifySession,
	now:         time.Now,
	sleep:       time.Sleep,
	findHolders: vdRunFindMountHolders,
	letterFree:  letterFree,
	isElevated:  func() bool { return windows.GetCurrentProcessToken().IsElevated() },
}

type vdRunOptions struct {
	container    string
	cred         credArg
	letter       string
	explicitRO   bool
	explicitRW   bool
	verify       bool
	noVerify     bool
	nosave       bool
	noRepair     bool
	forceUnmount bool
	unmountRetry time.Duration
	hasRetryFlag bool
	chain        chainOptions
}

var vdRunOptionWords = map[string]bool{
	"ro": true, "readonly": true, "--ro": true, "--readonly": true,
	"rw": true, "readwrite": true, "--rw": true, "--readwrite": true,
	"verify": true, "--verify": true, "-verify": true,
	"--no-verify": true, "-no-verify": true, "no-verify": true,
	"nosave": true, "--nosave": true, "-nosave": true,
	"force": true, "--force": true, "-force": true, "-y": true, "--yes": true,
	"--force-unmount": true, "-force-unmount": true,
	"--overwrite": true, "--no-undo": true, "--permanent": true,
	"--continue-on-error": true, "-continue-on-error": true,
	"--stop-on-error": true, "-stop-on-error": true,
	"--fail-fast": true, "-fail-fast": true,
	"--stdin": true, "-stdin": true, "-": true,
	"nohist": true, "no_history": true,
}

func vdRunValueFlagTakesNext(key string) bool {
	switch key {
	case "as", "--drive", "-drive", "--letter", "-letter", "--as-drive", "-as-drive",
		"--unmount-retry", "-unmount-retry",
		"--as", "-as", "--name", "-name",
		"--require", "-require", "--gate", "-gate",
		"--file", "-file", "--detail-file", "-detail-file":
		return true
	}
	return false
}

// parseVdRunArgs parses `filedo vd run <container> [options] <steps...>` without
// inspecting files on disk or mutating process state.
func parseVdRunArgs(args []string) (vdRunOptions, error) {
	opts := vdRunOptions{
		unmountRetry: defaultVdRunUnmountRetry,
		chain:        chainOptions{inputMode: "inline"},
	}
	if len(args) < 1 {
		return opts, vdUsagef("vd run needs a container and at least one step: filedo vd run <container.fdd> [ro|rw] [verify] [as X:] <step...>")
	}
	opts.container = args[0]
	if err := vdRefuseCredentialSlot("container slot", opts.container); err != nil {
		return opts, err
	}

	var pos []string
	stepBuildersStarted := false
	endOpts := false
	lastInline := -1

	for i := 1; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			pos = append(pos, args[i+1:]...)
			break
		}
		if endOpts {
			pos = append(pos, arg)
			continue
		}

		// Once unquoted positional command tokens start, preserve trailing tokens
		// verbatim unless --step/--as/--require builders are being used.
		if len(pos) > 0 && !stepBuildersStarted {
			pos = append(pos, arg)
			continue
		}

		if a, ok := credentialToken(arg); ok {
			if opts.cred.given() {
				return opts, vdUsagef("one credential per container: give p:, pf:, pe: or k: once")
			}
			opts.cred = a
			continue
		}

		key, inlineVal, hasEq := splitFlagToken(arg)
		low := strings.ToLower(arg)
		switch {
		case low == "nohist" || low == "no_history":
			continue
		case low == "ro" || low == "readonly" || key == "--ro" || key == "--readonly" || key == "-ro":
			if hasEq {
				b, berr := parseBoolFlagValue(key, inlineVal, true)
				if berr != nil {
					return opts, vdUsagef("%v", berr)
				}
				opts.explicitRO = b
			} else {
				opts.explicitRO = true
			}
			continue
		case low == "rw" || low == "readwrite" || key == "--rw" || key == "--readwrite" || key == "-rw":
			if hasEq {
				b, berr := parseBoolFlagValue(key, inlineVal, true)
				if berr != nil {
					return opts, vdUsagef("%v", berr)
				}
				opts.explicitRW = b
			} else {
				opts.explicitRW = true
			}
			continue
		case low == "verify" || key == "--verify" || key == "-verify":
			if hasEq {
				b, berr := parseBoolFlagValue(key, inlineVal, true)
				if berr != nil {
					return opts, vdUsagef("%v", berr)
				}
				opts.verify = b
			} else {
				opts.verify = true
			}
			continue
		case low == "no-verify" || key == "--no-verify" || key == "-no-verify":
			// verify stays as it was said: both words together are refused below.
			opts.noVerify = true
			continue
		case low == vdAutoRepairOptOutWord:
			opts.noRepair = true
			continue
		case low == "nosave" || key == "--nosave" || key == "-nosave":
			opts.nosave = true
			continue
		case low == "force" || key == "--force-unmount" || key == "-force-unmount":
			opts.forceUnmount = true
			continue
		case low == "-y" || key == "--yes":
			opts.forceUnmount = true
			continue
		case low == "as" || key == "--drive" || key == "-drive" || key == "--letter" || key == "-letter" || key == "--as-drive" || key == "-as-drive":
			val, verr := consumeFlagValue(args, &i, arg, inlineVal, hasEq)
			if verr != nil {
				return opts, vdUsagef("%s needs a drive letter from D: to Z:", arg)
			}
			l := strings.ToUpper(strings.TrimRight(strings.TrimSpace(val), `:\/`))
			if len(l) != 1 || l[0] < 'D' || l[0] > 'Z' {
				return opts, vdUsagef("drive letter %q must be from D: to Z:", val)
			}
			opts.letter = l + ":"
			continue
		case key == "--unmount-retry" || key == "-unmount-retry":
			val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if verr != nil {
				return opts, vdUsagef("%s requires a duration", key)
			}
			d, derr := parseLockRetryDuration(val)
			if derr != nil {
				return opts, vdUsagef("invalid %s duration: %v", key, derr)
			}
			opts.unmountRetry = d
			opts.hasRetryFlag = true
			continue
		case arg == "-":
			opts.chain.fromStdin = true
			stepBuildersStarted = true
			continue
		case key == "--stdin" || key == "-stdin":
			if hasEq {
				b, berr := parseBoolFlagValue(key, inlineVal, true)
				if berr != nil {
					return opts, vdUsagef("%v", berr)
				}
				opts.chain.fromStdin = b
			} else {
				opts.chain.fromStdin = true
			}
			stepBuildersStarted = true
			continue
		case key == "--file" || key == "-file":
			val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if verr != nil || strings.TrimSpace(val) == "" {
				return opts, vdUsagef("%s requires a file path", key)
			}
			if opts.chain.fromFile != "" {
				return opts, vdUsagef("%s may be specified only once", key)
			}
			opts.chain.fromFile = strings.TrimSpace(val)
			stepBuildersStarted = true
			continue
		case key == "--detail-file" || key == "-detail-file":
			val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if verr != nil || strings.TrimSpace(val) == "" {
				return opts, vdUsagef("%s requires a file path", key)
			}
			opts.chain.detailFile = strings.TrimSpace(val)
			continue
		case key == "--overwrite" || key == "--force":
			opts.chain.overwrite = true
			if key == "--force" {
				opts.forceUnmount = true
			}
			continue
		case key == "--no-undo" || key == "--permanent":
			opts.chain.noUndo = true
			continue
		case key == "--continue-on-error" || key == "-continue-on-error":
			if hasEq {
				b, berr := parseBoolFlagValue(key, inlineVal, true)
				if berr != nil {
					return opts, vdUsagef("%v", berr)
				}
				opts.chain.continueOnError = b
			} else {
				opts.chain.continueOnError = true
			}
			opts.chain.explicitErrorMode = true
			continue
		case key == "--stop-on-error" || key == "-stop-on-error" || key == "--fail-fast" || key == "-fail-fast":
			if hasEq {
				b, berr := parseBoolFlagValue(key, inlineVal, true)
				if berr != nil {
					return opts, vdUsagef("%v", berr)
				}
				opts.chain.continueOnError = !b
			} else {
				opts.chain.continueOnError = false
			}
			opts.chain.explicitErrorMode = true
			continue
		case key == "--step" || key == "-step":
			val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if verr != nil || strings.TrimSpace(val) == "" {
				return opts, vdUsagef("%s requires a command string", key)
			}
			opts.chain.inlineStepBuilders = append(opts.chain.inlineStepBuilders, chainRawStep{rawLine: val})
			lastInline = len(opts.chain.inlineStepBuilders) - 1
			stepBuildersStarted = true
			continue
		case key == "--as" || key == "-as" || key == "--name" || key == "-name":
			val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if verr != nil || strings.TrimSpace(val) == "" {
				return opts, vdUsagef("%s requires a step name", key)
			}
			if lastInline < 0 {
				return opts, vdUsagef("%s must follow a --step or inline step", key)
			}
			if opts.chain.inlineStepBuilders[lastInline].name != "" {
				return opts, vdUsagef("step %d already has name %q", lastInline+1, opts.chain.inlineStepBuilders[lastInline].name)
			}
			opts.chain.inlineStepBuilders[lastInline].name = strings.TrimSpace(val)
			continue
		case key == "--require" || key == "-require" || key == "--gate" || key == "-gate":
			val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if verr != nil || strings.TrimSpace(val) == "" {
				return opts, vdUsagef("%s requires a gate expression", key)
			}
			if lastInline < 0 {
				return opts, vdUsagef("%s must follow a --step or inline step", key)
			}
			opts.chain.inlineStepBuilders[lastInline].gateExprs = append(opts.chain.inlineStepBuilders[lastInline].gateExprs, splitChainGateList(val)...)
			continue
		case strings.HasPrefix(arg, "-"):
			return opts, vdUsagef("unknown option %q for vd run", arg)
		default:
			if stepBuildersStarted {
				if strings.TrimSpace(arg) == "" {
					return opts, vdUsagef("inline step cannot be empty")
				}
				opts.chain.inlineStepBuilders = append(opts.chain.inlineStepBuilders, chainRawStep{rawLine: arg})
				lastInline = len(opts.chain.inlineStepBuilders) - 1
			} else {
				pos = append(pos, arg)
			}
		}
	}

	if opts.explicitRO && opts.explicitRW {
		return opts, vdUsagef("ro and rw cannot be combined on vd run")
	}
	if opts.verify && opts.noVerify {
		return opts, vdUsagef("verify and --no-verify cannot be combined on vd run")
	}
	if opts.chain.fromStdin && opts.chain.fromFile != "" {
		return opts, vdUsagef("cannot combine stdin (-) with --file")
	}
	if (opts.chain.fromStdin || opts.chain.fromFile != "") && (len(opts.chain.inlineStepBuilders) > 0 || len(pos) > 0) {
		return opts, vdUsagef("cannot combine inline steps with stdin or --file")
	}

	if len(pos) > 0 {
		if len(pos) == 1 {
			if strings.TrimSpace(pos[0]) == "" {
				return opts, vdUsagef("vd run step cannot be empty")
			}
			opts.chain.inlineStepBuilders = append(opts.chain.inlineStepBuilders, chainRawStep{rawLine: pos[0]})
		} else if vdRunPositionalLooksLikeMultiStep(pos) {
			for _, p := range pos {
				if strings.TrimSpace(p) == "" {
					return opts, vdUsagef("vd run step cannot be empty")
				}
				opts.chain.inlineStepBuilders = append(opts.chain.inlineStepBuilders, chainRawStep{rawLine: p})
			}
		} else {
			opts.chain.inlineStepBuilders = append(opts.chain.inlineStepBuilders, chainRawStep{args: pos})
		}
	}

	switch {
	case opts.chain.fromStdin:
		opts.chain.inputMode = "stdin"
	case opts.chain.fromFile != "":
		opts.chain.inputMode = "file"
	default:
		opts.chain.inputMode = "inline"
		if len(opts.chain.inlineStepBuilders) == 0 {
			return opts, vdUsagef("vd run requires at least one step (use positional step(s), --step <cmd>, '-' for stdin, or --file <path>)")
		}
	}
	return opts, nil
}

func vdRunPositionalLooksLikeMultiStep(pos []string) bool {
	if len(pos) < 2 {
		return false
	}
	first := pos[0]
	if strings.ContainsAny(first, " \t") {
		return true
	}
	low := strings.ToLower(first)
	if strings.HasPrefix(low, "as:") || strings.HasPrefix(low, "name:") ||
		strings.HasPrefix(low, "require:") || strings.HasPrefix(low, "gate:") {
		return true
	}
	if vdRunLooksLikeSingleCommand(pos) {
		return false
	}
	return true
}

func vdRunLooksLikeSingleCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	first := args[0]
	if isFiledoProgramWord(first) && len(args) > 1 {
		args = args[1:]
		first = args[0]
	}
	if verbOf(first) != "" {
		return true
	}
	if len(args) >= 2 && (isOperationWord(args[1]) || isFdsecOp(args[1]) || vdClaims(args)) {
		return true
	}
	return false
}

func isVdRunSessionToken(expr string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(expr)) {
	case "root", "vd.root", "mount", "vd.mount":
		return "root", true
	case "drive", "vd.drive", "letter", "vd.letter":
		return "drive", true
	case "vd.path", "vd.container":
		return "container", true
	case "vd.id":
		return "id", true
	}
	return "", false
}

func vdRunSessionTokenValue(kind string, sess vdRunSessionContext, followedBySep bool) string {
	drive := strings.TrimRight(strings.TrimSpace(sess.DriveLetter), `\/`)
	if drive == "" && len(sess.MountPath) >= 2 && sess.MountPath[1] == ':' {
		drive = strings.ToUpper(sess.MountPath[:2])
	}
	switch kind {
	case "root":
		base := sess.MountPath
		if base == "" {
			base = drive + `\`
		}
		if followedBySep {
			return strings.TrimRight(base, `\/`)
		}
		return base
	case "drive":
		return drive
	case "container":
		return sess.ContainerPath
	case "id":
		return sess.ContainerID
	}
	return ""
}

// scanVdRunPlaceholders validates session and step-to-step placeholders inside
// one argument and returns the synthetic argument for preflight parsing.
func scanVdRunPlaceholders(arg string, curIdx int, priorNames map[string]int, sess vdRunSessionContext) (synthetic string, isStepPlaceholder bool, hasMountToken bool, mountTokenKind string, err error) {
	var b strings.Builder
	for i := 0; i < len(arg); {
		if arg[i] == '{' {
			if i+1 < len(arg) && arg[i+1] == '{' {
				b.WriteByte('{')
				i += 2
				continue
			}
			end := -1
			for j := i + 1; j < len(arg); j++ {
				if arg[j] == '{' {
					break
				}
				if arg[j] == '}' {
					end = j
					break
				}
			}
			if end > i+1 {
				expr := arg[i+1 : end]
				if kind, ok := isVdRunSessionToken(expr); ok {
					followedBySep := end+1 < len(arg) && (arg[end+1] == '\\' || arg[end+1] == '/')
					b.WriteString(vdRunSessionTokenValue(kind, sess, followedBySep))
					if kind == "root" || kind == "drive" {
						hasMountToken = true
						if mountTokenKind == "" {
							mountTokenKind = kind
						}
					}
					i = end + 1
					continue
				}
				if strings.Contains(expr, ".") {
					if _, _, perr := parseChainPlaceholderExpr(expr, curIdx, priorNames); perr != nil {
						return "", false, false, "", perr
					}
					isStepPlaceholder = true
					b.WriteString(chainPlaceholderArg)
					i = end + 1
					continue
				}
			}
		} else if arg[i] == '}' && i+1 < len(arg) && arg[i+1] == '}' {
			b.WriteByte('}')
			i += 2
			continue
		}
		b.WriteByte(arg[i])
		i++
	}
	return b.String(), isStepPlaceholder, hasMountToken, mountTokenKind, nil
}

func resolveVdRunStepArgs(step chainStepSpec, sess vdRunSessionContext, completed map[int]chainStepRecord, byName map[string]int) (resolved []string, hiddenPaths []string, err error) {
	resolved = make([]string, 0, len(step.Args))
	seenHidden := make(map[string]bool)
	for _, arg := range step.Args {
		var b strings.Builder
		for i := 0; i < len(arg); {
			if arg[i] == '{' {
				if i+1 < len(arg) && arg[i+1] == '{' {
					b.WriteByte('{')
					i += 2
					continue
				}
				end := -1
				for j := i + 1; j < len(arg); j++ {
					if arg[j] == '{' {
						break
					}
					if arg[j] == '}' {
						end = j
						break
					}
				}
				if end > i+1 {
					expr := arg[i+1 : end]
					if kind, ok := isVdRunSessionToken(expr); ok {
						followedBySep := end+1 < len(arg) && (arg[end+1] == '\\' || arg[end+1] == '/')
						b.WriteString(vdRunSessionTokenValue(kind, sess, followedBySep))
						i = end + 1
						continue
					}
					if strings.Contains(expr, ".") {
						targetIdx, fieldPath, perr := parseChainPlaceholderExpr(expr, step.Index, byName)
						if perr != nil {
							return nil, nil, perr
						}
						rec, ok := completed[targetIdx]
						if !ok {
							return nil, nil, &jsonRefusalError{
								code:   10,
								reason: reasonMissingBinding,
								err:    fmt.Errorf("step %d cannot bind {%s}: step %d did not complete", step.Index, expr, targetIdx),
							}
						}
						val, isHidden, found := lookupChainField(rec, fieldPath)
						if !found || val == "" {
							return nil, nil, &jsonRefusalError{
								code:   10,
								reason: reasonMissingBinding,
								err:    fmt.Errorf("step %d cannot bind {%s}: step %d produced no %q value", step.Index, expr, targetIdx, fieldPath),
							}
						}
						if isHidden && !seenHidden[val] {
							seenHidden[val] = true
							hiddenPaths = append(hiddenPaths, val)
						}
						b.WriteString(val)
						i = end + 1
						continue
					}
				}
			} else if arg[i] == '}' && i+1 < len(arg) && arg[i+1] == '}' {
				b.WriteByte('}')
				i += 2
				continue
			}
			b.WriteByte(arg[i])
			i++
		}
		resolved = append(resolved, b.String())
	}
	return resolved, hiddenPaths, nil
}

func stripStepCrossFlagsForAnalysis(args []string) []string {
	stripped := args
	if f, _, err := extractDryRunFlags(stripped); err == nil {
		stripped = f
	}
	if f, _, err := extractLockRetryFlags(stripped); err == nil {
		stripped = f
	}
	if f, _, err := extractAtomicFlags(stripped); err == nil {
		stripped = f
	}
	if f, _, err := extractGuardrailFlags(stripped); err == nil {
		stripped = f
	}
	if f, _, err := extractResumeFlags(stripped); err == nil {
		stripped = f
	}
	if f, _, err := extractRunModeFlags(stripped); err == nil {
		stripped = f
	}
	return stripped
}

func argTargetsMountedVolume(rawArg string, explicitLetter string) bool {
	if strings.Contains(rawArg, "{") && strings.Contains(rawArg, "}") {
		// Any session root/drive placeholder or dynamic step placeholder might
		// resolve inside the mounted volume.
		return true
	}
	if explicitLetter != "" {
		prefix := strings.ToUpper(strings.TrimRight(explicitLetter, `\/`)) + ":"
		up := strings.ToUpper(strings.TrimSpace(rawArg))
		if strings.HasPrefix(up, prefix) {
			return true
		}
	}
	return false
}

// vdRunStepsAreReadOnly returns true only when every inner step is provably
// read-only against the mounted virtual disk.
func vdRunStepsAreReadOnly(steps []chainStepSpec, explicitLetter string) bool {
	if len(steps) == 0 {
		return false
	}
	for _, st := range steps {
		if !vdRunSingleStepIsReadOnly(st.Args, explicitLetter) {
			return false
		}
	}
	return true
}

func vdRunSingleStepIsReadOnly(origArgs []string, explicitLetter string) bool {
	stripped := stripStepCrossFlagsForAnalysis(origArgs)
	if len(stripped) == 0 {
		return false
	}
	first := stripped[0]
	if len(stripped) >= 2 && isFdsecOp(stripped[1]) {
		return false
	}
	if vdClaims(stripped) {
		v, ok := vdVerbOf(stripped[1])
		if !ok {
			return false
		}
		switch v.name {
		case "info", "verify", "list", "status", "disks":
			return true
		}
		return false
	}

	verb := verbOf(first)
	if verb == "" {
		if len(stripped) >= 2 && isOperationWord(stripped[1]) {
			opName, _ := canonicalGenericOp(stripped[1], stripped[2:])
			return opName == "info" || opName == "short"
		}
		if len(stripped) == 1 {
			return true
		}
		return false
	}

	rest := stripped[1:]
	switch verb {
	case "list", "sizes", "holders", "exists", "text-info", "read-text", "find-text", "check", "query", "wait", "hist", "receipt":
		return true
	case "data":
		return len(rest) >= 1 && chainHasWord(rest[:1], "validate", "get", "query")
	case "device", "folder", "file", "network":
		if len(rest) < 2 {
			return true
		}
		opName, _ := canonicalGenericOp(rest[1], rest[2:])
		return opName == "info" || opName == "short"
	case "hash":
		for _, a := range rest {
			key, _, _ := splitFlagToken(strings.ToLower(a))
			if key == "--write" || key == "-write" || key == "--out" || key == "-out" {
				return false
			}
		}
		return true
	case "compare":
		for _, a := range rest {
			low := strings.ToLower(a)
			if low == "del" || low == "delete" {
				return false
			}
		}
		return true
	case "check-duplicates":
		for _, a := range rest {
			key, _, _ := splitFlagToken(strings.ToLower(a))
			switch key {
			case "del", "delete", "move", "mv", "archive-del", "--archive-del", "archive-delete", "--archive-delete":
				return false
			}
		}
		return true
	case "select":
		synth := make([]string, len(rest))
		for i, a := range rest {
			if strings.Contains(a, "{") && strings.Contains(a, "}") {
				synth[i] = chainPlaceholderArg
			} else {
				synth[i] = a
			}
		}
		parsed, err := parseSelectArgs(synth, time.Now())
		if err != nil {
			return false
		}
		switch parsed.action {
		case "list", "info", "sizes", "read-text", "text-info":
			return true
		case "hash":
			return parsed.hashOpts == nil || parsed.hashOpts.writePath == ""
		}
		return false
	case "backup":
		return len(rest) >= 1 && strings.EqualFold(rest[0], "verify")
	case "fdsec":
		if len(rest) < 1 {
			return false
		}
		sub := strings.ToLower(rest[0])
		return sub == "info" || sub == "verify"
	case "vd":
		if len(rest) < 1 {
			return false
		}
		if v, ok := vdVerbOf(rest[0]); ok {
			switch v.name {
			case "info", "verify", "list", "status", "disks":
				return true
			}
		}
		return false
	case "copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy":
		if len(rest) < 2 {
			return false
		}
		// Copy out of the container to an outside host path is read-only;
		// copy into the mounted drive (or a dynamic target) needs read-write.
		return !argTargetsMountedVolume(rest[1], explicitLetter)
	default:
		return false
	}
}

func isBareMountRootToken(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
		return false
	}
	inner := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	kind, ok := isVdRunSessionToken(inner)
	return ok && (kind == "root" || kind == "drive")
}

func preflightVdRunSteps(opts *vdRunOptions, info vdisk.Info, path string) (bool, error) {
	if info.Profile == vdisk.ProfileSealed && opts.explicitRW {
		return false, vdUsagef("%s is a sealed read-only container and cannot be mounted read-write", path)
	}
	if opts.nosave && info.Profile != vdisk.ProfileRAM {
		return false, vdUsagef("nosave is for a ram container; %s is %s and writes directly to its file", path, info.Profile)
	}

	synthDrive := "Z:"
	if opts.letter != "" {
		synthDrive = opts.letter
	}
	synthSess := vdRunSessionContext{
		ContainerPath: path,
		ContainerID:   info.ContainerID,
		DriveLetter:   synthDrive,
		MountPath:     synthDrive + `\`,
	}

	priorNames := make(map[string]int)
	for _, step := range opts.chain.steps {
		synthArgs := make([]string, len(step.Args))
		isPlaceholderArg := make([]bool, len(step.Args))
		for i, a := range step.Args {
			s, isStepPH, _, _, perr := scanVdRunPlaceholders(a, step.Index, priorNames, synthSess)
			if perr != nil {
				return false, perr
			}
			synthArgs[i] = s
			isPlaceholderArg[i] = isStepPH
		}
		if err := preflightOneChainStep(step.Index, step.Args, synthArgs, isPlaceholderArg); err != nil {
			return false, err
		}
		if err := preflightVdRunStepGuards(step.Index, step.Args, synthArgs); err != nil {
			return false, err
		}
		if step.Name != "" {
			priorNames[strings.ToLower(step.Name)] = step.Index
		}
	}

	stepsRO := vdRunStepsAreReadOnly(opts.chain.steps, opts.letter)
	if !stepsRO && (opts.explicitRO || info.Profile == vdisk.ProfileSealed) {
		return false, vdUsagef("cannot run write step(s) inside %s when mounted read-only", path)
	}

	ro := false
	switch {
	case info.Profile == vdisk.ProfileSealed:
		ro = true
	case opts.explicitRO:
		ro = true
	case opts.explicitRW:
		ro = false
	default:
		ro = stepsRO && !vdNeverHeldData(info)
	}
	return ro, nil
}

func preflightVdRunStepGuards(stepIdx int, origArgs, synthArgs []string) error {
	stripped := stripStepCrossFlagsForAnalysis(synthArgs)
	if len(stripped) == 0 {
		return nil
	}
	origStripped := stripStepCrossFlagsForAnalysis(origArgs)

	// Refuse nested container lifecycle verbs inside an active scoped session.
	if vdClaims(stripped) {
		if v, ok := vdVerbOf(stripped[1]); ok {
			switch v.name {
			case "mount", "unmount", "stop", "run", "format", "chkdsk", "destroy":
				return exitClassf(10, "step %d: vd %s cannot run inside an active vd run session", stepIdx, v.name)
			}
		}
	}
	if len(stripped) >= 2 && (strings.EqualFold(stripped[0], "vd") || strings.EqualFold(stripped[0], "vdisk")) {
		if v, ok := vdVerbOf(stripped[1]); ok {
			switch v.name {
			case "mount", "unmount", "stop", "run", "format", "chkdsk", "destroy":
				return exitClassf(10, "step %d: vd %s cannot run inside an active vd run session", stepIdx, v.name)
			}
		}
	}

	// Guard against destructive operations targeting the bare mounted drive root.
	firstLow := strings.ToLower(stripped[0])
	switch firstLow {
	case "delete":
		targets, err := preflightDeleteTargets(stepIdx, stripped[1:])
		if err == nil {
			for _, t := range targets {
				if driveRootSpelling.MatchString(t) {
					return exitClassf(10, "step %d: cannot delete the mounted drive root %q; specify a path inside it", stepIdx, t)
				}
			}
		}
	case "move":
		sources, err := preflightMoveSources(stepIdx, stripped[1:])
		if err == nil {
			for _, s := range sources {
				if driveRootSpelling.MatchString(s) {
					return exitClassf(10, "step %d: cannot move the mounted drive root %q; specify a path inside it", stepIdx, s)
				}
			}
		}
	}
	if len(origStripped) >= 2 && (strings.EqualFold(origStripped[1], "wipe") || strings.EqualFold(origStripped[1], "w")) {
		if isBareMountRootToken(origStripped[0]) || (len(stripped) > 0 && driveRootSpelling.MatchString(stripped[0])) {
			return exitClassf(10, "step %d: cannot wipe the mounted drive root %q; specify a path inside it", stepIdx, origStripped[0])
		}
	}
	return nil
}

func vdRunFindMountHolders(mountRoot string) []waitHolder {
	root := strings.TrimSpace(mountRoot)
	if root == "" {
		return nil
	}
	seen := make(map[uint32]bool)
	var out []waitHolder
	addHolders := func(p string) {
		for _, h := range lockFindHoldersFn(p) {
			if h.PID == 0 || seen[h.PID] {
				continue
			}
			seen[h.PID] = true
			out = append(out, h)
		}
	}
	addHolders(root)
	entries, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	const maxScanEntries = 64
	scanned := 0
	for _, entry := range entries {
		if scanned >= maxScanEntries {
			break
		}
		scanned++
		if !entry.IsDir() {
			addHolders(filepath.Join(root, entry.Name()))
		}
	}
	return out
}

type vdRunUnmountOutcome struct {
	Unmounted bool
	CloseMode string
	Alive     bool
	Retries   int
	WaitedMs  int64
	Holders   []waitHolder
	PnpHolder string
	Err       error
}

func vdRunUnmountWithRetry(row vdMountRow, force, nosave, batch bool, retryBudget time.Duration) vdRunUnmountOutcome {
	mountRoot := row.MountPath
	if mountRoot == "" && row.Letter != "" {
		mountRoot = row.Letter + `\`
	}
	start := vdRunHooks.now()
	backoff := 250 * time.Millisecond
	const maxBackoff = 1 * time.Second
	retries := 0

	for {
		alive, how, res, err := vdRunHooks.unmount(row, force, nosave, batch)
		if err == nil {
			waitedMs := vdRunHooks.now().Sub(start).Milliseconds()
			if waitedMs < 0 {
				waitedMs = 0
			}
			return vdRunUnmountOutcome{
				Unmounted: true,
				CloseMode: how,
				Alive:     alive,
				Retries:   retries,
				WaitedMs:  waitedMs,
			}
		}

		if !errors.Is(err, vdisk.ErrBusy) || retryBudget <= 0 {
			waitedMs := vdRunHooks.now().Sub(start).Milliseconds()
			if waitedMs < 0 {
				waitedMs = 0
			}
			var holders []waitHolder
			if errors.Is(err, vdisk.ErrBusy) && mountRoot != "" {
				holders = vdRunHooks.findHolders(mountRoot)
			}
			return vdRunUnmountOutcome{
				Unmounted: false,
				Alive:     alive,
				Retries:   retries,
				WaitedMs:  waitedMs,
				Holders:   holders,
				PnpHolder: res.Holder,
				Err:       vdRunWrapUnmountError(row, err, holders, res.Holder, retries, waitedMs),
			}
		}

		elapsed := vdRunHooks.now().Sub(start)
		remaining := retryBudget - elapsed
		if remaining <= 0 {
			waitedMs := elapsed.Milliseconds()
			if waitedMs < 0 {
				waitedMs = 0
			}
			var holders []waitHolder
			if mountRoot != "" {
				holders = vdRunHooks.findHolders(mountRoot)
			}
			return vdRunUnmountOutcome{
				Unmounted: false,
				Alive:     alive,
				Retries:   retries,
				WaitedMs:  waitedMs,
				Holders:   holders,
				PnpHolder: res.Holder,
				Err:       vdRunWrapUnmountError(row, err, holders, res.Holder, retries, waitedMs),
			}
		}

		wait := backoff
		if wait > remaining {
			wait = remaining
		}
		vdRunHooks.sleep(wait)
		retries++
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func vdRunWrapUnmountError(row vdMountRow, err error, holders []waitHolder, pnpHolder string, retries int, waitedMs int64) error {
	if !errors.Is(err, vdisk.ErrBusy) {
		return err
	}
	var details []string
	if len(holders) > 0 {
		details = append(details, fmt.Sprintf("open handles held by %s", formatWaitHolders(holders)))
	}
	if pnpHolder != "" {
		details = append(details, fmt.Sprintf("device vetoed by %s", pnpHolder))
	}
	if retries > 0 {
		details = append(details, fmt.Sprintf("retried unmount %d time(s) over %s", retries, formatWaitDuration(time.Duration(waitedMs)*time.Millisecond)))
	}
	if len(details) == 0 {
		return err
	}
	return fmt.Errorf("%w (%s; mount left at %s - run: filedo %s unmount)", err, strings.Join(details, "; "), vdRowPlace(row), vdRowTarget(row))
}

func vdRunDryRun(args []string, batch bool) error {
	opts, err := parseVdRunArgs(args)
	defer vdForgetEnv(opts.cred)
	if err != nil {
		return err
	}
	if opts.chain.noUndo {
		if aerr := refuseAtomicWithPermanent("vd run"); aerr != nil {
			return aerr
		}
	}
	path := opts.container
	if abs, aerr := absPath(path); aerr == nil {
		path = abs
	}
	if !isFddPath(path) {
		return vdUsagef("vd run requires a .fdd container file: %s", path)
	}
	info, err := vdisk.Inspect(path)
	if err != nil {
		return err
	}
	if err := loadChainSteps(&opts.chain); err != nil {
		return err
	}
	ro, err := preflightVdRunSteps(&opts, info, path)
	if err != nil {
		return err
	}

	stepPreviews := make([]map[string]interface{}, 0, len(opts.chain.steps))
	for _, st := range opts.chain.steps {
		stepPreviews = append(stepPreviews, map[string]interface{}{
			"step":    st.Index,
			"name":    st.Name,
			"command": strings.Join(redactCredentialArgs(st.Args), " "),
			"gates":   st.GateExprs,
		})
	}
	runNumber("plannedSteps", len(opts.chain.steps))
	runSetData(map[string]interface{}{
		"dryRun":          true,
		"verb":            "vd run",
		"container":       path,
		"containerId":     info.ContainerID,
		"profile":         info.Profile.String(),
		"readOnly":        ro,
		"driveLetter":     opts.letter,
		"verifyRequested": opts.verify,
		"nosave":          opts.nosave,
		"inputMode":       opts.chain.inputMode,
		"totalSteps":      len(opts.chain.steps),
		"steps":           stepPreviews,
		"undoFeasible":    false,
		"undoStorage":     "none",
	})
	modeText := "read-write"
	if ro {
		modeText = "read-only"
	}
	fmt.Printf("Dry run: vd run on %s (%s, %s, %d step(s), verify=%v); nothing mounted or modified.\n",
		path, info.Profile, modeText, len(opts.chain.steps), opts.verify)
	return nil
}

func vdRun(args []string, hl *HistoryLogger, batch bool) error {
	opts, err := parseVdRunArgs(args)
	defer vdForgetEnv(opts.cred)
	if err != nil {
		return err
	}
	if opts.chain.noUndo {
		if aerr := refuseAtomicWithPermanent("vd run"); aerr != nil {
			return aerr
		}
	}

	var detailPath string
	if opts.chain.detailFile != "" {
		detailPath, err = validateBatchDetailPath(opts.chain.detailFile, opts.chain.overwrite)
		if err != nil {
			return err
		}
	}

	if batchDepth >= maxBatchDepth {
		return usagef("vd run nests more than %d deep; refusing", maxBatchDepth)
	}
	var fileKey string
	if opts.chain.fromFile != "" {
		absFile := opts.chain.fromFile
		if abs, aerr := filepath.Abs(absFile); aerr == nil {
			absFile = abs
		}
		fileKey = strings.ToLower(filepath.Clean(absFile))
		if batchOpen[fileKey] {
			return usagef("%s is already running (it includes itself); refusing to run it again", opts.chain.fromFile)
		}
		batchOpen[fileKey] = true
	}
	batchDepth++
	defer func() {
		if fileKey != "" {
			delete(batchOpen, fileKey)
		}
		batchDepth--
	}()

	path := opts.container
	if abs, aerr := absPath(path); aerr == nil {
		path = abs
	}
	if !isFddPath(path) {
		return vdUsagef("vd run requires a .fdd container file: %s", path)
	}
	info, err := vdisk.Inspect(path)
	if err != nil {
		return err
	}
	switch info.Profile {
	case vdisk.ProfilePlain, vdisk.ProfileFast, vdisk.ProfileRAM, vdisk.ProfileVault, vdisk.ProfileSealed:
	default:
		return fmt.Errorf("%w: mounting a %s container is not carried by this build", vdisk.ErrUnsupported, info.Profile)
	}

	if err := loadChainSteps(&opts.chain); err != nil {
		return err
	}
	ro, err := preflightVdRunSteps(&opts, info, path)
	if err != nil {
		return err
	}

	if err := vdMountHolderGuard(info, path); err != nil {
		return err
	}
	if batch && !vdRunHooks.isElevated() {
		return vdNeedsAdmin("mounting", "")
	}
	if opts.letter != "" && !vdRunHooks.letterFree(opts.letter) {
		return errTransport(fmt.Sprintf("the drive letter %s is in use", opts.letter))
	}
	if err := vdClearStaleMount(info.ContainerID, path, batch); err != nil {
		return err
	}
	if info.SaveInProgress && !ro {
		fmt.Printf("WARNING: a save of this ram container was interrupted. It began %s; the last complete save was %s.\n", vdTime(info.SaveStarted), vdTime(info.LastGoodSave))
		fmt.Println("The volume may hold a mixture of the two states. Copy the file first if its contents matter.")
		if !vdConfirm("Mount it anyway?", batch) {
			return vdUsagef("not mounted: an interrupted save needs an answer (mount it from a console, or mount it ro to look first)")
		}
	}

	var cred fdsec.Credential
	if info.Obfuscated {
		if opts.cred.given() {
			fmt.Println(vdCredentialNotUsed)
		}
	} else {
		c, cerr := vdResolveCredential(opts.cred, false)
		if cerr != nil {
			return cerr
		}
		cred = c
		defer clear(cred)
	}

	sessionStarted := vdRunHooks.now()
	vdAutoRepairRunOptOut = opts.noRepair
	mountRes, err := vdRunHooks.mount(path, info, opts.letter, ro, cred, opts.cred, batch)
	vdAutoRepairRunOptOut = false
	if err != nil {
		return err
	}

	row := mountRes.Row
	ro = ro || row.ReadOnly // a failed automatic check mounts read-only
	if row.MountPath == "" && row.Letter != "" {
		row.MountPath = row.Letter + `\`
	}
	sess := vdRunSessionContext{
		ContainerPath: path,
		ContainerID:   info.ContainerID,
		DriveLetter:   row.Letter,
		MountPath:     row.MountPath,
	}

	stopOnError := !opts.chain.continueOnError
	totalSteps := len(opts.chain.steps)
	executedCount := 0
	succeededCount := 0
	failedCount := 0
	stoppedCount := 0
	skippedCount := 0
	gateFailedCount := 0
	stoppedOnError := false
	stoppedOnGate := false
	failedStep := 0
	gateFailedStep := 0
	lastGateMsg := ""

	completed := make(map[int]chainStepRecord, totalSteps)
	byName := make(map[string]int, totalSteps)
	outputs := make(map[string]interface{})
	steps := make([]batchStepResult, 0, totalSteps)

	for i, spec := range opts.chain.steps {
		if runStopRequested() {
			var add int
			steps, add = appendSkippedChainSteps(opts.chain.steps[i:], steps, VerdictStopped, 16, "stopped", "")
			skippedCount += add
			break
		}
		if guardTimeBudgetExpired() {
			var add int
			steps, add = appendSkippedChainSteps(opts.chain.steps[i:], steps, VerdictNotProven, 2, "max-duration limit reached", "")
			skippedCount += add
			break
		}

		gatePassed := true
		gateMsg := ""
		for _, g := range spec.Gates {
			ok, detail := evalChainGate(g, spec.Index, completed, byName)
			if !ok {
				gatePassed = false
				gateMsg = fmt.Sprintf("gate %q not met: %s", g.Raw, detail)
				break
			}
		}
		if !gatePassed {
			gateFailedCount++
			skippedCount++
			lastGateMsg = gateMsg
			steps = append(steps, batchStepResult{
				Step:      spec.Index,
				Name:      spec.Name,
				Command:   strings.Join(redactCredentialArgs(spec.Args), " "),
				Verb:      canonicalBatchVerb(spec.Args),
				Status:    "skipped",
				Verdict:   string(VerdictNotProven),
				ExitCode:  0,
				Reason:    reasonGateNotMet,
				Message:   gateMsg,
				Gates:     spec.GateExprs,
				ElapsedMs: 0,
			})
			fmt.Printf("\n[%d] Skipped (%s): %s\n", spec.Index, reasonGateNotMet, gateMsg)
			if stopOnError {
				stoppedOnGate = true
				gateFailedStep = spec.Index
				if i+1 < len(opts.chain.steps) {
					var add int
					steps, add = appendSkippedChainSteps(opts.chain.steps[i+1:], steps, VerdictNotProven, 0, reasonGateNotMet, gateMsg)
					skippedCount += add
				}
				break
			}
			continue
		}

		resolvedArgs, hiddenPaths, bindErr := resolveVdRunStepArgs(spec, sess, completed, byName)
		if bindErr != nil {
			failedCount++
			executedCount++
			redactedCmd := strings.Join(redactCredentialArgs(spec.Args), " ")
			steps = append(steps, batchStepResult{
				Step:      spec.Index,
				Name:      spec.Name,
				Command:   redactedCmd,
				Verb:      canonicalBatchVerb(spec.Args),
				Status:    "refused",
				Verdict:   string(VerdictNotProven),
				ExitCode:  10,
				Reason:    reasonMissingBinding,
				Message:   bindErr.Error(),
				Gates:     spec.GateExprs,
				ElapsedMs: 0,
			})
			runFailure(bindErr)
			runItem("failed", redactedCmd, bindErr.Error())
			if stopOnError {
				stoppedOnError = true
				failedStep = spec.Index
				if i+1 < len(opts.chain.steps) {
					var add int
					steps, add = appendSkippedChainSteps(opts.chain.steps[i+1:], steps, VerdictNotProven, 0, "prior-step-failed", "")
					skippedCount += add
				}
				break
			}
			continue
		}

		executedCount++
		notef("\n[%d] Executing: %s\n", spec.Index, strings.Join(redactCredentialArgs(resolvedArgs), " "))
		stepRes, histSnap, stepErr := executeBatchStepWithHistory(spec.Index, resolvedArgs, hiddenPaths)
		stepRes.Name = spec.Name
		stepRes.Gates = spec.GateExprs
		steps = append(steps, stepRes)

		completed[spec.Index] = chainStepRecord{
			Step:          stepRes,
			HistArtifacts: histSnap.artifacts,
			Name:          spec.Name,
		}
		if spec.Name != "" {
			byName[strings.ToLower(spec.Name)] = spec.Index
		}

		if len(stepRes.Artifacts) > 0 || (stepRes.Undo != nil && stepRes.Undo.Available && stepRes.Undo.RunID > 0) {
			stepOut := make(map[string]interface{})
			for role, p := range stepRes.Artifacts {
				stepOut[role] = p
				histVal := histSnap.artifacts[role]
				runArtifactWithHistory(role, p, histVal)
			}
			if stepRes.Undo != nil && stepRes.Undo.Available && stepRes.Undo.RunID > 0 {
				stepOut["runId"] = stepRes.Undo.RunID
			}
			outKey := spec.Name
			if outKey == "" {
				outKey = fmt.Sprintf("step%d", spec.Index)
			}
			outputs[outKey] = stepOut
		}

		if stepErr != nil {
			if stepRes.Verdict == string(VerdictStopped) && stepRes.ExitCode != 0 {
				stoppedCount++
				fmt.Printf("Step %d stopped\n", spec.Index)
			} else {
				failedCount++
				failMsg := stepRes.Message
				if failMsg == "" {
					failMsg = eventSafeErrorMessage(stepErr)
				}
				runItem("failed", stepRes.Command, failMsg)
				fmt.Printf("Step %d failed%s\n", spec.Index, stepEndText(stepRes.ExitCode, stepRes.Reason))
			}
			if stopOnError {
				stoppedOnError = true
				failedStep = spec.Index
				if i+1 < len(opts.chain.steps) {
					skipVerdict, skipCode, skipReason := VerdictNotProven, 0, "prior-step-failed"
					if runStopRequested() {
						skipVerdict, skipCode, skipReason = VerdictStopped, 16, "stopped"
					}
					var add int
					steps, add = appendSkippedChainSteps(opts.chain.steps[i+1:], steps, skipVerdict, skipCode, skipReason, "")
					skippedCount += add
				}
				break
			}
		} else {
			succeededCount++
		}
	}

	stepsAllOK := failedCount == 0 && gateFailedCount == 0 && stoppedCount == 0 && !runStopRequested() && !guardTimeBudgetExpired()

	// Save / RAM rollback phase.
	saved := false
	saveSkipped := false
	saveSkipReason := ""
	cacheFlushed := false
	var dirtyBytesFlushed int64
	ramRollback := false
	wantNosave := false
	var saveErr error

	switch {
	case ro:
		saveSkipped = true
		saveSkipReason = "read-only"
	case info.Profile == vdisk.ProfileRAM:
		if opts.nosave {
			wantNosave = true
			ramRollback = true
			saveSkipped = true
			saveSkipReason = "nosave-requested"
		} else if !stepsAllOK {
			wantNosave = true
			ramRollback = true
			saveSkipped = true
			switch {
			case stoppedCount > 0 || runStopRequested() || guardTimeBudgetExpired():
				saveSkipReason = "stopped"
			case gateFailedCount > 0:
				saveSkipReason = reasonGateNotMet
			default:
				saveSkipReason = "inner-step-failed"
			}
		} else {
			saveRes, sErr := vdRunHooks.save(row, batch)
			if sErr != nil {
				saveErr = sErr
				wantNosave = true
				ramRollback = true
			} else {
				saved = saveRes.Saved
				cacheFlushed = saveRes.CacheFlushed
				dirtyBytesFlushed = saveRes.DirtyBytesFlushed
			}
		}
	default:
		if opts.nosave {
			saveSkipped = true
			saveSkipReason = "non-ram-profile"
		}
	}

	// Guaranteed unmount phase with bounded retry and holder diagnostics.
	retryBudget := opts.unmountRetry
	if !opts.hasRetryFlag {
		if lr := activeLockRetry(); lr.Explicit {
			retryBudget = lr.Budget
		}
	}
	unmountOut := vdRunHooksUnmount(row, opts.forceUnmount, wantNosave, batch, retryBudget)
	if info.Profile != vdisk.ProfileRAM && !ro {
		saved = unmountOut.Unmounted && unmountOut.CloseMode == "clean"
	}
	if unmountOut.Err != nil {
		if len(unmountOut.Holders) > 0 {
			mountPlace := row.MountPath
			if mountPlace == "" {
				mountPlace = row.Letter
			}
			runRecordLockConflict(mountPlace, unmountOut.Holders, unmountOut.Retries, unmountOut.WaitedMs)
		}
		runNext(outcomeNext{
			Retryable:        errors.Is(unmountOut.Err, vdisk.ErrBusy),
			SuggestedCommand: fmt.Sprintf("filedo %s unmount", vdRowTarget(row)),
			Hint:             "Close any open handles on the mounted drive and unmount the leftover virtual disk.",
		})
	}

	// Optional post-unmount container verification.
	verified := false
	verifySkipped := false
	verifySkipReason := ""
	var verifyRes vdRunVerifyResult
	var verifyErr error

	if opts.verify {
		switch {
		case !unmountOut.Unmounted:
			verifySkipped = true
			verifySkipReason = "not-unmounted"
		case !stepsAllOK:
			verifySkipped = true
			verifySkipReason = "inner-step-failed"
		case saveErr != nil:
			verifySkipped = true
			verifySkipReason = "save-failed"
		case wantNosave:
			verifySkipped = true
			verifySkipReason = "nosave-rollback"
		case unmountOut.CloseMode != "clean" && !ro:
			verifySkipped = true
			verifySkipReason = "unclean-unmount"
		default:
			verifyRes, verifyErr = vdRunHooks.verify(path, cred, opts.cred)
			verified = verifyRes.Verified && verifyErr == nil
		}
	}

	var undoRefs []chainUndoRef
	for _, s := range steps {
		if s.Undo != nil && s.Undo.Available && s.Undo.RunID > 0 {
			undoRefs = append(undoRefs, chainUndoRef{
				Step:    s.Step,
				Name:    s.Name,
				Command: s.Command,
				RunID:   s.Undo.RunID,
				Storage: s.Undo.Storage,
			})
		}
	}

	inlineCount := len(steps)
	truncated := false
	moreSteps := 0
	if inlineCount > maxInlineBatchSteps {
		moreSteps = inlineCount - maxInlineBatchSteps
		inlineCount = maxInlineBatchSteps
		truncated = true
	}
	inlineSteps := make([]batchStepResult, inlineCount)
	for i := 0; i < inlineCount; i++ {
		inlineSteps[i] = compactBatchStep(steps[i])
	}

	elapsedMs := vdRunHooks.now().Sub(sessionStarted).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}

	numbers := map[string]interface{}{
		"totalSteps":     totalSteps,
		"succeededSteps": succeededCount,
		"failedSteps":    failedCount,
		"skippedSteps":   skippedCount,
		"elapsedMs":      elapsedMs,
	}
	runArtifact("container", path)
	runNumber("totalSteps", totalSteps)
	runNumber("succeededSteps", succeededCount)
	runNumber("failedSteps", failedCount)
	runNumber("skippedSteps", skippedCount)
	if stoppedCount > 0 {
		numbers["stoppedSteps"] = stoppedCount
		runNumber("stoppedSteps", stoppedCount)
	}
	if unmountOut.Retries > 0 {
		runNumber("unmountRetries", unmountOut.Retries)
	}
	if dirtyBytesFlushed > 0 {
		runNumber("dirtyBytesFlushed", dirtyBytesFlushed)
	}

	data := map[string]interface{}{
		"container":       path,
		"containerId":     info.ContainerID,
		"profile":         info.Profile.String(),
		"protection":      info.Protection(),
		"encrypted":       !info.Obfuscated,
		"driveLetter":     row.Letter,
		"mountPath":       row.MountPath,
		"readOnly":        ro,
		"formatted":       mountRes.Formatted,
		"inputMode":       opts.chain.inputMode,
		"stopOnError":     stopOnError,
		"steps":           inlineSteps,
		"totalSteps":      len(steps),
		"truncated":       truncated,
		"saved":           saved,
		"unmounted":       unmountOut.Unmounted,
		"verified":        verified,
		"verifyRequested": opts.verify,
		"elapsedMs":       elapsedMs,
	}
	if len(outputs) > 0 {
		data["outputs"] = outputs
	}
	if len(undoRefs) > 0 {
		data["undoRuns"] = undoRefs
	}
	if stoppedOnError {
		data["stoppedOnError"] = true
		data["failedStep"] = failedStep
	}
	if stoppedOnGate {
		data["stoppedOnGate"] = true
		data["gateFailedStep"] = gateFailedStep
	}
	if moreSteps > 0 {
		data["moreSteps"] = moreSteps
	}
	if saveSkipped {
		data["saveSkipped"] = true
		data["saveSkipReason"] = saveSkipReason
	}
	if cacheFlushed {
		data["cacheFlushed"] = true
	}
	if dirtyBytesFlushed > 0 {
		data["dirtyBytesFlushed"] = dirtyBytesFlushed
	}
	if ramRollback {
		data["ramRollback"] = true
	}
	if saveErr != nil {
		data["saveError"] = redactCredentialText(saveErr.Error())
	}
	if unmountOut.CloseMode != "" {
		data["unmountCloseMode"] = unmountOut.CloseMode
	}
	if unmountOut.Retries > 0 {
		data["unmountRetries"] = unmountOut.Retries
		data["unmountWaitedMs"] = unmountOut.WaitedMs
	}
	if len(unmountOut.Holders) > 0 {
		data["unmountHolders"] = unmountOut.Holders
	}
	if unmountOut.PnpHolder != "" {
		data["unmountDeviceHolder"] = unmountOut.PnpHolder
	}
	if unmountOut.Err != nil {
		data["unmountError"] = redactCredentialText(unmountOut.Err.Error())
	}
	if verifySkipped {
		data["verifySkipped"] = true
		data["verifySkipReason"] = verifySkipReason
	}
	if opts.verify && !verifySkipped {
		data["verifyResult"] = verifyRes
	}

	runSetData(data)
	runBatchSteps(steps)

	if detailPath != "" {
		doc := batchDetailDocument{
			SchemaVersion: SchemaVersion,
			Command:       "vd run",
			BatchFile:     redactCredentialText(path),
			Numbers:       numbers,
			TotalSteps:    len(steps),
			Steps:         steps,
		}
		if derr := writeBatchDetailFile(detailPath, opts.chain.overwrite, doc); derr != nil {
			return derr
		}
		runDetailFile(detailPath)
	}

	fmt.Printf("\nVirtual disk session complete on %s (%s): %d/%d steps succeeded; saved=%v, unmounted=%v, verified=%v.\n",
		path, row.Letter, succeededCount, totalSteps, saved, unmountOut.Unmounted, verified)

	if hl != nil {
		hl.SetResult("totalSteps", totalSteps)
		hl.SetResult("succeededSteps", succeededCount)
		hl.SetResult("failedSteps", failedCount)
		if skippedCount > 0 {
			hl.SetResult("skippedSteps", skippedCount)
		}
	}

	// Error return priority: never mask an unmount leak or container verification damage.
	if unmountOut.Err != nil {
		return unmountOut.Err
	}
	if saveErr != nil {
		return saveErr
	}
	if verifyErr != nil {
		return verifyErr
	}
	if guardTimeBudgetExpired() && !runStopRequested() {
		return guardBudgetErr(fmt.Sprintf("ran %d of %d step(s) (%d succeeded, %d skipped)", executedCount, totalSteps, succeededCount, skippedCount))
	}
	if gateFailedCount > 0 && failedCount == 0 && stoppedCount == 0 && !runStopRequested() {
		return &jsonRefusalError{
			code:   10,
			reason: reasonGateNotMet,
			err:    fmt.Errorf("vd run stopped at step %d: %s", gateFailedStep, lastGateMsg),
		}
	}
	if failedCount > 0 || stoppedCount > 0 || runStopRequested() {
		return &vdRunStepError{err: fmt.Errorf("vd run failed: %d out of %d step(s) failed", failedCount, totalSteps)}
	}
	vdLogf("vd run %s (%s, ro=%v): %d/%d steps, saved=%v, unmounted=%v, verified=%v",
		path, row.Letter, ro, succeededCount, totalSteps, saved, unmountOut.Unmounted, verified)
	return nil
}

// vdRunHooksUnmount wraps vdRunUnmountWithRetry so tests or call sites use the
// shared retry and Restart Manager holder diagnostics.
var vdRunHooksUnmount = vdRunUnmountWithRetry

// redactVdRunArgs screens `vd run` / `<file.fdd> run` command lines in place,
// preserving non-secret options and container paths while masking outer `p:`
// passwords and delegating inner steps to `redactChainStepString` /
// `redactCredentialArgs`.
func redactVdRunArgs(out []string, verbAt, target int) {
	start := verbAt + 1
	if target > verbAt && target < len(out) {
		if fdsecCredentialToken(out[target]) {
			out[target] = "p:***"
			start = target
		} else {
			start = target + 1
		}
	}

	endOpts := false
	inPosSteps := false
	for i := start; i < len(out); i++ {
		t := out[i]
		if !endOpts && t == "--" {
			endOpts = true
			inPosSteps = true
			continue
		}
		if !endOpts && !inPosSteps {
			key, val, hasEq := splitFlagToken(t)
			lt := strings.ToLower(t)
			switch {
			case key == "--step" || key == "-step":
				if hasEq {
					out[i] = t[:len(key)+1] + redactChainStepString(val)
				} else if i+1 < len(out) {
					out[i+1] = redactChainStepString(out[i+1])
					i++
				}
				continue
			case vdRunValueFlagTakesNext(key) || vdRunValueFlagTakesNext(lt):
				if !hasEq && i+1 < len(out) {
					if fdsecCredentialToken(out[i+1]) {
						out[i+1] = "p:***"
					}
					i++
				}
				continue
			case strings.HasPrefix(t, "p:"):
				out[i] = "p:***"
				continue
			case strings.HasPrefix(t, "pf:"), strings.HasPrefix(t, "pe:"), strings.HasPrefix(t, "k:"):
				continue
			case vdRunOptionWords[lt] || vdRunOptionWords[key]:
				continue
			case isDryRunRedactionSafeFlag(lt) || isLockRetryRedactionSafeFlag(lt) || isAtomicRedactionSafeFlag(lt) || isResumeRedactionSafeFlag(lt) || isReceiptRedactionSafeFlag(lt):
				if isPlanOutFlag(lt) || isLockRetryValueFlag(lt) || isReceiptValueFlag(lt) {
					if i+1 < len(out) {
						if fdsecCredentialToken(out[i+1]) {
							out[i+1] = "p:***"
						}
						i++
					}
				}
				continue
			case strings.HasPrefix(t, "-"):
				continue
			}
			inPosSteps = true
		}

		// Positional step payload reached.
		if i < len(out)-1 && !vdRunPositionalLooksLikeMultiStep(out[i:]) {
			redacted := redactCredentialArgs(out[i:])
			copy(out[i:], redacted)
			return
		}
		out[i] = redactChainStepString(t)
	}
}

func vdRunRememberCredentials(args []string) []string {
	verbAt, _ := vdLocate(args)
	if verbAt < 0 || verbAt >= len(args) || !strings.EqualFold(args[verbAt], "run") {
		return nil
	}
	var flat []string
	for i := verbAt + 1; i < len(args); i++ {
		a := args[i]
		key, val, hasEq := splitFlagToken(a)
		if (key == "--step" || key == "-step") && hasEq {
			flat = append(flat, splitBatchLine(val)...)
		} else if (key == "--step" || key == "-step") && i+1 < len(args) {
			flat = append(flat, splitBatchLine(args[i+1])...)
			i++
		} else if !strings.HasPrefix(a, "-") && a != "" {
			flat = append(flat, splitBatchLine(a)...)
		}
	}
	return flat
}
