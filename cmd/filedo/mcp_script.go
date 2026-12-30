//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/windows/registry"

	"filedo/cmdmask"
	"filedo/fsx"
	"filedo/sandbox"
	"filedo/supervise"
)

// The MCP function `run_script` (FILEDO-1905): an agent without a shell starts one of the project scripts the owner
// approved. A caller names an action and never a path or a program.
//
// The list and its switch are under HKLM, which only an elevated process may write; nothing in FileDO writes them
// (scripts/mcp-scripts.ps1 does, for the owner). The function is in the function list only while the switch is on,
// and every call reads the list again. PowerShell gets the arguments as an array after `-File`: no command line is
// parsed. Such a run is always in the history, also with `filedo mcp nohist`.
//
// The list stops mistakes and unplanned starts. It does not pin what a script does: whoever may edit the script
// decides that.

const (
	mcpScriptToolName = "run_script"
	mcpScriptCommand  = "run-script"

	mcpScriptDefaultTimeout = 2 * time.Minute
	mcpScriptMaxTimeout     = time.Hour
	mcpScriptMaxArgs        = 64
	mcpScriptMaxArgChars    = 4096
	mcpScriptMaxOutput      = 64 << 10

	// mcpScriptBadChars are the characters with a meaning to a shell. None is needed as such: a script that hands an
	// argument on to another shell must not turn it into a command.
	mcpScriptBadChars = "&|<>;`$\"(){}"

	reasonNotListed  = "not-listed"
	reasonOutsideDir = "outside-project"
)

// mcpScriptKeyPath is the key of the list; the hive is a variable so a test can use a scratch key.
var (
	mcpScriptHive    = registry.LOCAL_MACHINE
	mcpScriptKeyPath = `Software\FileDO\McpScripts`
)

// mcpScriptAction is one approved entry: a subkey named as the action.
type mcpScriptAction struct {
	name      string
	project   string   // Project: the folder the script runs in
	script    string   // Script: a .ps1 below it
	args      []string // Args: words before those of the caller
	takesArgs bool     // AllowArgs: whether the caller may add any
	timeout   time.Duration

	// The owner's sandbox of the script; sandboxErr is a sandbox that cannot be used, which refuses the call.
	sandbox    sandbox.Config
	sandboxErr error
}

// mcpScriptList reads the switch and the approved actions. A missing key is a switch that is off. An incomplete entry
// is not an approval and is left out.
func mcpScriptList() (on bool, actions map[string]mcpScriptAction) {
	k, err := registry.OpenKey(mcpScriptHive, mcpScriptKeyPath, registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS|registry.WOW64_64KEY)
	if err != nil {
		return false, nil
	}
	defer k.Close()
	if v, _, err := k.GetIntegerValue("Enabled"); err != nil || v != 1 {
		return false, nil
	}
	actions = map[string]mcpScriptAction{}
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return true, actions
	}
	for _, name := range names {
		if a, ok := mcpScriptEntry(k, name); ok {
			actions[name] = a
		}
	}
	return true, actions
}

func mcpScriptEntry(list registry.Key, name string) (mcpScriptAction, bool) {
	a := mcpScriptAction{name: name, timeout: mcpScriptDefaultTimeout}
	k, err := registry.OpenKey(list, name, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return a, false
	}
	defer k.Close()
	var err1, err2 error
	a.project, _, err1 = k.GetStringValue("Project")
	a.script, _, err2 = k.GetStringValue("Script")
	if err1 != nil || err2 != nil || a.project == "" || a.script == "" {
		return a, false
	}
	// Fixed words that cannot be read would widen the approval, so the entry does not count.
	if a.args, _, err = k.GetStringsValue("Args"); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return a, false
	}
	if v, _, err := k.GetIntegerValue("AllowArgs"); err == nil {
		a.takesArgs = v == 1
	}
	if v, _, err := k.GetIntegerValue("TimeoutSeconds"); err == nil && v > 0 {
		a.timeout = time.Duration(min(v, uint64(mcpScriptMaxTimeout/time.Second))) * time.Second
	}
	a.sandbox, a.sandboxErr = mcpScriptSandbox(k)
	return a, true
}

