package engineclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const residentManifestJSON = `{
  "schemaVersion": 1,
  "product": "FileDO",
  "exe": "filedo.exe",
  "cliVersion": "1.2",
  "families": [
    {
      "name": "target-first",
      "exe": "filedo.exe",
      "operations": [
        { "name": "copy", "options": ["--json", "nohist"], "supportsJson": true, "exitCodes": [0, 1, 2] },
        { "name": "exists", "options": ["--json"], "supportsJson": true, "exitCodes": [0, 11] },
        { "name": "engine serve", "options": [], "supportsJson": false, "exitCodes": [0, 1] }
      ]
    },
    {
      "name": "vd",
      "exe": "filedo.exe",
      "operations": [
        { "name": "vd info", "options": ["--json"], "supportsJson": true, "exitCodes": [0, 20] }
      ]
    }
  ]
}`

const customResidentManifestJSON = `{
  "schemaVersion": 1,
  "product": "FileDO",
  "exe": "filedo.exe",
  "cliVersion": "1.2",
  "families": [
    {
      "name": "target-first",
      "exe": "filedo.exe",
      "operations": [
        { "name": "exists", "options": ["--json"], "supportsJson": true, "exitCodes": [0, 11] },
        { "name": "session run", "options": [], "supportsJson": false, "exitCodes": [0] }
      ]
    }
  ]
}`

func makeCopy(t *testing.T, manifestRaw string) ResolvedCopy {
	t.Helper()
	m, err := ParseManifest([]byte(manifestRaw))
	if err != nil {
		t.Fatal(err)
	}
	return ResolvedCopy{
		Exe:      `C:\Tools\FileDO\filedo.exe`,
		Source:   SourceSharedPath,
		Manifest: m,
	}
}

type fakePipeSession struct {
	mu           sync.Mutex
	inR          *io.PipeReader
	inW          *io.PipeWriter
	outR         *io.PipeReader
	outW         *io.PipeWriter
	exited       chan error
	terminated   atomic.Bool
	eofClosed    atomic.Bool
	env          []string
	residentArgs []string
	onCall       func(call NDJSONCallFrame, write func(string))
	onCancel     func(cancel NDJSONCancelFrame, write func(string))
	ignoreEOF    bool
	exitOnce     sync.Once
}

func newFakePipeSession(residentArgs, env []string, ignoreEOF bool, handler func(call NDJSONCallFrame, write func(string)), onCancel func(cancel NDJSONCancelFrame, write func(string))) (*sessionProcess, *fakePipeSession) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	fs := &fakePipeSession{
		inR:          inR,
		inW:          inW,
		outR:         outR,
		outW:         outW,
		exited:       make(chan error, 1),
		env:          env,
		residentArgs: residentArgs,
		onCall:       handler,
		onCancel:     onCancel,
		ignoreEOF:    ignoreEOF,
	}
	write := func(line string) {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		_, _ = io.WriteString(outW, line)
	}
	finish := func(err error) {
		fs.exitOnce.Do(func() {
			_ = outW.Close()
			fs.exited <- err
			close(fs.exited)
		})
	}
	go func() {
		dec := json.NewDecoder(inR)
		for {
			var raw map[string]any
			if err := dec.Decode(&raw); err != nil {
				fs.eofClosed.Store(true)
				if !fs.ignoreEOF {
					finish(nil)
				}
				return
			}
			kind, _ := raw["kind"].(string)
			b, _ := json.Marshal(raw)
			switch kind {
			case "call":
				var cf NDJSONCallFrame
				_ = json.Unmarshal(b, &cf)
				if fs.onCall != nil {
					go fs.onCall(cf, write)
				}
			case "cancel":
				var cf NDJSONCancelFrame
				_ = json.Unmarshal(b, &cf)
				if fs.onCancel != nil {
					go fs.onCancel(cf, write)
				}
			}
		}
	}()
	var closeOnce sync.Once
	sp := &sessionProcess{
		pid:    4242,
		stdin:  inW,
		stdout: outR,
		exited: fs.exited,
		terminate: func(code uint32) error {
			fs.terminated.Store(true)
			_ = inR.Close()
			finish(nil)
			return nil
		},
		closeHandles: func() {
			closeOnce.Do(func() {
				_ = inW.Close()
				_ = outR.Close()
			})
		},
	}
	return sp, fs
}

