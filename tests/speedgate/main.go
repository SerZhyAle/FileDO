//go:build windows

// Command speedgate measures how long a FileDO call takes and compares it with the
// checked-in budget (tests/speed-budget.json, FILEDO-1638). Run it through
// tests/check-speed-budget.ps1, on the real host only.
//
// Every row is timed in alternating order with its native equivalent, in rounds that
// also time the control `cmd /c exit`, so a busy PC slows both sides alike.
//
// Exit 0: every row within budget. 1: a row over budget. 2: inconclusive (the control
// rows are unstable) or the measurement could not be made.
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// Round medians of the control further apart than this make the run inconclusive.
	unstableRounds = 1.6
	// A control this many times over its reference means the PC is too busy to judge.
	busyControl = 3.0
	callTimeout = 30 * time.Second
)

type budget struct {
	CmdRefMs     float64            `json:"cmdRefMs"`
	OneShotRatio float64            `json:"oneShotRatio"`
	SessionMs    map[string]float64 `json:"sessionMs"`
}

type row struct {
	name    string
	oneShot bool
	op      func() error
	native  func() error
	opMs    []float64
	natMs   []float64
}

func main() {
	exe := flag.String("exe", "", "filedo.exe to measure")
	budgetPath := flag.String("budget", "tests/speed-budget.json", "budget file")
	workDir := flag.String("work", "temp/speedgate", "folder for the run's own scratch subfolder")
	short := flag.Bool("short", false, "short form: fewer samples")
	flag.Parse()

	code, err := run(*exe, *budgetPath, *workDir, *short)
	if err != nil {
		fmt.Printf("speed-budget: could not verify: %v\n", err)
		code = 2
	}
	os.Exit(code)
}