// mcpScriptTool describes the function. names, when known, are the values a client is shown.
func mcpScriptTool(names []string) mcpTool {
	action := map[string]interface{}{"type": "string", "description": "Approved action."}
	if len(names) > 0 {
		action["enum"] = names
	}
	return mcpTool{
		mcpFunc: mcpFunc{
			name:  mcpScriptToolName,
			title: "Run script",
			description: "Start a project script the owner approved, for when no shell works. data.exitCode is the script's own code; " +
				"with background, read it by background_run.",
		},
		inputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"action": action,
				"args": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"},
					"description": "Script arguments, one word each."},
				"background": map[string]interface{}{"type": "boolean", "description": mcpBackgroundParamText},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
	}
}

// mcpListedTools is what tools/list answers: run_script joins the constant functions only while its switch is on.
func mcpListedTools(tools []mcpTool) []mcpTool {
	on, actions := mcpScriptList()
	if !on || len(actions) == 0 {
		return tools
	}
	return append(slices.Clone(tools), mcpScriptTool(slices.Sorted(maps.Keys(actions))))
}

// mcpCallableTools is what tools/call knows: run_script always, so a call while the switch is off is told so.
func mcpCallableTools(tools []mcpTool) []mcpTool {
	return append(slices.Clone(tools), mcpScriptTool(nil))
}

func mcpScriptRefusal(code int, reason, format string, a ...interface{}) error {
	return &jsonRefusalError{code: code, reason: reason, err: fmt.Errorf(format, a...)}
}

// mcpScriptPlan finds the approved action and makes the run of it. Every refusal is made here, before a process exists.
func mcpScriptPlan(action string, args []string) (supervise.Config, error) {
	var none supervise.Config
	on, actions := mcpScriptList()
	if !on {
		return none, mcpScriptRefusal(12, reasonSwitchOff,
			`run_script is refused: its switch is off (HKEY_LOCAL_MACHINE\%s, value Enabled); only the owner turns it on, with administrator rights`, mcpScriptKeyPath)
	}
	a, ok := actions[action]
	if !ok {
		return none, mcpScriptRefusal(12, reasonNotListed, "%q is not an action the owner approved; approved: %s",
			action, strings.Join(slices.Sorted(maps.Keys(actions)), ", "))
	}
	if a.sandboxErr != nil {
		return none, mcpScriptRefusal(12, reasonSandboxUnavailable,
			"could not run in this sandbox: the sandbox values of %s cannot be used: %w", action, a.sandboxErr)
	}
	if a.sandbox.Tier == sandbox.TierVM {
		if err := sandbox.CheckVMAvailable(); err != nil {
			return none, mcpScriptRefusal(12, reasonSandboxUnavailable,
				"could not run in this sandbox: %w", err)
		}
	}
	if len(args) > 0 && !a.takesArgs {
		return none, mcpScriptRefusal(10, reasonBadArgument, "%s takes no arguments", action)
	}
	if len(args) > mcpScriptMaxArgs {
		return none, mcpScriptRefusal(10, reasonBadArgument, "%d arguments; at most %d are taken", len(args), mcpScriptMaxArgs)
	}
	for i, arg := range args {
		if err := mcpScriptCheckArg(arg); err != nil {
			return none, mcpScriptRefusal(10, reasonBadArgument, "argument %d: %w", i+1, err)
		}
	}

	if !filepath.IsAbs(a.project) || !filepath.IsLocal(a.script) || !strings.EqualFold(filepath.Ext(a.script), ".ps1") {
		return none, mcpScriptRefusal(12, reasonOutsideDir, "the entry of %s must name a full project folder and a .ps1 file below it", action)
	}
	script := filepath.Join(a.project, a.script)
	info, err := os.Stat(script)
	if err != nil || !info.Mode().IsRegular() {
		return none, exitClassf(11, "the script of %s is not there: %s", action, script)
	}
	// The spelling is below the project; a link on the way may still lead out of it.
	if inside, err := fsx.Within(script, a.project); err != nil || !inside {
		return none, mcpScriptRefusal(12, reasonOutsideDir, "the script of %s leads out of its project folder: %s", action, script)
	}
	var cfg supervise.Config
	if a.sandbox.Tier == sandbox.TierVM {
		// StageVMRun wraps .ps1 with guest inbox powershell.exe instead of copying host pwsh.exe without its DLLs.
		cfg = supervise.Config{
			Program:  script,
			Args:     slices.Concat(a.args, args),
			Dir:      a.project,
			Timeout:  a.timeout,
			Sandbox:  mcpScriptSandboxFor(a.sandbox, script),
			NoWindow: true,
		}
	} else {
		shell, err := exec.LookPath("pwsh.exe")
		if err != nil {
			return none, exitClassf(11, "PowerShell 7 (pwsh.exe) was not found: %v", err)
		}
		cfg = supervise.Config{
			Program:  shell,
			Args:     slices.Concat([]string{"-NoProfile", "-NonInteractive", "-File", script}, a.args, args),
			Dir:      a.project,
			Timeout:  a.timeout,
			Sandbox:  mcpScriptSandboxFor(a.sandbox, script),
			NoWindow: true,
		}
	}
	if a.sandbox.Tier.Active() {
		cfg.SandboxHint = supervise.SandboxHintMCPScript
	}
	return cfg, nil
}

