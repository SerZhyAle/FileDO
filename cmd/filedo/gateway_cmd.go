//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"filedo/gateway"
	"filedo/statedir"
)

// The verbs of the resident MCP gateway (FILEDO-1995, FILEDO-2002):
//
//	filedo gateway status [--json] [nohist]
//	filedo gateway stop [--force] [--json] [nohist]
//	filedo gateway enable [--json] [nohist]
//	filedo gateway disable [--json] [nohist]
//
// None starts an engine. status and stop reach the engine of the caller's own
// elevation level and state folder. enable and disable flip only gateway.enabled
// in cli-settings.json atomically.

const (
	gatewayUsage            = "filedo gateway status|stop|enable|disable [--force] [--json] [nohist]"
	gatewayStopWait         = 20 * time.Second
	gatewaySettingsLockWait = 5 * time.Second
	gatewayReconnectNote    = "MCP servers already open pick up the change after a reconnect."
)

var gatewayControlPipe = gateway.DefaultPipePath // test seam

func parseGatewayArgs(args []string) (op string, force bool, err error) {
	for _, tok := range args {
		switch low := strings.ToLower(tok); {
		case isNoHistToken(tok):
		case low == "--force":
			force = true
		case strings.HasPrefix(tok, "-") || op != "":
			return op, force, exitClassf(10, "gateway: unexpected argument %q: %s", tok, gatewayUsage)
		case low == "status" || low == "stop" || low == "enable" || low == "disable":
			op = low
		default:
			return op, force, exitClassf(10, "unknown gateway subcommand %q; expected status, stop, enable, or disable: %s", tok, gatewayUsage)
		}
	}
	switch {
	case op == "":
		return op, force, exitClassf(10, "gateway takes status, stop, enable, or disable: %s", gatewayUsage)
	case force && op != "stop":
		return op, force, exitClassf(10, "gateway %s: --force belongs to gateway stop", op)
	}
	return op, force, nil
}

func handleGatewayCommand(args []string, hl *HistoryLogger) error {
	op, force, err := parseGatewayArgs(args)
	command := gatewayWord
	if op != "" {
		command += " " + op
	}
	safeArgs := append([]string{gatewayWord}, args...)
	setRunRawArgs(safeArgs)
	hl.SetCommand(gatewayWord, "", command)
	beginRun(runActs, command, "", safeArgs)

	if isDryRun() {
		return refuseDryRunOnReadOnly(command, "gateway commands do not support --dry-run")
	}
	if perr := refusePlanOutUnsupported(command); perr != nil {
		return perr
	}
	if !pendingRunModes.IsDefault() {
		if rerr := validateRunModes(command, pendingRunModes); rerr != nil {
			return rerr
		}
	}
	if err != nil {
		return err
	}
	switch op {
	case "stop":
		return runGatewayStop(force)
	case "enable":
		return runGatewaySetEnabled(true)
	case "disable":
		return runGatewaySetEnabled(false)
	default:
		return runGatewayStatus()
	}
}

// gatewayControlLink connects to a running engine; nil with no error: none runs.
func gatewayControlLink() (*gatewayRelay, *relayLink, error) {
	pipe, err := gatewayControlPipe()
	if err != nil {
		return nil, nil, err
	}
	r := &gatewayRelay{s: &mcpServer{}, pipePath: pipe, version: version, mode: gatewayModeControl, anyVersion: true}
	link, err := r.dial()
	if errors.Is(err, gateway.ErrNotRunning) {
		return r, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("gateway: the engine cannot be reached: %w", err)
	}
	return r, link, nil
}

// gatewayAsk sends one control frame and reads its answer.
func gatewayAsk(link *relayLink, f gateway.Frame) (gateway.Frame, error) {
	f.ID = "control"
	if err := link.write(f); err != nil {
		return gateway.Frame{}, err
	}
	_ = link.conn.SetReadDeadline(time.Now().Add(relayStartTimeout))
	reader := gateway.NewFrameReader(link.conn, gateway.DefaultMaxFrameBytes)
	for {
		reply, err := reader.ReadFrame()
		if err != nil || reply.ID == f.ID {
			return reply, err
		}
	}
}

// gatewaySettings adds what the settings file says, running or not.
func gatewaySettings(data map[string]interface{}) (enabled bool) {
	cfg, err := gateway.LoadConfig()
	if err != nil {
		data["configError"] = err.Error()
	}
	data["enabled"] = cfg.Enabled
	data["budgetMB"] = cfg.MemoryBudgetMB
	return cfg.Enabled
}

func gatewaySwitch(enabled bool) string {
	if enabled {
		return "switched on"
	}
	return "switched off"
}