func TestTierB_LazyStartReuseNohistAndEvents(t *testing.T) {
	copy := makeCopy(t, residentManifestJSON)
	var starts atomic.Int32
	var mu sync.Mutex
	var seenArgvs [][]string
	var seenEnv []string

	c := New(Config{
		StateDir:    `C:\State\MyApp`,
		IdleTimeout: 5 * time.Second,
	})
	c.tierBBaseEnv = []string{"PATH=C:\\Windows", "FILEDO_STATE_DIR=C:\\Old"}
	c.tierBStarter = func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
		starts.Add(1)
		seenEnv = append([]string(nil), env...)
		sp, _ := newFakePipeSession(residentArgs, env, false, func(cf NDJSONCallFrame, write func(string)) {
			mu.Lock()
			seenArgvs = append(seenArgvs, cf.Argv)
			mu.Unlock()
			write(fmt.Sprintf(`{"schemaVersion":1,"kind":"event","requestId":%q,"event":{"schemaVersion":1,"kind":"future-kind","data":{}}}`+"\n", cf.RequestID))
			write(fmt.Sprintf(`{"schemaVersion":1,"kind":"event","requestId":%q,"event":{"schemaVersion":1,"kind":"progress","data":{"doneItems":1,"totalItems":0}}}`+"\n", cf.RequestID))
			write(fmt.Sprintf(`{"schemaVersion":1,"kind":"heartbeat","requestId":%q}`+"\n", cf.RequestID))
			write(fmt.Sprintf(`{"schemaVersion":1,"kind":"result","requestId":%q,"command":"copy","status":"done","verdict":"Done","exitCode":0,"numbers":{"ok":1}}`+"\n", cf.RequestID))
		}, nil)
		return sp, nil
	}
	defer c.Close()

	// Lazy start: zero processes before first call.
	if starts.Load() != 0 {
		t.Fatalf("expected lazy start (0 procs), got %d", starts.Load())
	}

	var eventTotal atomic.Int32
	for i := 0; i < 25; i++ {
		verb := "copy"
		if i%2 == 1 {
			verb = "exists"
		}
		res, err := c.RunWithCopy(context.Background(), copy, RunRequest{
			Verb: verb,
			Args: []string{verb, `C:\src`},
			OnEvent: func(ev StreamEvent) {
				eventTotal.Add(1)
			},
		})
		if err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
		if res.Transport != TransportTierB || res.Verdict != VerdictDone || res.DowngradedFromTierB {
			t.Fatalf("call %d unexpected result: %+v", i, res)
		}
	}

	if starts.Load() != 1 {
		t.Fatalf("expected 1 reused child across 25 calls, got %d", starts.Load())
	}
	if eventTotal.Load() != 25 {
		t.Fatalf("expected 25 known progress events (unknown skipped), got %d", eventTotal.Load())
	}
	if got, ok := envLookup(seenEnv, "FILEDO_STATE_DIR"); !ok || got != `C:\State\MyApp` {
		t.Fatalf("expected isolated FILEDO_STATE_DIR, got (%q, %v)", got, ok)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(seenArgvs[0], "nohist") || !slices.Contains(seenArgvs[0], "--json") {
		t.Fatalf("copy call missing --json/nohist: %v", seenArgvs[0])
	}
	if slices.Contains(seenArgvs[1], "nohist") {
		t.Fatalf("exists call does not advertise nohist: %v", seenArgvs[1])
	}

	// Secret on command line is rejected before spawn.
	_, err := c.RunWithCopy(context.Background(), copy, RunRequest{
		Verb: "copy",
		Args: []string{"copy", "p:hunter2"},
	})
	if !errors.Is(err, ErrCredentialOnCommandLine) {
		t.Fatalf("expected ErrCredentialOnCommandLine, got %v", err)
	}
}