func mcpScriptCheckArg(arg string) error {
	if !utf8.ValidString(arg) || utf8.RuneCountInString(arg) > mcpScriptMaxArgChars {
		return fmt.Errorf("not a text of at most %d characters", mcpScriptMaxArgChars)
	}
	if i := strings.IndexAny(arg, mcpScriptBadChars); i >= 0 {
		return fmt.Errorf("the character %q has a meaning to a shell and is not taken", arg[i:i+1])
	}
	if strings.ContainsFunc(arg, unicode.IsControl) {
		return errors.New("line breaks and control characters are not taken")
	}
	return nil
}

func (s *mcpServer) callRunScript(c *mcpCall, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	started := time.Now()
	bg, arguments, err := extractMCPBackground(arguments)
	if err != nil {
		return nil, err
	}
	var action string
	if err := json.Unmarshal(arguments["action"], &action); err != nil || action == "" {
		return nil, fmt.Errorf("%w: action must be a name", errMcpUnknownArgument)
	}
	var args []string
	if raw, ok := arguments["args"]; ok {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, fmt.Errorf("%w: args must be a list of strings", errMcpUnknownArgument)
		}
	}
	cfg, err := mcpScriptPlan(action, args)
	if err != nil {
		return mcpBgRefusalResult(mcpScriptCommand, "", err), nil
	}

	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
	}
	defer func() { <-s.slots }()
	ctx, done := s.remoteContext(c)
	defer done()
	if ctx.Err() != nil {
		return nil, nil
	}

	if bg {
		rec, err := supervise.StartDetachedMCP(
			supervise.MCPMeta{Tool: mcpScriptToolName, Command: mcpScriptLine(action, args)},
			func(int, string) (supervise.Config, []string, error) {
				cfg.StopGrace = time.Millisecond // a script does not watch the stop file
				return cfg, nil, nil
			})
		results := map[string]interface{}{"background": true, "run": rec.ID}
		if cfg.Sandbox.Tier.Active() {
			results["sandboxTier"] = string(cfg.Sandbox.Tier)
		}
		if err != nil {
			if sandboxTierUnavailable(supervise.StatusDidNotStart, err) {
				mcpScriptHistory(action, args, results, 12, err.Error(), started)
				return mcpBgRefusalResult(mcpScriptCommand, "", sandboxUnavailableError(err)), nil
			}
			mcpScriptHistory(action, args, results, 11, err.Error(), started)
			return mcpFailedCall(fmt.Sprintf("cannot start background run: %v", err)), nil
		}
		mcpScriptHistory(action, args, results, 0, fmt.Sprintf("started as background run %d", rec.ID), started)
		return mcpBgStatusResult(rec, false, false, false), nil
	}

	if cfg.LogPath, err = foregroundLog(); err != nil {
		return mcpFailedCall(fmt.Sprintf("cannot make a log: %v", err)), nil
	}
	cfg.ErrLogPath = strings.TrimSuffix(cfg.LogPath, ".log") + ".err.log"
	res, runErr := supervise.Run(ctx, cfg)
	ans := mcpScriptAnswer(res, runErr, started)
	results := map[string]interface{}{"exitCode": res.ExitCode, "status": string(res.Status)}
	addSandboxData(results, res)
	mcpScriptHistory(action, args, results, ans.ExitCode, ans.Message, started)
	if c.isCancelled() {
		return nil, nil
	}
	return mcpAnswerResult(ans), nil
}