func runGatewayStatus() error {
	r, link, err := gatewayControlLink()
	if err != nil {
		return exitClassf(2, "%v", err)
	}
	data := map[string]interface{}{"running": false, "elevated": gateway.CurrentElevated()}
	enabled := gatewaySettings(data)
	if link == nil {
		runSetData(data)
		line := fmt.Sprintf("Gateway: not running (%s)", gatewaySwitch(enabled))
		runSummary(line)
		fmt.Println(line)
		return nil
	}
	defer r.close1(link)
	reply, err := gatewayAsk(link, gateway.Frame{Type: gateway.TypeStatus})
	if err != nil || reply.Status == nil {
		return exitClassf(2, "gateway status: the engine did not answer: %v", err)
	}
	st := reply.Status
	raw, err := json.Marshal(st)
	if err != nil {
		return exitClassf(2, "gateway status: %v", err)
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return exitClassf(2, "gateway status: %v", err)
	}
	// The counts are reported also when they are zero.
	data["running"] = true
	data["connectedAgents"] = st.ConnectedAgents
	data["activeOperations"] = st.ActiveOperations
	data["idleSpares"] = st.IdleSpares
	data["activeSessions"] = st.ActiveSessions
	data["unifiedSessionHost"] = st.UnifiedSessionHost
	runNumber("connectedAgents", st.ConnectedAgents)
	runNumber("activeOperations", st.ActiveOperations)
	runNumber("activeSessions", st.ActiveSessions)
	runSetData(data)
	line := fmt.Sprintf("Gateway: running (%s), process %d, version %s, up %s",
		gatewaySwitch(enabled), st.PID, st.Version, (time.Duration(st.UptimeMs) * time.Millisecond).Round(time.Second))
	runSummary(line)
	fmt.Println(line)
	fmt.Printf("Agents: %d, calls running: %d, standby workers: %d, managed sessions: %d (session host here: %t)\n",
		st.ConnectedAgents, st.ActiveOperations, st.IdleSpares, st.ActiveSessions, st.UnifiedSessionHost)
	if m := st.Memory; m != nil {
		runNumber("privateMB", m.PrivateMB)
		fmt.Printf("Memory: %d MB private, %d MB working set, budget %d MB, pressure %s, trims %d\n",
			m.PrivateMB, m.WorkingSetMB, m.BudgetMB, m.PressureLevel, m.TrimCount)
	}
	var caches gatewayStatusCaches
	if json.Unmarshal(st.Caches, &caches) == nil {
		fmt.Printf("Workers: %d of %d standing by, %d warm starts, %d cold starts\n",
			caches.Workers.Idle, caches.Workers.Max, caches.Workers.Warm, caches.Workers.Cold)
		if p := caches.SSHPool; p != nil {
			fmt.Printf("SSH connections: %d computer(s), %d call(s), %d reused\n", p.KnownHosts, p.TotalCalls, p.Reuses)
		}
	}
	return nil
}

func runGatewayStop(force bool) error {
	r, link, err := gatewayControlLink()
	if err != nil {
		return exitClassf(2, "%v", err)
	}
	if link == nil {
		runSetData(map[string]interface{}{"running": false, "stopped": false})
		line := "Gateway: already stopped"
		runSummary(line)
		fmt.Println(line)
		return nil
	}
	defer r.close1(link)
	// Opened before the request, so the process id cannot be another one's.
	proc, perr := windows.OpenProcess(windows.SYNCHRONIZE, false, link.engine.ServerPID)
	if perr == nil {
		defer windows.CloseHandle(proc)
	}
	reply, err := gatewayAsk(link, gateway.Frame{Type: gateway.TypeShutdown,
		Shutdown: &gateway.ShutdownPayload{Force: force, Reason: "gateway stop"}})
	if err != nil || reply.Shutdown == nil {
		return exitClassf(2, "gateway stop: the engine did not answer: %v", err)
	}
	answer := reply.Shutdown
	kept := answer.ActiveSessions > 0 && !force
	exited := false
	if !kept && perr == nil && int(link.engine.ServerPID) != os.Getpid() {
		wait, werr := windows.WaitForSingleObject(proc, uint32(gatewayStopWait.Milliseconds()))
		exited = werr == nil && wait == windows.WAIT_OBJECT_0
		if !exited {
			return exitClassf(2, "gateway stop: process %d has not ended yet", link.engine.ServerPID)
		}
	}
	runSetData(map[string]interface{}{"running": false, "stopped": true, "pid": link.engine.ServerPID,
		"processExited": exited, "activeSessions": answer.ActiveSessions, "connectedAgents": answer.ConnectedAgents,
		"forced": force})
	runNumber("activeSessions", answer.ActiveSessions)
	line := fmt.Sprintf("Gateway: stopped (%d agent server(s) now work alone)", answer.ConnectedAgents)
	if kept {
		line = fmt.Sprintf("Gateway: stopped; %d managed session(s) keep running in process %d until they end (--force stops them)",
			answer.ActiveSessions, link.engine.ServerPID)
	}
	runSummary(line)
	fmt.Println(line)
	return nil
}