func TestTierB_SchemaVersionRefusalNotProvenNoDowngrade(t *testing.T) {
	copy := makeCopy(t, residentManifestJSON)
	cases := []struct {
		name string
		line string
	}{
		{"outer higher major", `{"schemaVersion":2,"kind":"result","requestId":"r1","command":"exists","status":"done","verdict":"Done","exitCode":0}` + "\n"},
		{"outer string version", `{"schemaVersion":"1","kind":"result","requestId":"r1","command":"exists","exitCode":0}` + "\n"},
		{"embedded event higher major", `{"schemaVersion":1,"kind":"event","requestId":"r1","event":{"schemaVersion":2,"kind":"progress","data":{}}}` + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tierACalls atomic.Int32
			var fake *fakePipeSession
			c := New(Config{StateDir: `C:\State`})
			c.tierARunner = func(ctx context.Context, cfg Config, copy ResolvedCopy, req RunRequest) (*RunResult, error) {
				tierACalls.Add(1)
				return &RunResult{Transport: TransportTierA, Verdict: VerdictDone}, nil
			}
			c.tierBStarter = func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
				sp, fs := newFakePipeSession(residentArgs, env, false, func(cf NDJSONCallFrame, write func(string)) {
					write(tc.line)
				}, nil)
				fake = fs
				return sp, nil
			}
			defer c.Close()

			res, err := c.RunWithCopy(context.Background(), copy, RunRequest{
				Verb: "exists",
				Args: []string{"exists", `C:\a`},
			})
			if err != nil {
				t.Fatalf("expected nil error (Not proven result), got %v", err)
			}
			if res.Verdict != VerdictNotProven || res.Transport != TransportTierB || res.Decision.AllowFallback || res.EventProtocolErr == nil {
				t.Fatalf("unexpected schema refusal result: %+v", res)
			}
			if tierACalls.Load() != 0 {
				t.Fatalf("schema mismatch must NOT downgrade to Tier A")
			}
			if fake == nil || !fake.terminated.Load() {
				t.Fatalf("expected broken child torn down on schema mismatch")
			}
		})
	}
}

func TestTierB_IdleTimeoutAndCleanEOFClose(t *testing.T) {
	copy := makeCopy(t, residentManifestJSON)
	var mu sync.Mutex
	var fakes []*fakePipeSession

	c := New(Config{
		StateDir:    `C:\State`,
		IdleTimeout: 60 * time.Millisecond,
	})
	c.tierBStarter = func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
		sp, fs := newFakePipeSession(residentArgs, env, false, func(cf NDJSONCallFrame, write func(string)) {
			write(fmt.Sprintf(`{"schemaVersion":1,"kind":"result","requestId":%q,"command":"exists","status":"done","verdict":"Done","exitCode":0}`+"\n", cf.RequestID))
		}, nil)
		mu.Lock()
		fakes = append(fakes, fs)
		mu.Unlock()
		return sp, nil
	}

	if _, err := c.RunWithCopy(context.Background(), copy, RunRequest{Verb: "exists", Args: []string{"exists", `C:\a`}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)

	mu.Lock()
	first := fakes[0]
	mu.Unlock()
	if !first.eofClosed.Load() || first.terminated.Load() {
		t.Fatalf("expected clean EOF idle shutdown (eof=%v, term=%v)", first.eofClosed.Load(), first.terminated.Load())
	}

	// Next call lazily starts a new session.
	if _, err := c.RunWithCopy(context.Background(), copy, RunRequest{Verb: "exists", Args: []string{"exists", `C:\a`}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	count := len(fakes)
	second := fakes[1]
	mu.Unlock()
	if count != 2 {
		t.Fatalf("expected 2nd child after idle expiry, got %d", count)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if !second.eofClosed.Load() {
		t.Fatalf("expected clean EOF on Close()")
	}
}

func TestTierB_InBandCancelGraceDefectAndForcedTerminate(t *testing.T) {
	copy := makeCopy(t, residentManifestJSON)

	// 1. Graceful cancel -> Stopped exit 16, session stays alive.
	var starts1 atomic.Int32
	c1 := New(Config{StateDir: `C:\State`, CancelGrace: 1 * time.Second})
	c1.tierBStarter = func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
		starts1.Add(1)
		sp, _ := newFakePipeSession(residentArgs, env, false, func(cf NDJSONCallFrame, write func(string)) {
			if cf.Argv[0] == "exists" {
				write(fmt.Sprintf(`{"schemaVersion":1,"kind":"result","requestId":%q,"command":"exists","status":"done","verdict":"Done","exitCode":0}`+"\n", cf.RequestID))
			}
		}, func(cancel NDJSONCancelFrame, write func(string)) {
			write(fmt.Sprintf(`{"schemaVersion":1,"kind":"result","requestId":%q,"command":"copy","status":"stopped","verdict":"Stopped","exitCode":16}`+"\n", cancel.RequestID))
		})
		return sp, nil
	}
	defer c1.Close()

	ctx1, cancel1 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel1()
	}()
	res1, err := c1.RunWithCopy(ctx1, copy, RunRequest{Verb: "copy", Args: []string{"copy", `C:\a`, `C:\b`}})
	if err != nil {
		t.Fatalf("graceful cancel error: %v", err)
	}
	if !res1.Stopped || res1.ForcedTermination || res1.Verdict != VerdictStopped || res1.ExitCode != 16 {
		t.Fatalf("unexpected graceful cancel result: %+v", res1)
	}
	// Session stays reused on next call.
	if _, err := c1.RunWithCopy(context.Background(), copy, RunRequest{Verb: "exists", Args: []string{"exists", `C:\a`}}); err != nil {
		t.Fatal(err)
	}
	if starts1.Load() != 1 {
		t.Fatalf("expected session reused after graceful cancel, got %d starts", starts1.Load())
	}

	// 2. Defect recorded before cancel outranks stop -> Failed exit 1.
	c2 := New(Config{StateDir: `C:\State`, CancelGrace: 1 * time.Second})
	c2.tierBStarter = func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
		sp, _ := newFakePipeSession(residentArgs, env, false, nil, func(cancel NDJSONCancelFrame, write func(string)) {
			write(fmt.Sprintf(`{"schemaVersion":1,"kind":"result","requestId":%q,"command":"copy","status":"defect","verdict":"Failed","exitCode":1,"reason":"defect"}`+"\n", cancel.RequestID))
		})
		return sp, nil
	}
	defer c2.Close()

	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel2()
	}()
	res2, err := c2.RunWithCopy(ctx2, copy, RunRequest{Verb: "copy", Args: []string{"copy", `C:\a`, `C:\b`}})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Stopped || res2.Verdict != VerdictFailed || res2.ExitCode != 1 {
		t.Fatalf("defect must outrank stop: %+v", res2)
	}

	// 3. Ignored cancel -> grace expires -> forced termination -> Stopped exit 16.
	var fake3 *fakePipeSession
	c3 := New(Config{StateDir: `C:\State`, CancelGrace: 80 * time.Millisecond})
	c3.tierBStarter = func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
		sp, fs := newFakePipeSession(residentArgs, env, true, nil, nil)
		fake3 = fs
		return sp, nil
	}
	defer c3.Close()

	ctx3, cancel3 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel3()
	}()
	res3, err := c3.RunWithCopy(ctx3, copy, RunRequest{Verb: "copy", Args: []string{"copy", `C:\a`, `C:\b`}})
	if err != nil {
		t.Fatal(err)
	}
	if !res3.Stopped || !res3.ForcedTermination || res3.Verdict != VerdictStopped || res3.ExitCode != 16 {
		t.Fatalf("unexpected forced cancel result: %+v", res3)
	}
	if fake3 == nil || !fake3.terminated.Load() {
		t.Fatalf("expected child terminated after grace")
	}
}

