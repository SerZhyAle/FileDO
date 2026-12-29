//go:build windows

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"filedo/engineclient"
)

// Forward-compatibility guard (FILEDO-1630, WINDOWS-FILE-ENGINE v0.1 rule 7,
// APP-COMMANDS 0.14 section 3): within one cliVersion MAJOR nothing published
// is removed or renamed. The published surface is a flat list of lines in
// testdata/engine_compat_baseline.json; every baseline line must still be
// produced by the current tree. New lines are free.
//
// release.ps1 runs this test with FILEDO_UPDATE_COMPAT=1 at step 9, so the
// names of a release are protected from then on (FILEDO-1568). The update only
// adds lines; a line leaves the baseline by a hand edit, or when the cliVersion
// MAJOR is raised.

const (
	engineCompatBaselinePath = "testdata/engine_compat_baseline.json"
	engineCompatUpdateEnv    = "FILEDO_UPDATE_COMPAT"
)

type engineCompatBaseline struct {
	CliMajor int      `json:"cliMajor"`
	Surface  []string `json:"surface"`
}

// engineCompatAlias is a command alias, written in the manifest as a plain
// spelling or as an object carrying one.
type engineCompatAlias string

func (a *engineCompatAlias) UnmarshalJSON(raw []byte) error {
	var spelling string
	if json.Unmarshal(raw, &spelling) != nil {
		var object struct {
			Spelling string `json:"spelling"`
		}
		if err := json.Unmarshal(raw, &object); err != nil {
			return err
		}
		spelling = object.Spelling
	}
	*a = engineCompatAlias(spelling)
	return nil
}

type engineCompatManifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	CliVersion    string `json:"cliVersion"`
	Families      []struct {
		Operations []struct {
			Name         string   `json:"name"`
			Aliases      []string `json:"aliases"`
			Options      []string `json:"options"`
			SupportsJSON bool     `json:"supportsJson"`
		} `json:"operations"`
	} `json:"families"`
	Commands []struct {
		Name    string              `json:"name"`
		Aliases []engineCompatAlias `json:"aliases"`
		Args    []struct {
			Name   string   `json:"name"`
			Values []string `json:"values"`
		} `json:"args"`
		Returns []struct {
			Name string `json:"name"`
		} `json:"returns"`
	} `json:"commands"`
}

func engineCompatJSONKeys(t *testing.T, prefix string, v interface{}) []string {
	t.Helper()
	typ := reflect.TypeOf(v)
	var out []string
	for i := 0; i < typ.NumField(); i++ {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			t.Fatalf("%s: field %s has no json name", typ.Name(), typ.Field(i).Name)
		}
		out = append(out, prefix+" "+name)
	}
	return out
}

func engineCompatFrameKeys(t *testing.T, prefix string, raw []byte) []string {
	t.Helper()
	var frame map[string]interface{}
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("%s frame %q: %v", prefix, raw, err)
	}
	var out []string
	for key := range frame {
		out = append(out, prefix+" "+key)
	}
	return out
}

func engineCompatManifestLines(m engineCompatManifest) []string {
	var out []string
	out = append(out, fmt.Sprintf("manifest schemaVersion %d", m.SchemaVersion))
	for _, fam := range m.Families {
		for _, op := range fam.Operations {
			p := "op [" + op.Name + "]"
			out = append(out, p)
			for _, alias := range op.Aliases {
				out = append(out, p+" alias "+alias)
			}
			for _, opt := range op.Options {
				out = append(out, p+" option "+opt)
			}
			if op.SupportsJSON {
				out = append(out, p+" supportsJson")
			}
		}
	}
	for _, cmd := range m.Commands {
		p := "command [" + cmd.Name + "]"
		out = append(out, p)
		for _, alias := range cmd.Aliases {
			out = append(out, p+" alias "+string(alias))
		}
		for _, arg := range cmd.Args {
			out = append(out, p+" option "+arg.Name)
			for _, value := range arg.Values {
				out = append(out, p+" option "+arg.Name+" value "+value)
			}
		}
		for _, ret := range cmd.Returns {
			out = append(out, p+" return "+ret.Name)
		}
	}
	return out
}