func runGatewaySetEnabled(enable bool) error {
	verb := "disable"
	if enable {
		verb = "enable"
	}
	path, err := gateway.SettingsPath()
	if err != nil {
		return exitClassf(2, "gateway %s: %v", verb, err)
	}
	previous, changed, err := setGatewayEnabled(path, enable)
	if err != nil {
		return exitClassf(2, "gateway %s: %v", verb, err)
	}
	data := map[string]interface{}{
		"enabled":      enable,
		"previous":     previous,
		"changed":      changed,
		"settingsPath": path,
		"note":         gatewayReconnectNote,
	}
	state := "disabled"
	if enable {
		state = "enabled"
	}
	if !changed {
		state = "already " + state
	}
	line := fmt.Sprintf("Gateway: %s; MCP servers already open pick up the change after a reconnect", state)
	runSetData(data)
	runSummary(line)
	fmt.Println(line)
	return nil
}

// setGatewayEnabled flips only gateway.enabled in cli-settings.json under a
// cross-process lock and writes atomically. Corrupt JSON, non-object shapes,
// non-boolean enabled values, or duplicate case-folded keys fail closed without
// modifying the file.
func setGatewayEnabled(path string, enable bool) (previous bool, changed bool, err error) {
	unlock, err := statedir.Lock(path, gatewaySettingsLockWait)
	if err != nil {
		return false, false, err
	}
	defer unlock()

	raw, err := statedir.ReadFile(path)
	fileMissing := errors.Is(err, os.ErrNotExist)
	if err != nil && !fileMissing {
		return false, false, fmt.Errorf("cannot read %s: %w", path, err)
	}

	root := map[string]json.RawMessage{}
	gw := map[string]json.RawMessage{}
	gwKey := "gateway"
	enKey := "enabled"

	if !fileMissing {
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return false, false, fmt.Errorf("invalid settings in %s: expected a JSON object", path)
		}
		if err := json.Unmarshal(trimmed, &root); err != nil {
			return false, false, fmt.Errorf("invalid settings in %s: %w", path, err)
		}
		gwKey, err = findSingleFoldedKey(root, "gateway", "top-level", path)
		if err != nil {
			return false, false, err
		}
		if rawGW, ok := root[gwKey]; ok {
			rawGW = bytes.TrimSpace(rawGW)
			if len(rawGW) > 0 && !bytes.Equal(rawGW, []byte("null")) {
				if rawGW[0] != '{' {
					return false, false, fmt.Errorf("invalid %q in %s: expected a JSON object", gwKey, path)
				}
				if err := json.Unmarshal(rawGW, &gw); err != nil {
					return false, false, fmt.Errorf("invalid %q in %s: %w", gwKey, path, err)
				}
				enKey, err = findSingleFoldedKey(gw, "enabled", fmt.Sprintf("%q", gwKey), path)
				if err != nil {
					return false, false, err
				}
				if rawEn, ok := gw[enKey]; ok {
					rawEn = bytes.TrimSpace(rawEn)
					if len(rawEn) > 0 && !bytes.Equal(rawEn, []byte("null")) {
						switch {
						case bytes.Equal(rawEn, []byte("true")):
							previous = true
						case bytes.Equal(rawEn, []byte("false")):
							previous = false
						default:
							return false, false, fmt.Errorf("invalid gateway.enabled in %s: expected a boolean", path)
						}
					}
				}
			}
		}
	}

	if previous == enable {
		return previous, false, nil
	}
	if enable {
		gw[enKey] = json.RawMessage("true")
	} else {
		gw[enKey] = json.RawMessage("false")
	}
	gwRaw, err := json.Marshal(gw)
	if err != nil {
		return previous, false, err
	}
	root[gwKey] = gwRaw
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return previous, false, err
	}
	out = append(out, '\n')
	if err := statedir.WriteFileAtomic(path, out, 0o600); err != nil {
		return previous, false, err
	}
	return previous, true, nil
}

func findSingleFoldedKey(m map[string]json.RawMessage, target, scope, path string) (string, error) {
	var first string
	for k := range m {
		if strings.EqualFold(k, target) {
			if first != "" {
				if scope == "top-level" {
					return "", fmt.Errorf("duplicate top-level key %q in %s (conflicts with %q)", k, path, first)
				}
				return "", fmt.Errorf("duplicate key %q in %s of %s (conflicts with %q)", k, scope, path, first)
			}
			first = k
		}
	}
	if first == "" {
		return target, nil
	}
	return first, nil
}