// mcpScriptAnswer is the answer of a run that ended. The exit code of the envelope is FileDO's: 0 when the script gave
// 0, 1 when it gave another code, 2 when it did not end by itself, 11 when it never ran. The script's is in data.
func mcpScriptAnswer(res supervise.Result, runErr error, started time.Time) machineAnswer {
	ans := machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       mcpScriptCommand,
		Status:        "not-proven",
		Verdict:       string(VerdictNotProven),
		ExitCode:      2,
		Reason:        "run-" + string(res.Status),
		ElapsedMs:     res.DurationMs,
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
	}
	switch res.Status {
	case supervise.StatusPassed:
		ans.Status, ans.Verdict, ans.ExitCode, ans.Reason = "done", string(VerdictDone), 0, ""
	case supervise.StatusFailed:
		ans.Status, ans.Verdict, ans.ExitCode = "defect", string(VerdictFailed), 1
		ans.Message = fmt.Sprintf("the script ended with exit code %d", res.ExitCode)
	case supervise.StatusTimedOut:
		ans.Reason, ans.Message = reasonTimeout, "the script was stopped at the time limit of its entry"
	case supervise.StatusDidNotStart:
		ans.ExitCode, ans.Message = 11, "the script did not start"
	default:
		ans.Message = "the script was stopped"
	}
	if sandboxTierUnavailable(res.Status, runErr) {
		ans.Status, ans.ExitCode, ans.Reason = "refused", 12, reasonSandboxUnavailable
		ans.Message = "could not run in this sandbox"
	}
	if runErr != nil {
		ans.Message = strings.TrimPrefix(ans.Message+"; "+runErr.Error(), "; ")
	}
	out, cutOut := mcpScriptOutput(res.LogPath)
	errOut, cutErr := mcpScriptOutput(res.ErrLogPath)
	ans.Data = map[string]interface{}{"output": out, "logPath": res.LogPath}
	addSandboxData(ans.Data, res)
	if res.Status == supervise.StatusPassed || res.Status == supervise.StatusFailed {
		ans.Data["exitCode"] = res.ExitCode // a stopped script has no code of its own
	}
	if errOut != "" {
		ans.Data["errorOutput"] = errOut
	}
	if cutOut || cutErr || res.LogTruncated {
		ans.Data["outputTruncated"] = true
	}
	return ans
}

// mcpScriptOutput reads the last part of a log. PowerShell writes to a pipe in the console code page unless the script
// says otherwise.
func mcpScriptOutput(path string) (text string, cut bool) {
	if path == "" {
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > mcpScriptMaxOutput {
		if _, err := f.Seek(-mcpScriptMaxOutput, io.SeekEnd); err == nil {
			cut = true
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, mcpScriptMaxOutput))
	if err != nil {
		return "", cut
	}
	if cut {
		for len(data) > 0 && !utf8.RuneStart(data[0]) {
			data = data[1:]
		}
	}
	if utf8.Valid(data) {
		text = string(data)
	} else {
		text = vdOEMToString(data)
	}
	return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")), cut
}

// mcpScriptLine is the call as the history and the run store show it.
func mcpScriptLine(action string, args []string) string {
	return cmdmask.Mask(strings.Join(slices.Concat([]string{mcpScriptToolName, action}, args), " "))
}

// mcpScriptHistory writes the entry of one start.
func mcpScriptHistory(action string, args []string, results map[string]interface{}, code int, summary string, started time.Time) {
	verdict := VerdictDone
	switch code {
	case 0:
	case 1:
		verdict = VerdictFailed
	default:
		verdict = VerdictNotProven
	}
	err := recordRemoteWriteHistory(remoteWriteHistoryRecord{
		Command:     mcpScriptCommand,
		Target:      action,
		Operation:   mcpScriptToolName,
		FullCommand: "mcp " + mcpScriptLine(action, args),
		Results:     results,
		Summary:     summary,
		ExitCode:    code,
		Verdict:     string(verdict),
		ErrorMsg:    summary,
		ElapsedMs:   time.Since(started).Milliseconds(),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "filedo mcp: the history of a script run was not written: %v\n", err)
	}
}