// engineCompatExitLines states what each unified exit code means to a caller.
func engineCompatExitLines() []string {
	var out []string
	for _, v := range []Verdict{VerdictDone, VerdictPassed, VerdictFailed, VerdictNotProven, VerdictStopped} {
		out = append(out, fmt.Sprintf("verdict [%s] exits %d", v, exitCodeFor(v)))
	}
	for _, code := range []int{0, 1, 2, 10, 11, 12, 13, 14, 15, 16, 20, 21, 22, 23, 24} {
		var v Verdict
		switch code {
		case 0:
			v = VerdictDone
		case 1:
			v = VerdictFailed
		case 16:
			v = VerdictStopped
		default:
			v = verdictForFdsecExit(code)
		}
		status, reason := machineStatusAndReason(v, code, "", "", false)
		out = append(out, fmt.Sprintf("exit %d means [%s] [%s] [%s]", code, v, status, reason))
	}
	out = append(out,
		fmt.Sprintf("exit name credential-or-tamper %d", fdsecExitCredentialOrTamper),
		fmt.Sprintf("exit name damaged %d", fdsecExitDamaged))
	return out
}

// engineCompatAnswerDataLines lists the documented `numbers` and `data` keys of
// every command's --json answer.
func engineCompatAnswerDataLines(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "catalog", "commands.json"))
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		AnswerFields map[string]struct {
			Numbers map[string]json.RawMessage `json:"numbers"`
			Data    map[string]json.RawMessage `json:"data"`
		} `json:"answerFields"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	var out []string
	for command, fields := range catalog.AnswerFields {
		for key := range fields.Numbers {
			out = append(out, "answer ["+command+"] numbers "+key)
		}
		for key := range fields.Data {
			out = append(out, "answer ["+command+"] data "+key)
		}
	}
	return out
}

// engineCompatWireLines reads the frame keys from the code that writes and
// reads them: the request structs and the server's own result and event frames.
func engineCompatWireLines(t *testing.T) []string {
	t.Helper()
	var out []string
	out = append(out, fmt.Sprintf("wire schemaVersion server %d client %d", engineSchemaVersion, engineclient.NDJSONSchemaVersion))
	for _, kind := range []engineclient.NDJSONFrameKind{engineclient.FrameKindCall, engineclient.FrameKindCancel, engineclient.FrameKindEvent, engineclient.FrameKindResult} {
		out = append(out, "wire kind "+string(kind))
	}
	out = append(out, engineCompatJSONKeys(t, "wire server call", engineCallRequest{})...)
	out = append(out, engineCompatJSONKeys(t, "wire client call", engineclient.NDJSONCallFrame{})...)
	out = append(out, engineCompatJSONKeys(t, "wire client cancel", engineclient.NDJSONCancelFrame{})...)
	out = append(out, engineCompatJSONKeys(t, "answer envelope", machineAnswer{})...)
	out = append(out, engineCompatJSONKeys(t, "answer window", appCmdResponse{})...)
	out = append(out, engineCompatJSONKeys(t, "answer undo", outcomeUndo{})...)
	out = append(out, engineCompatJSONKeys(t, "answer next", outcomeNext{})...)
	out = append(out, engineCompatJSONKeys(t, "answer item", outcomeItem{})...)

	var buf strings.Builder
	srv := &engineServer{out: &buf}
	call := func() *engineActiveCall {
		return &engineActiveCall{req: engineCallRequest{RequestID: "r1"}}
	}
	srv.emitMachineAnswerResultFor(call(), machineAnswer{
		Command: "c", Status: "done", Verdict: string(VerdictDone), Reason: "r", Message: "m",
		ElapsedMs: 1, StartedAt: "s", FinishedAt: "f",
		Numbers:   map[string]interface{}{"n": 1},
		Artifacts: map[string]string{"a": "b"},
		Undo:      &outcomeUndo{Available: true, RunID: 1},
		Next:      &outcomeNext{Retryable: true},
		Items:     []outcomeItem{{}}, MoreItems: 1,
		Data:      map[string]interface{}{"d": 1},
		FilesLeft: []string{"x"}, Reports: []string{"y"}, DetailFile: "z",
	})
	out = append(out, engineCompatFrameKeys(t, "wire result", []byte(buf.String()))...)

	buf.Reset()
	srv.writeFrame(buildEngineErrorResult("r1", "c", "refused", 10, reasonBadArgument, "m"))
	out = append(out, engineCompatFrameKeys(t, "wire refusal", []byte(buf.String()))...)

	buf.Reset()
	srv.writeEventFrame(call(), json.RawMessage(`{}`))
	out = append(out, engineCompatFrameKeys(t, "wire event", []byte(buf.String()))...)
	return out
}

func engineCompatReadManifest(t *testing.T) engineCompatManifest {
	t.Helper()
	raw, err := os.ReadFile("cli-commands.json")
	if err != nil {
		t.Fatal(err)
	}
	var m engineCompatManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func engineCompatSurface(t *testing.T, m engineCompatManifest) []string {
	t.Helper()
	out := engineCompatManifestLines(m)
	out = append(out, engineCompatExitLines()...)
	out = append(out, engineCompatAnswerDataLines(t)...)
	out = append(out, engineCompatWireLines(t)...)
	slices.Sort(out)
	return slices.Compact(out)
}

// engineCompatMissing returns the baseline lines the current surface lost.
func engineCompatMissing(baseline, current []string) []string {
	have := make(map[string]bool, len(current))
	for _, line := range current {
		have[line] = true
	}
	var out []string
	for _, line := range baseline {
		if !have[line] {
			out = append(out, line)
		}
	}
	return out
}

func engineCompatLoadBaseline(t *testing.T) engineCompatBaseline {
	t.Helper()
	raw, err := os.ReadFile(engineCompatBaselinePath)
	if err != nil {
		t.Fatalf("%v (run once with %s=1 to create it)", err, engineCompatUpdateEnv)
	}
	var b engineCompatBaseline
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	if len(b.Surface) == 0 {
		t.Fatal("baseline surface is empty")
	}
	return b
}

func TestEngineCompatBaseline(t *testing.T) {
	m := engineCompatReadManifest(t)
	version, err := engineclient.ParseCLIVersion(m.CliVersion)
	if err != nil {
		t.Fatal(err)
	}
	current := engineCompatSurface(t, m)

	if os.Getenv(engineCompatUpdateEnv) == "1" {
		next := engineCompatBaseline{CliMajor: version[0], Surface: current}
		if raw, err := os.ReadFile(engineCompatBaselinePath); err == nil {
			var old engineCompatBaseline
			if err := json.Unmarshal(raw, &old); err != nil {
				t.Fatal(err)
			}
			if old.CliMajor == version[0] {
				next.Surface = append(next.Surface, old.Surface...)
				slices.Sort(next.Surface)
				next.Surface = slices.Compact(next.Surface)
			}
		}
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", " ")
		if err := enc.Encode(next); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(engineCompatBaselinePath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(engineCompatBaselinePath, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	base := engineCompatLoadBaseline(t)
	if version[0] != base.CliMajor {
		t.Fatalf("cliVersion %s differs in MAJOR from baseline %d; regenerate with %s=1", m.CliVersion, base.CliMajor, engineCompatUpdateEnv)
	}
	if missing := engineCompatMissing(base.Surface, current); len(missing) > 0 {
		t.Errorf("%d published names were removed or renamed within cliVersion %d (WINDOWS-FILE-ENGINE rule 7):\n%s",
			len(missing), base.CliMajor, strings.Join(missing, "\n"))
	}
}

// The guard must be able to fail: take one published thing of each sort away
// and see it named.
func TestEngineCompatGuardDetectsRemoval(t *testing.T) {
	base := engineCompatLoadBaseline(t).Surface

	lost := func(current []string, want string) {
		t.Helper()
		if missing := engineCompatMissing(base, current); !slices.Contains(missing, want) {
			t.Errorf("removal of %q not reported, missing = %v", want, missing)
		}
	}

	m := engineCompatReadManifest(t)
	m.Families[0].Operations = m.Families[0].Operations[1:]
	first := engineCompatReadManifest(t).Families[0].Operations[0].Name
	lost(engineCompatSurface(t, m), "op ["+first+"]")

	m = engineCompatReadManifest(t)
	op := &m.Families[0].Operations[0]
	option := op.Options[0]
	op.Options[0] = option + "-renamed"
	lost(engineCompatSurface(t, m), "op ["+op.Name+"] option "+option)

	full := engineCompatSurface(t, engineCompatReadManifest(t))
	for _, line := range []string{
		"answer envelope verdict",
		"wire result requestId",
		"wire server call argv",
		"exit 10 means [Not proven] [refused] [bad-argument]",
	} {
		lost(slices.DeleteFunc(slices.Clone(full), func(s string) bool { return s == line }), line)
		if !slices.Contains(base, line) {
			t.Errorf("baseline lacks %q", line)
		}
	}
}

func TestEngineCompatClientAcceptsAdditions(t *testing.T) {
	frame, err := engineclient.ParseNDJSONFrame([]byte(`{"schemaVersion":1,"kind":"result","requestId":"r1","command":"exists","status":"done","verdict":"Done","exitCode":0,"futureMember":{"a":1}}`))
	if err != nil || frame.Result == nil || frame.Result.ExitCode != 0 {
		t.Fatalf("result with unknown member: %+v, %v", frame, err)
	}
	frame, err = engineclient.ParseNDJSONFrame([]byte(`{"schemaVersion":1,"kind":"future-kind","requestId":"r1","futureMember":true}`))
	if err != nil || frame.Result != nil || frame.Event != nil || frame.Kind.IsKnownResponse() {
		t.Fatalf("unknown frame kind: %+v, %v", frame, err)
	}
	frame, err = engineclient.ParseNDJSONFrame([]byte(`{"schemaVersion":1,"kind":"event","requestId":"r1","event":{"schemaVersion":1,"kind":"future-event","futureMember":1}}`))
	if err != nil || frame.Event == nil {
		t.Fatalf("unknown event kind: %+v, %v", frame, err)
	}
	manifest, err := engineclient.ParseManifest([]byte(`{"schemaVersion":1,"cliVersion":"1.99","futureMember":1,"families":[{"name":"future","operations":[{"name":"exists","options":["--json","--future"],"futureMember":1}]}]}`))
	if err != nil || !manifest.HasOption("exists", "--json") {
		t.Fatalf("manifest with unknown members: %v", err)
	}
	for _, line := range []string{
		`{"schemaVersion":2,"kind":"result","requestId":"r1","exitCode":0}`,
		`{"schemaVersion":2,"kind":"future-kind","requestId":"r1"}`,
	} {
		if _, err := engineclient.ParseNDJSONFrame([]byte(line)); err == nil {
			t.Errorf("higher MAJOR accepted: %s", line)
		}
	}
}

func TestEngineCompatServerAcceptsAdditions(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	dir := t.TempDir()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := &engineServer{exe: filedoExe, idleTimeout: 30 * time.Second, out: outW}
	done := make(chan int, 1)
	go func() {
		code := srv.serve(inR, outW)
		_ = outW.Close()
		done <- code
	}()
	defer func() {
		_ = inW.Close()
		if code := <-done; code != 0 {
			t.Errorf("serve exit code %d, want 0", code)
		}
		srv.shutdown()
	}()

	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	send := func(line string) *engineclient.Response {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatalf("write: %v", err)
		}
		if !sc.Scan() {
			t.Fatalf("stdout closed after %s: %v", line, sc.Err())
		}
		frame, err := engineclient.ParseNDJSONFrame(sc.Bytes())
		if err != nil || frame.Result == nil {
			t.Fatalf("frame %q: %v", sc.Bytes(), err)
		}
		return frame.Result
	}

	// A higher MAJOR request must not run at all; the same request as MAJOR 1
	// does run, which proves the refusal is what kept the folder away.
	target := filepath.Join(dir, "made")
	mkdir := func(version int) string {
		argv, err := json.Marshal([]string{"mkdir", target, "--json", "nohist"})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"schemaVersion":%d,"kind":"call","requestId":"m%d","argv":%s,"futureMember":1}`, version, version, argv)
	}
	refused := send(mkdir(2))
	if refused.Verdict != engineclient.VerdictNotProven || refused.Reason != "unsupported" {
		t.Fatalf("higher MAJOR: verdict %q reason %q", refused.Verdict, refused.Reason)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("higher MAJOR request left %s behind: %v", target, err)
	}

	// An unknown request kind is refused by name and the session stays usable.
	if got := send(`{"schemaVersion":1,"kind":"future-kind","requestId":"k1","futureMember":1}`); got.Reason != "unsupported" {
		t.Fatalf("unknown kind: %+v", got)
	}

	if got := send(mkdir(1)); got.ExitCode != 0 {
		t.Fatalf("mkdir with unknown member: exit %d reason %q", got.ExitCode, got.Reason)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("control mkdir made nothing: %v", err)
	}
}

// Event kinds the server does not know pass through to the client unchanged.
func TestEngineCompatServerForwardsUnknownEventKind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	line := `{"schemaVersion":1,"kind":"future-event","futureMember":1}`
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	events, err := (&engineEventTailer{path: path}).poll()
	if err != nil || len(events) != 1 || string(events[0]) != line {
		t.Fatalf("poll: %q, %v", events, err)
	}
}