func run(exe, budgetPath, workDir string, short bool) (int, error) {
	raw, err := os.ReadFile(budgetPath)
	if err != nil {
		return 2, err
	}
	var b budget
	if err := json.Unmarshal(raw, &b); err != nil {
		return 2, fmt.Errorf("%s: %w", budgetPath, err)
	}
	if b.CmdRefMs <= 0 || b.OneShotRatio <= 0 {
		return 2, fmt.Errorf("%s: cmdRefMs and oneShotRatio must be above zero", budgetPath)
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return 2, err
	}
	if _, err := os.Stat(exe); err != nil {
		return 2, err
	}

	f, err := newFixture(workDir)
	if err != nil {
		return 2, err
	}
	defer f.remove()
	// The owner's history, journal and run cards stay untouched.
	if err := os.Setenv("FILEDO_STATE_DIR", f.state); err != nil {
		return 2, err
	}

	mcp, err := startSession(exe, "mcp")
	if err != nil {
		return 2, err
	}
	defer mcp.close()
	if _, err := mcp.roundTrip(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"speedgate","version":"1"}}}`); err != nil {
		return 2, fmt.Errorf("mcp initialize: %w", err)
	}
	engine, err := startSession(exe, "engine", "serve")
	if err != nil {
		return 2, err
	}
	defer engine.close()

	rows := buildRows(exe, f, mcp, engine)

	rounds, oneShotN, sessionN := 10, 8, 3
	if short {
		rounds, oneShotN, sessionN = 3, 3, 2
	}

	// One unmeasured pass: the first call of a session pays for what later calls reuse.
	for _, r := range rows {
		if err := r.native(); err != nil {
			return 2, fmt.Errorf("%s (native): %w", r.name, err)
		}
		if err := r.op(); err != nil {
			return 2, fmt.Errorf("%s: %w", r.name, err)
		}
	}

	control := func() error { return exec.Command("cmd", "/c", "exit").Run() }
	var controlMs, roundMedians []float64
	for round := 0; round < rounds; round++ {
		var inRound []float64
		for _, r := range rows {
			// The control is sampled between the rows, so it sees the same load they do.
			ms, err := timed(control)
			if err != nil {
				return 2, fmt.Errorf("cmd /c exit: %w", err)
			}
			inRound = append(inRound, ms)
			n := sessionN
			if r.oneShot {
				n = oneShotN
			}
			for i := 0; i < n; i++ {
				first, second := r.native, r.op
				if (round+i)%2 == 1 {
					first, second = r.op, r.native
				}
				a, err := timed(first)
				if err != nil {
					return 2, fmt.Errorf("%s: %w", r.name, err)
				}
				c, err := timed(second)
				if err != nil {
					return 2, fmt.Errorf("%s: %w", r.name, err)
				}
				if (round+i)%2 == 1 {
					a, c = c, a
				}
				r.natMs, r.opMs = append(r.natMs, a), append(r.opMs, c)
			}
		}
		controlMs = append(controlMs, inRound...)
		roundMedians = append(roundMedians, percentile(inRound, 50))
	}

	cmdP50, cmdP95 := percentile(controlMs, 50), percentile(controlMs, 95)
	lowest, highest := percentile(roundMedians, 0), percentile(roundMedians, 100)
	spread := highest / lowest
	unstable := spread > unstableRounds || cmdP50 > busyControl*b.CmdRefMs
	scale := max(1, cmdP50/b.CmdRefMs)

	fmt.Printf("control cmd /c exit: p50 %.2f ms, p95 %.2f ms, round medians %.2f..%.2f ms (spread %.2f), reference %.2f ms\n",
		cmdP50, cmdP95, lowest, highest, spread, b.CmdRefMs)
	fmt.Printf("%-28s %9s %9s %11s %8s %9s  %s\n", "row", "p50 ms", "p95 ms", "native p50", "ratio", "limit ms", "verdict")
	over := 0
	for _, r := range rows {
		p50, p95 := percentile(r.opMs, 50), percentile(r.opMs, 95)
		native := percentile(r.natMs, 50)
		ratio := "-"
		if native > 0 {
			ratio = fmt.Sprintf("%.1f", p50/native)
		}
		var limit float64
		if r.oneShot {
			limit = b.OneShotRatio * cmdP50
		} else {
			ms, ok := b.SessionMs[r.name]
			if !ok {
				return 2, fmt.Errorf("%s: no budget for the row %q", budgetPath, r.name)
			}
			limit = ms * scale
		}
		verdict := "ok"
		if p50 > limit {
			verdict = "OVER"
			over++
		}
		fmt.Printf("%-28s %9.3f %9.3f %11.3f %8s %9.2f  %s\n", r.name, p50, p95, native, ratio, limit, verdict)
	}

	switch {
	case unstable:
		fmt.Printf("speed-budget: INCONCLUSIVE (the control rows are unstable; %d row(s) over budget)\n", over)
		return 2, nil
	case over > 0:
		fmt.Printf("speed-budget: FAIL (%d row(s) over budget)\n", over)
		return 1, nil
	}
	fmt.Printf("speed-budget: PASS (%d rows)\n", len(rows))
	return 0, nil
}

// The monotonic clock of the Go runtime steps by half a millisecond and more on
// Windows, so a call is timed with the performance counter.
var (
	kernel32  = windows.NewLazySystemDLL("kernel32.dll")
	qpcCount  = kernel32.NewProc("QueryPerformanceCounter")
	qpcRate   = kernel32.NewProc("QueryPerformanceFrequency")
	qpcPerSec = performance(qpcRate)
)

func performance(proc *windows.LazyProc) int64 {
	var v int64
	_, _, _ = proc.Call(uintptr(unsafe.Pointer(&v)))
	return v
}

func timed(f func() error) (float64, error) {
	start := performance(qpcCount)
	err := f()
	return float64(performance(qpcCount)-start) * 1000 / float64(qpcPerSec), err
}

// percentile is the nearest-rank percentile; 0 is the lowest value.
func percentile(values []float64, p int) float64 {
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	i := (len(s)*p+99)/100 - 1
	return s[min(max(i, 0), len(s)-1)]
}

type fixture struct {
	root, state, small, large, write, plain, linked, junction string
	pairs                                                     [2]string
}

func newFixture(dir string) (*fixture, error) {
	// A subfolder of its own: the run empties it, never the folder that was given.
	root, err := filepath.Abs(filepath.Join(dir, "speedgate-work"))
	if err != nil {
		return nil, err
	}
	f := &fixture{
		root:   root,
		state:  filepath.Join(root, "state"),
		small:  filepath.Join(root, "small.txt"),
		large:  filepath.Join(root, "large.txt"),
		write:  filepath.Join(root, "write.txt"),
		plain:  filepath.Join(root, "plain"),
		linked: filepath.Join(root, "linked"),
		pairs:  [2]string{filepath.Join(root, "pairs-a.json"), filepath.Join(root, "pairs-b.json")},
	}
	f.junction = filepath.Join(f.linked, "link")
	f.remove()
	for _, d := range []string{f.state, f.plain, f.linked} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	line := []byte("speed gate fixture line, plain text\r\n")
	files := map[string][]byte{
		f.small:    bytes.Repeat(line, 3),
		f.large:    bytes.Repeat(line, 350*1024/len(line)),
		f.write:    []byte("alpha\r\n"),
		f.pairs[0]: []byte(`[{"old":"alpha","new":"omega"}]`),
		f.pairs[1]: []byte(`[{"old":"omega","new":"alpha"}]`),
	}
	for i := 0; i < 40; i++ {
		name := fmt.Sprintf("file%02d.txt", i)
		files[filepath.Join(f.plain, name)] = line
		files[filepath.Join(f.linked, name)] = line
	}
	for p, data := range files {
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return nil, err
		}
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", f.junction, f.plain).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("junction: %v: %s", err, bytes.TrimSpace(out))
	}
	return f, nil
}

func (f *fixture) remove() {
	// The junction first: the link goes, what it points to is not walked.
	_ = os.Remove(f.junction)
	_ = os.RemoveAll(f.root)
}

type session struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr bytes.Buffer
	seq    int
}

func startSession(exe string, args ...string) (*session, error) {
	s := &session{cmd: exec.Command(exe, args...)}
	s.cmd.Stderr = &s.stderr
	in, err := s.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	s.in, s.out = in, bufio.NewReaderSize(out, 1<<20)
	return s, s.cmd.Start()
}

// roundTrip sends one request line and reads one answer line. A session that does
// not answer is killed, which ends the read.
func (s *session) roundTrip(request string) ([]byte, error) {
	guard := time.AfterFunc(callTimeout, func() { _ = s.cmd.Process.Kill() })
	defer guard.Stop()
	if _, err := io.WriteString(s.in, request+"\n"); err != nil {
		return nil, err
	}
	line, err := s.out.ReadBytes('\n')
	if err != nil {
		return nil, fmt.Errorf("no answer: %w %s", err, strings.TrimSpace(s.stderr.String()))
	}
	return line, nil
}

func (s *session) close() {
	_ = s.in.Close()
	guard := time.AfterFunc(10*time.Second, func() { _ = s.cmd.Process.Kill() })
	defer guard.Stop()
	_ = s.cmd.Wait()
}

// The answer is checked by looking for its marks, not by decoding it: decoding a
// 350 KB answer would be timed as FileDO's own work.
func (s *session) mcpCall(tool string, arguments map[string]any) error {
	s.seq++
	request, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": s.seq, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": arguments}})
	if err != nil {
		return err
	}
	answer, err := s.roundTrip(string(request))
	if err != nil {
		return err
	}
	if !bytes.Contains(answer, []byte(`"isError":false`)) {
		return fmt.Errorf("mcp %s failed: %.400s", tool, answer)
	}
	return nil
}

func (s *session) engineCall(argv ...string) error {
	s.seq++
	request, err := json.Marshal(map[string]any{"schemaVersion": 1, "kind": "call", "requestId": fmt.Sprint(s.seq), "argv": argv})
	if err != nil {
		return err
	}
	answer, err := s.roundTrip(string(request))
	if err != nil {
		return err
	}
	if !bytes.Contains(answer, []byte(`"kind":"result"`)) || !bytes.Contains(answer, []byte(`"exitCode":0`)) {
		return fmt.Errorf("engine %s failed: %.400s", strings.Join(argv, " "), answer)
	}
	return nil
}

func buildRows(exe string, f *fixture, mcp, engine *session) []*row {
	oneShot := func(args ...string) func() error {
		return func() error { return exec.Command(exe, args...).Run() }
	}
	exit := func() error { return exec.Command("cmd", "/c", "exit").Run() }
	rows := []*row{
		{name: "one-shot exists", oneShot: true, op: oneShot("exists", f.small, "--json"), native: exit},
		{name: "one-shot read-text", oneShot: true, op: oneShot("read-text", f.small, "--json"), native: exit},
		{name: "one-shot list", oneShot: true, op: oneShot("list", f.plain, "--depth", "1", "--json"), native: exit},
	}

	stat := func() error { _, err := os.Stat(f.small); return err }
	read := func(path string) func() error {
		return func() error { _, err := os.ReadFile(path); return err }
	}
	list := func(dir string) func() error {
		return func() error {
			entries, err := os.ReadDir(dir)
			for _, e := range entries {
				if _, ierr := e.Info(); ierr != nil {
					return ierr
				}
			}
			return err
		}
	}
	facts := func() error { _, err := os.Lstat(f.small); return err }
	hash := func() error {
		data, err := os.ReadFile(f.small)
		_ = sha256.Sum256(data)
		return err
	}
	// Each write swaps the word back, so every call has one match to replace.
	writes := 0
	nativeWrite := func() error {
		data, err := os.ReadFile(f.write)
		if err != nil {
			return err
		}
		return os.WriteFile(f.write, data, 0o644)
	}
	nextPairs := func() (string, string) {
		old, new := "alpha", "omega"
		if writes%2 == 1 {
			old, new = new, old
		}
		writes++
		return old, new
	}

	add := func(name string, native func() error, viaMCP func() error, argv ...string) {
		rows = append(rows,
			&row{name: "mcp " + name, op: viaMCP, native: native},
			&row{name: "engine " + name, op: func() error { return engine.engineCall(argv...) }, native: native})
	}
	call := func(tool string, arguments map[string]any) func() error {
		return func() error { return mcp.mcpCall(tool, arguments) }
	}
	readArgs := func(path string) map[string]any {
		return map[string]any{"files": []map[string]any{{"path": path}}}
	}

	add("exists", stat, call("exists", map[string]any{"paths": []string{f.small}}), "exists", f.small)
	add("small read", read(f.small), call("read_text", readArgs(f.small)), "read-text", f.small)
	add("exact read", read(f.small), call("read_text", map[string]any{"files": []map[string]any{{"path": f.small}}, "keep-eol": true}),
		"read-text", f.small, "--keep-eol")
	add("350 KB read", read(f.large), call("read_text", readArgs(f.large)), "read-text", f.large)
	add("list", list(f.plain), call("list", map[string]any{"path": f.plain, "depth": 1}), "list", f.plain, "--depth", "1")
	add("list with junction", list(f.linked), call("list", map[string]any{"path": f.linked, "depth": 1}), "list", f.linked, "--depth", "1")
	add("file facts", facts, call("file_info", map[string]any{"path": f.small}), "info", f.small)
	add("small hash", hash, call("checksum", map[string]any{"path": f.small}), "hash", f.small)
	add("processes", processList, call("processes", map[string]any{}), "query", "processes")

	rows = append(rows,
		&row{name: "mcp small write", native: nativeWrite, op: func() error {
			old, new := nextPairs()
			return mcp.mcpCall("replace_text", map[string]any{"paths": []string{f.write}, "pairs": []map[string]string{{"old": old, "new": new}}})
		}},
		&row{name: "engine small write", native: nativeWrite, op: func() error {
			old, _ := nextPairs()
			pairs := f.pairs[0]
			if old != "alpha" {
				pairs = f.pairs[1]
			}
			return engine.engineCall("replace-text", f.write, "--pairs", pairs)
		}})
	return rows
}

// processList is the native side of `processes`: one walk of the process snapshot.
func processList() error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil
	}
	return err
}