func TestTierB_AutoActivationAndTransparentDowngrade(t *testing.T) {
	residentCopy := makeCopy(t, residentManifestJSON)
	absentCopy := makeCopy(t, sampleManifestJSON)
	customCopy := makeCopy(t, customResidentManifestJSON)

	// 1. Custom ResidentVerb auto-activates.
	cCustom := New(Config{StateDir: `C:\State`, ResidentVerb: "session run"})
	var gotResidentArgs []string
	cCustom.tierBStarter = func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
		gotResidentArgs = residentArgs
		sp, _ := newFakePipeSession(residentArgs, env, false, func(cf NDJSONCallFrame, write func(string)) {
			write(fmt.Sprintf(`{"schemaVersion":1,"kind":"result","requestId":%q,"command":"exists","status":"done","verdict":"Done","exitCode":0}`+"\n", cf.RequestID))
		}, nil)
		return sp, nil
	}
	defer cCustom.Close()
	if !cCustom.SupportsTierB(customCopy) {
		t.Fatalf("expected SupportsTierB=true for custom ResidentVerb")
	}
	resCustom, err := cCustom.RunWithCopy(context.Background(), customCopy, RunRequest{Verb: "exists", Args: []string{"exists", `C:\a`}})
	if err != nil || resCustom.Transport != TransportTierB || !slices.Equal(gotResidentArgs, []string{"session", "run"}) {
		t.Fatalf("custom ResidentVerb failed: res=%+v args=%v err=%v", resCustom, gotResidentArgs, err)
	}

	// 2. Absent verb downgrades transparently to Tier A.
	cAbsent := New(Config{StateDir: `C:\State`})
	cAbsent.tierARunner = func(ctx context.Context, cfg Config, copy ResolvedCopy, req RunRequest) (*RunResult, error) {
		return &RunResult{Verb: req.Verb, Transport: TransportTierA, Verdict: VerdictDone}, nil
	}
	resAbs, err := cAbsent.RunWithCopy(context.Background(), absentCopy, RunRequest{Verb: "exists", Args: []string{"exists", `C:\a`}})
	if err != nil || resAbs.Transport != TransportTierA || !resAbs.DowngradedFromTierB || resAbs.TierBDowngradeCode != "resident-verb-absent" {
		t.Fatalf("absent verb downgrade failed: res=%+v err=%v", resAbs, err)
	}

	// 3. Pre-mutation start failure, crash, malformed NDJSON, and timeout downgrade to Tier A.
	downgradeCases := []struct {
		name     string
		wantCode string
		starter  func() sessionStarter
		timeout  time.Duration
	}{
		{
			name:     "start-failed",
			wantCode: "tier-b-start-failed",
			starter: func() sessionStarter {
				return func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
					return nil, errors.New("boom")
				}
			},
		},
		{
			name:     "crash-before-mutation",
			wantCode: "tier-b-crash",
			starter: func() sessionStarter {
				return func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
					var fs *fakePipeSession
					var sp *sessionProcess
					sp, fs = newFakePipeSession(residentArgs, env, false, func(cf NDJSONCallFrame, write func(string)) {
						_ = fs.outW.Close()
					}, nil)
					return sp, nil
				}
			},
		},
		{
			name:     "malformed-ndjson-before-mutation",
			wantCode: "tier-b-malformed-ndjson",
			starter: func() sessionStarter {
				return func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
					sp, _ := newFakePipeSession(residentArgs, env, false, func(cf NDJSONCallFrame, write func(string)) {
						write("{not json at all\n")
					}, nil)
					return sp, nil
				}
			},
		},
		{
			name:     "timeout-before-mutation",
			wantCode: "tier-b-timeout",
			timeout:  50 * time.Millisecond,
			starter: func() sessionStarter {
				return func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
					sp, _ := newFakePipeSession(residentArgs, env, true, nil, nil)
					return sp, nil
				}
			},
		},
	}

	for _, tc := range downgradeCases {
		t.Run(tc.name, func(t *testing.T) {
			var tierAHits atomic.Int32
			c := New(Config{StateDir: `C:\State`})
			c.tierBStarter = tc.starter()
			c.tierARunner = func(ctx context.Context, cfg Config, copy ResolvedCopy, req RunRequest) (*RunResult, error) {
				tierAHits.Add(1)
				return &RunResult{Verb: req.Verb, Transport: TransportTierA, Verdict: VerdictDone}, nil
			}
			defer c.Close()

			res, err := c.RunWithCopy(context.Background(), residentCopy, RunRequest{
				Verb:    "copy",
				Args:    []string{"copy", `C:\a`, `C:\b`},
				Timeout: tc.timeout,
			})
			if err != nil {
				t.Fatalf("expected transparent Tier A downgrade, got err=%v", err)
			}
			if tierAHits.Load() != 1 || res.Transport != TransportTierA || !res.DowngradedFromTierB || res.TierBDowngradeCode != tc.wantCode {
				t.Fatalf("unexpected downgrade: hits=%d res=%+v", tierAHits.Load(), res)
			}
		})
	}

	// 4. Post-mutation error on mutating op must NOT downgrade to Tier A.
	var postTierAHits atomic.Int32
	cPost := New(Config{StateDir: `C:\State`})
	cPost.tierBStarter = func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
		sp, _ := newFakePipeSession(residentArgs, env, false, func(cf NDJSONCallFrame, write func(string)) {
			write(fmt.Sprintf(`{"schemaVersion":1,"kind":"event","requestId":%q,"event":{"schemaVersion":1,"kind":"step","data":{"name":"copying"}}}`+"\n", cf.RequestID))
			write("corrupt-after-start\n")
		}, nil)
		return sp, nil
	}
	cPost.tierARunner = func(ctx context.Context, cfg Config, copy ResolvedCopy, req RunRequest) (*RunResult, error) {
		postTierAHits.Add(1)
		return &RunResult{Verb: req.Verb, Transport: TransportTierA, Verdict: VerdictDone}, nil
	}
	defer cPost.Close()
	resPost, err := cPost.RunWithCopy(context.Background(), residentCopy, RunRequest{Verb: "copy", Args: []string{"copy", `C:\a`, `C:\b`}})
	if err != nil || postTierAHits.Load() != 0 || resPost.Verdict != VerdictNotProven || resPost.Decision.AllowFallback {
		t.Fatalf("post-mutation error must not downgrade: hits=%d res=%+v err=%v", postTierAHits.Load(), resPost, err)
	}

	// 5. Structured operational failures stay on Tier B without downgrade or teardown.
	var opTierAHits atomic.Int32
	var opStarts atomic.Int32
	cOp := New(Config{StateDir: `C:\State`})
	cOp.tierBStarter = func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
		opStarts.Add(1)
		sp, _ := newFakePipeSession(residentArgs, env, false, func(cf NDJSONCallFrame, write func(string)) {
			switch cf.Argv[1] {
			case "busy":
				write(fmt.Sprintf(`{"schemaVersion":1,"kind":"result","requestId":%q,"command":"copy","status":"error","verdict":"Not proven","exitCode":2,"reason":"file-in-use"}`+"\n", cf.RequestID))
			case "missing":
				write(fmt.Sprintf(`{"schemaVersion":1,"kind":"result","requestId":%q,"command":"exists","status":"missing","verdict":"Not proven","exitCode":11,"reason":"target-missing"}`+"\n", cf.RequestID))
			default:
				write(fmt.Sprintf(`{"schemaVersion":1,"kind":"result","requestId":%q,"command":"vd info","status":"error","verdict":"Not proven","exitCode":24,"reason":"container-busy"}`+"\n", cf.RequestID))
			}
		}, nil)
		return sp, nil
	}
	cOp.tierARunner = func(ctx context.Context, cfg Config, copy ResolvedCopy, req RunRequest) (*RunResult, error) {
		opTierAHits.Add(1)
		return &RunResult{Verb: req.Verb, Transport: TransportTierA, Verdict: VerdictDone}, nil
	}
	defer cOp.Close()

	for _, target := range []string{"busy", "missing", "container"} {
		res, err := cOp.RunWithCopy(context.Background(), residentCopy, RunRequest{Verb: "copy", Args: []string{"copy", target}})
		if err != nil || res.Transport != TransportTierB || res.Decision.AllowFallback || !res.Decision.Operational {
			t.Fatalf("operational outcome %s wrongly triggered fallback: res=%+v err=%v", target, res, err)
		}
	}
	if opTierAHits.Load() != 0 || opStarts.Load() != 1 {
		t.Fatalf("operational outcomes must keep session alive without Tier A downgrade: hits=%d starts=%d", opTierAHits.Load(), opStarts.Load())
	}

	// 6. vd ShareDiskManagerState and SecretEnv route directly to Tier A.
	var routeHits atomic.Int32
	cRoute := New(Config{StateDir: `C:\State`})
	cRoute.tierARunner = func(ctx context.Context, cfg Config, copy ResolvedCopy, req RunRequest) (*RunResult, error) {
		routeHits.Add(1)
		return &RunResult{Verb: req.Verb, Transport: TransportTierA, Verdict: VerdictDone}, nil
	}
	cRoute.tierBStarter = func(exe string, residentArgs, env []string, workDir string) (*sessionProcess, error) {
		t.Fatalf("Tier B must not start for shared vd or SecretEnv calls")
		return nil, nil
	}
	resVD, err := cRoute.RunWithCopy(context.Background(), residentCopy, RunRequest{
		Verb:                  "vd info",
		Args:                  []string{"vd", "info", `C:\disk.fdd`},
		ShareDiskManagerState: true,
	})
	if err != nil || resVD.Transport != TransportTierA || resVD.TierBDowngradeCode != "tier-b-vd-shared" {
		t.Fatalf("vd shared routing failed: res=%+v err=%v", resVD, err)
	}
	resSec, err := cRoute.RunWithCopy(context.Background(), residentCopy, RunRequest{
		Verb:      "copy",
		Args:      []string{"copy", "pe:MY_PW"},
		SecretEnv: map[string]string{"MY_PW": "secret123"},
	})
	if err != nil || resSec.Transport != TransportTierA || resSec.TierBDowngradeCode != "tier-b-secret-env" {
		t.Fatalf("SecretEnv routing failed: res=%+v err=%v", resSec, err)
	}
	if routeHits.Load() != 2 {
		t.Fatalf("expected 2 direct Tier A routes, got %d", routeHits.Load())
	}
}
