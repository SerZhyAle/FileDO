//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filedo/fsx"
	"filedo/statedir"
)

// --- Fake MCP pool for readOnly guard exists(resolve=true) calls ---

func newXTGuardPool(t *testing.T, hosts []remoteHost, existsOverrides map[string]remoteExistsEntry, mcpCalls *atomic.Int32) *remoteMCPPool {
	t.Helper()
	hostMap := make(map[string]remoteHost, len(hosts))
	for _, h := range hosts {
		hostMap[strings.ToLower(h.Name)] = h
	}
	lowerExists := make(map[string]remoteExistsEntry, len(existsOverrides))
	for k, v := range existsOverrides {
		lowerExists[strings.ToLower(k)] = v
	}

	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		Lookup: func(name string) (remoteHost, error) {
			h, ok := hostMap[strings.ToLower(strings.TrimSpace(name))]
			if !ok {
				return remoteHost{}, fmt.Errorf("unknown remote computer %q", name)
			}
			return h, nil
		},
		Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
			c2sR, c2sW := io.Pipe()
			s2cR, s2cW := io.Pipe()
			done := make(chan struct{})
			proc := &remoteMCPProcess{
				stdin:  c2sW,
				stdout: s2cR,
				stderr: newRemoteStderrTail(remoteMCPErrorTailBytes),
				done:   done,
				kill: func() error {
					_ = c2sW.Close()
					_ = s2cR.Close()
					return nil
				},
			}
			go func() {
				defer func() {
					_ = s2cW.Close()
					close(done)
				}()
				reader := bufio.NewReader(c2sR)
				writeMsg := func(v interface{}) {
					b, _ := json.Marshal(v)
					_, _ = s2cW.Write(append(b, '\n'))
				}
				for {
					line, err := reader.ReadBytes('\n')
					if err != nil {
						return
					}
					line = bytes.TrimSpace(line)
					if len(line) == 0 {
						continue
					}
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
						Params struct {
							Name      string                     `json:"name"`
							Arguments map[string]json.RawMessage `json:"arguments"`
						} `json:"params"`
					}
					if json.Unmarshal(line, &req) != nil {
						continue
					}
					switch req.Method {
					case "initialize":
						writeMsg(map[string]interface{}{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"result": map[string]interface{}{
								"protocolVersion": remoteMCPHandshakeVersion,
								"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
								"serverInfo":      map[string]interface{}{"name": "filedo", "version": "2612271700"},
							},
						})
					case "notifications/initialized", "notifications/cancelled":
					case "ping":
						writeMsg(map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": map[string]interface{}{}})
					case "tools/list":
						writeMsg(map[string]interface{}{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"result": map[string]interface{}{
								"tools": []map[string]interface{}{{"name": "exists"}},
							},
						})
					case "tools/call":
						if mcpCalls != nil {
							mcpCalls.Add(1)
						}
						var queries []string
						_ = json.Unmarshal(req.Params.Arguments["paths"], &queries)
						entries := make([]remoteExistsEntry, 0, len(queries))
						for _, q := range queries {
							if ov, ok := lowerExists[strings.ToLower(q)]; ok {
								ov.Path = q
								entries = append(entries, ov)
								continue
							}
							info, serr := os.Lstat(q)
							if serr != nil {
								ex := false
								entries = append(entries, remoteExistsEntry{
									Path:   q,
									Exists: &ex,
									Kind:   "none",
								})
								continue
							}
							ex := true
							kind := "file"
							if info.IsDir() {
								kind = "folder"
							}
							entries = append(entries, remoteExistsEntry{
								Path:   q,
								Exists: &ex,
								Kind:   kind,
								Final:  q,
							})
						}
						rawEnv, _ := json.Marshal(map[string]interface{}{
							"command":  "exists",
							"exitCode": 0,
							"data": map[string]interface{}{
								"paths": entries,
							},
						})
						writeMsg(map[string]interface{}{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"result": map[string]interface{}{
								"content":           []map[string]interface{}{{"type": "text", "text": string(rawEnv)}},
								"structuredContent": json.RawMessage(rawEnv),
								"isError":           false,
							},
						})
					}
				}
			}()
			return proc, nil
		},
	})
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

// --- Local child `filedo _xfer` factories with optional fault injection ---

type xtProxyHooks struct {
	dropPutAfterBytes int64
	dropGetAfterBytes int64
	dropDeleteFile    bool
	tamperGetDoneSHA  bool
	onGetInit         func(host string, req xferGetInitReq)
	onDeleteFile      func(host string, req xferDeleteFileReq)
	opens             *atomic.Int32
}

func newXTXferFactory(t *testing.T, stateDirs map[string]string, hooks *xtProxyHooks) *remoteXferClientFactory {
	t.Helper()
	f := newRemoteXferClientFactory(remoteXferClientFactoryOptions{
		CloseGrace: 50 * time.Millisecond,
		Launch: func(_ context.Context, host remoteHost) (*remoteXferProcess, error) {
			if hooks != nil && hooks.opens != nil {
				hooks.opens.Add(1)
			}
			if filedoExe == "" {
				return nil, errors.New("filedoExe was not built by TestMain")
			}
			sd := stateDirs[strings.ToLower(host.Name)]
			if sd == "" {
				return nil, fmt.Errorf("missing state dir for test host %q", host.Name)
			}
			cmd := exec.Command(filedoExe, xferInternalWord)
			cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+sd)
			if hooks == nil || (hooks.dropPutAfterBytes <= 0 && hooks.dropGetAfterBytes <= 0 && !hooks.dropDeleteFile && !hooks.tamperGetDoneSHA && hooks.onGetInit == nil && hooks.onDeleteFile == nil) {
				return startRemoteXferCmd(cmd, nil, false)
			}
			return startXTProxiedChild(cmd, host.Name, hooks)
		},
	})
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func startXTProxiedChild(cmd *exec.Cmd, hostName string, hooks *xtProxyHooks) (*remoteXferProcess, error) {
	childStdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	childStdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = childStdin.Close()
		return nil, err
	}
	tail := newRemoteStderrTail(remoteMCPErrorTailBytes)
	cmd.Stderr = tail
	if err := cmd.Start(); err != nil {
		_ = childStdin.Close()
		_ = childStdout.Close()
		return nil, err
	}

	c2pR, c2pW := io.Pipe()
	p2cR, p2cW := io.Pipe()
	done := make(chan struct{})
	var closeOnce sync.Once
	killAll := func() error {
		closeOnce.Do(func() {
			_ = c2pW.Close()
			_ = c2pR.Close()
			_ = p2cW.Close()
			_ = p2cR.Close()
			_ = childStdin.Close()
			_ = childStdout.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		})
		return nil
	}
	proc := &remoteXferProcess{
		stdin:  c2pW,
		stdout: p2cR,
		stderr: tail,
		done:   done,
		kill:   killAll,
	}

	var mu sync.Mutex
	putBytes := int64(0)
	getBytes := int64(0)
	inPut := false
	inGet := false

	// Forward client -> child (inspecting PUT DATA, GET_INIT, DELETE_FILE).
	go func() {
		defer func() {
			_ = childStdin.Close()
		}()
		br := bufio.NewReaderSize(c2pR, defaultXferIOBufferSize)
		for {
			ft, payload, rerr := readXferFrame(br)
			if rerr != nil {
				return
			}
			mu.Lock()
			switch ft {
			case xferFramePutInit:
				inPut = true
				putBytes = 0
			case xferFramePutFinish:
				inPut = false
			case xferFrameGetInit:
				inGet = true
				getBytes = 0
				if hooks.onGetInit != nil {
					var req xferGetInitReq
					if json.Unmarshal(payload, &req) == nil {
						hooks.onGetInit(hostName, req)
					}
				}
			case xferFrameDeleteFile:
				var req xferDeleteFileReq
				if json.Unmarshal(payload, &req) == nil && hooks.onDeleteFile != nil {
					hooks.onDeleteFile(hostName, req)
				}
				if hooks.dropDeleteFile {
					mu.Unlock()
					_ = killAll()
					return
				}
			case xferFrameData:
				if inPut && hooks.dropPutAfterBytes > 0 {
					putBytes += int64(len(payload))
					if putBytes >= hooks.dropPutAfterBytes {
						// Forward up to the cutoff chunk first so the server
						// checkpoints before the transport drops.
						_ = writeXferFrame(childStdin, ft, payload)
						mu.Unlock()
						// Give the child a moment to fsync and write the sidecar.
						time.Sleep(150 * time.Millisecond)
						_ = killAll()
						return
					}
				}
			}
			mu.Unlock()
			if werr := writeXferFrame(childStdin, ft, payload); werr != nil {
				return
			}
		}
	}()

	// Forward child -> client (inspecting GET DATA and GET_DONE).
	go func() {
		defer func() {
			_ = p2cW.Close()
			waitErr := cmd.Wait()
			proc.setWaitErr(waitErr)
			close(done)
		}()
		br := bufio.NewReaderSize(childStdout, defaultXferIOBufferSize)
		for {
			ft, payload, rerr := readXferFrame(br)
			if rerr != nil {
				return
			}
			mu.Lock()
			switch ft {
			case xferFrameData:
				if inGet && hooks.dropGetAfterBytes > 0 {
					getBytes += int64(len(payload))
					if getBytes >= hooks.dropGetAfterBytes {
						_ = writeXferFrame(p2cW, ft, payload)
						mu.Unlock()
						// Allow the receiver to persist its checkpoint before drop.
						time.Sleep(150 * time.Millisecond)
						_ = killAll()
						return
					}
				}
			case xferFrameGetDone:
				inGet = false
				if hooks.tamperGetDoneSHA {
					var dr xferGetDoneResp
					if json.Unmarshal(payload, &dr) == nil {
						dr.SHA256 = strings.Repeat("f", 64)
						payload, _ = json.Marshal(dr)
					}
				}
			}
			mu.Unlock()
			if werr := writeXferFrame(p2cW, ft, payload); werr != nil {
				return
			}
		}
	}()

	return proc, nil
}

func xtSetDirAndFileTime(t *testing.T, root string, wantFileTime, wantDirTime time.Time) {
	t.Helper()
	var dirs []string
	if err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		return fsx.SetFileTimes(p, wantFileTime, wantFileTime)
	}); err != nil {
		t.Fatal(err)
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := fsx.SetFileTimes(dirs[i], wantDirTime, wantDirTime); err != nil {
			t.Fatal(err)
		}
	}
}

func xtAssertSameTree(t *testing.T, srcRoot, dstRoot string, wantFileTime, wantDirTime time.Time) {
	t.Helper()
	srcTree, err := listLocalXferTree(srcRoot)
	if err != nil {
		t.Fatalf("listLocalXferTree(src): %v", err)
	}
	dstTree, err := listLocalXferTree(dstRoot)
	if err != nil {
		t.Fatalf("listLocalXferTree(dst): %v", err)
	}
	if len(srcTree.Files) != len(dstTree.Files) {
		t.Fatalf("file count mismatch: src=%d dst=%d", len(srcTree.Files), len(dstTree.Files))
	}
	for i := range srcTree.Files {
		sf, df := srcTree.Files[i], dstTree.Files[i]
		if sf.RelPath != df.RelPath || sf.Size != df.Size {
			t.Fatalf("file entry mismatch at %d: src=%+v dst=%+v", i, sf, df)
		}
		sb, err := os.ReadFile(fsx.Under(srcRoot, sf.RelPath))
		if err != nil {
			t.Fatal(err)
		}
		db, err := os.ReadFile(fsx.Under(dstRoot, df.RelPath))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(sb, db) {
			t.Fatalf("bytes mismatch for %s", sf.RelPath)
		}
		info, err := os.Stat(fsx.Under(dstRoot, df.RelPath))
		if err != nil {
			t.Fatal(err)
		}
		if !fsx.ModTimeOf(info).Equal(wantFileTime) {
			t.Fatalf("file mtime mismatch for %s: got %v, want %v", df.RelPath, fsx.ModTimeOf(info), wantFileTime)
		}
		if _, err := os.Stat(fsx.PartialName(fsx.Under(dstRoot, df.RelPath))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("leftover partial exists for %s", df.RelPath)
		}
	}
	if len(srcTree.Dirs) != len(dstTree.Dirs) || len(srcTree.EmptyDirs) != len(dstTree.EmptyDirs) {
		t.Fatalf("dir mismatch: src=%v/%v dst=%v/%v", srcTree.Dirs, srcTree.EmptyDirs, dstTree.Dirs, dstTree.EmptyDirs)
	}
	for i := range srcTree.Dirs {
		if srcTree.Dirs[i].RelPath != dstTree.Dirs[i].RelPath || srcTree.Dirs[i].Empty != dstTree.Dirs[i].Empty {
			t.Fatalf("dir entry mismatch at %d: src=%+v dst=%+v", i, srcTree.Dirs[i], dstTree.Dirs[i])
		}
		info, err := os.Stat(fsx.Under(dstRoot, dstTree.Dirs[i].RelPath))
		if err != nil {
			t.Fatal(err)
		}
		if !fsx.ModTimeOf(info).Equal(wantDirTime) {
			t.Fatalf("dir mtime mismatch for %s: got %v, want %v", dstTree.Dirs[i].RelPath, fsx.ModTimeOf(info), wantDirTime)
		}
	}
	rootInfo, err := os.Stat(dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !fsx.ModTimeOf(rootInfo).Equal(wantDirTime) {
		t.Fatalf("root dir mtime mismatch: got %v, want %v", fsx.ModTimeOf(rootInfo), wantDirTime)
	}
}

func xtMakeSampleTree(t *testing.T, root string, wantFileTime, wantDirTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "підтека & (1)"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "порожня тека (empty)"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "empty.bin"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "привіт & test (1).bin"), makeDeterministicBytes(19_457, 7), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "підтека & (1)", "big 100% & файл (2).bin"), makeDeterministicBytes(maxXferDataChunk+220_000, 13), 0o644); err != nil {
		t.Fatal(err)
	}
	xtSetDirAndFileTime(t, root, wantFileTime, wantDirTime)
}

func TestCrossHostTransfer_AllDirectionsFilesAndFoldersUnicodeMtime(t *testing.T) {
	localState := t.TempDir()
	stateA := t.TempDir()
	stateB := t.TempDir()
	t.Setenv(statedir.EnvOverride, localState)

	hosts := []remoteHost{
		{Name: "BoxA", SSH: "box-a"},
		{Name: "BoxB", SSH: "box-b"},
	}
	pool := newXTGuardPool(t, hosts, nil, nil)
	xf := newXTXferFactory(t, map[string]string{"boxa": stateA, "boxb": stateB}, nil)

	wantFileTime := time.Date(2024, 5, 17, 11, 22, 33, 0, time.UTC)
	wantDirTime := time.Date(2023, 9, 8, 4, 5, 6, 0, time.UTC)

	directions := []struct {
		name     string
		fromHost string
		toHost   string
		wantHost string
	}{
		{"local_to_remote", "local", "BoxA", "BoxA"},
		{"remote_to_local", "BoxA", "local", "BoxA"},
		{"remoteA_to_remoteB", "BoxA", "BoxB", "BoxA->BoxB"},
	}

	for _, dir := range directions {
		t.Run(dir.name, func(t *testing.T) {
			work := t.TempDir()
			srcTree := filepath.Join(work, "джерело & src")
			dstParent := filepath.Join(work, "dst parent")
			xtMakeSampleTree(t, srcTree, wantFileTime, wantDirTime)

			ans, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
				Command:     "copy",
				FromHost:    dir.fromHost,
				ToHost:      dir.toHost,
				Sources:     []string{srcTree},
				Destination: dstParent,
				NoHistory:   true,
			}, nil)
			if err != nil {
				t.Fatalf("copy failed: err=%v ans=%+v", err, ans)
			}
			if ans.ExitCode != 0 || ans.Host != dir.wantHost || ans.Verdict != string(VerdictDone) {
				t.Fatalf("unexpected answer: %+v", ans)
			}
			xtAssertSameTree(t, srcTree, filepath.Join(dstParent, "джерело & src"), wantFileTime, wantDirTime)

			// Single file to exact `to` path with Unicode name and spaces.
			singleSrc := filepath.Join(work, "один файл (1).bin")
			singleData := makeDeterministicBytes(4096, 21)
			if err := os.WriteFile(singleSrc, singleData, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := fsx.SetFileTimes(singleSrc, wantFileTime, wantFileTime); err != nil {
				t.Fatal(err)
			}
			exactDst := filepath.Join(work, "точна назва & target.bin")
			ans2, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
				Command:   "copy",
				FromHost:  dir.fromHost,
				ToHost:    dir.toHost,
				Sources:   []string{singleSrc},
				To:        exactDst,
				NoHistory: true,
			}, nil)
			if err != nil || ans2.ExitCode != 0 {
				t.Fatalf("exact-to copy failed: err=%v ans=%+v", err, ans2)
			}
			got, err := os.ReadFile(exactDst)
			if err != nil || !bytes.Equal(got, singleData) {
				t.Fatalf("exact-to content mismatch: err=%v len=%d", err, len(got))
			}
			info, err := os.Stat(exactDst)
			if err != nil || !fsx.ModTimeOf(info).Equal(wantFileTime) {
				t.Fatalf("exact-to mtime mismatch: err=%v got=%v want=%v", err, fsx.ModTimeOf(info), wantFileTime)
			}
		})
	}
}

func TestCrossHostTransfer_ChecksumMismatchReplacePolicyAndDryRun(t *testing.T) {
	localState := t.TempDir()
	stateA := t.TempDir()
	stateB := t.TempDir()
	t.Setenv(statedir.EnvOverride, localState)

	hosts := []remoteHost{
		{Name: "BoxA", SSH: "box-a"},
		{Name: "BoxB", SSH: "box-b"},
	}
	pool := newXTGuardPool(t, hosts, nil, nil)
	xf := newXTXferFactory(t, map[string]string{"boxa": stateA, "boxb": stateB}, nil)
	wrongSHA := strings.Repeat("0", 64)

	for _, dir := range []struct{ name, from, to string }{
		{"local_to_remote", "local", "BoxA"},
		{"remote_to_local", "BoxA", "local"},
		{"remoteA_to_remoteB", "BoxA", "BoxB"},
	} {
		t.Run(dir.name, func(t *testing.T) {
			work := t.TempDir()
			src := filepath.Join(work, "src.bin")
			dst := filepath.Join(work, "dst.bin")
			srcData := []byte("fresh verified payload")
			oldData := []byte("keep original target")
			if err := os.WriteFile(src, srcData, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, oldData, 0o644); err != nil {
				t.Fatal(err)
			}

			// replace=false refuses before writing.
			ansNoRep, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
				Command:   "copy",
				FromHost:  dir.from,
				ToHost:    dir.to,
				Sources:   []string{src},
				To:        dst,
				Replace:   false,
				NoHistory: true,
			}, nil)
			if err == nil || ansNoRep.ExitCode != 10 || ansNoRep.Reason != reasonNeedsConfirmation {
				t.Fatalf("expected replace refusal exit 10, got err=%v ans=%+v", err, ansNoRep)
			}

			// dry-run with replace=true returns planned and leaves oldData intact.
			ansDry, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
				Command:   "copy",
				FromHost:  dir.from,
				ToHost:    dir.to,
				Sources:   []string{src},
				To:        dst,
				Replace:   true,
				DryRun:    true,
				NoHistory: true,
			}, nil)
			if err != nil || ansDry.ExitCode != 0 {
				t.Fatalf("dry-run failed: err=%v ans=%+v", err, ansDry)
			}
			dryRows := ansDry.Data["files"].([]mapFromResult)
			if len(dryRows) != 1 || dryRows[0].Status != "planned" {
				t.Fatalf("unexpected dry-run rows: %+v", dryRows)
			}
			gotOld, _ := os.ReadFile(dst)
			if !bytes.Equal(gotOld, oldData) {
				t.Fatalf("dry-run modified destination: got %q", gotOld)
			}

			// Wrong expectSha256 refuses commit even with replace=true, leaving oldData intact.
			ansMis, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
				Command:      "copy_batch",
				FromHost:     dir.from,
				ToHost:       dir.to,
				Items:        []mapFromRow{{Src: src, Dst: dst, ExpectSha256: wrongSHA}},
				Replace:      true,
				VerifySha256: true,
				NoHistory:    true,
			}, nil)
			if err == nil || ansMis.ExitCode != 14 || ansMis.Reason != reasonVerifyMismatch {
				t.Fatalf("expected checksum mismatch exit 14, got err=%v ans=%+v", err, ansMis)
			}
			gotAfterMis, _ := os.ReadFile(dst)
			if !bytes.Equal(gotAfterMis, oldData) {
				t.Fatalf("mismatch modified existing target: got %q", gotAfterMis)
			}
			if _, serr := os.Stat(fsx.PartialName(dst)); !errors.Is(serr, os.ErrNotExist) {
				t.Fatalf("leftover partial after mismatch: %v", serr)
			}

			// replace=true with matching content commits atomically.
			ansOk, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
				Command:   "copy",
				FromHost:  dir.from,
				ToHost:    dir.to,
				Sources:   []string{src},
				To:        dst,
				Replace:   true,
				NoHistory: true,
			}, nil)
			if err != nil || ansOk.ExitCode != 0 {
				t.Fatalf("replace=true copy failed: err=%v ans=%+v", err, ansOk)
			}
			gotNew, _ := os.ReadFile(dst)
			if !bytes.Equal(gotNew, srcData) {
				t.Fatalf("replace=true bytes mismatch: got %q", gotNew)
			}
		})
	}

	// Tampered GET_DONE SHA-256 on remote->local must refuse commit.
	tamperXF := newXTXferFactory(t, map[string]string{"boxa": stateA}, &xtProxyHooks{tamperGetDoneSHA: true})
	work := t.TempDir()
	src := filepath.Join(work, "src.bin")
	dst := filepath.Join(work, "dst.bin")
	if err := os.WriteFile(src, []byte("tampered wire digest"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansTamper, err := runCrossHostTransfer(context.Background(), pool, tamperXF, crossHostTransferRequest{
		Command:   "copy",
		FromHost:  "BoxA",
		ToHost:    "local",
		Sources:   []string{src},
		To:        dst,
		NoHistory: true,
	}, nil)
	if err == nil || ansTamper.ExitCode != 14 || ansTamper.Reason != reasonVerifyMismatch {
		t.Fatalf("expected GET_DONE tamper refusal exit 14, got err=%v ans=%+v", err, ansTamper)
	}
	if _, serr := os.Stat(dst); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("tampered download created final file: %v", serr)
	}
}

func TestCrossHostTransfer_InterruptResumeAllDirections(t *testing.T) {
	t.Setenv("FILEDO_COPY_RESUME_MIN_BYTES", "100000")
	t.Setenv("FILEDO_COPY_RESUME_CHUNK_BYTES", "65536")

	wantTime := time.Date(2025, 1, 12, 8, 30, 0, 0, time.UTC)
	payload := makeDeterministicBytes(300_000, 42)
	wantSHA := sha256Hex(payload)

	hosts := []remoteHost{
		{Name: "BoxA", SSH: "box-a"},
		{Name: "BoxB", SSH: "box-b"},
	}
	pool := newXTGuardPool(t, hosts, nil, nil)

	// 1. local -> remote interrupt & resume.
	t.Run("local_to_remote", func(t *testing.T) {
		localState := t.TempDir()
		stateA := t.TempDir()
		t.Setenv(statedir.EnvOverride, localState)
		work := t.TempDir()
		src := filepath.Join(work, "src.bin")
		dst := filepath.Join(work, "dst.bin")
		if err := os.WriteFile(src, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := fsx.SetFileTimes(src, wantTime, wantTime); err != nil {
			t.Fatal(err)
		}

		dropXF := newXTXferFactory(t, map[string]string{"boxa": stateA}, &xtProxyHooks{dropPutAfterBytes: 131_072})
		ansDrop, err := runCrossHostTransfer(context.Background(), pool, dropXF, crossHostTransferRequest{
			Command:    "copy",
			FromHost:   "local",
			ToHost:     "BoxA",
			Sources:    []string{src},
			To:         dst,
			ChunkBytes: 65_536,
			NoHistory:  true,
		}, nil)
		if err == nil || ansDrop.ExitCode != 15 || ansDrop.Data["retried"] != false {
			t.Fatalf("expected exit 15 retried=false on drop, got err=%v ans=%+v", err, ansDrop)
		}
		if _, serr := os.Stat(dst); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("final file must not exist after drop: %v", serr)
		}
		pinfo, perr := os.Stat(fsx.PartialName(dst))
		if perr != nil || pinfo.Size() < 65_536 {
			t.Fatalf("expected partial file after drop: info=%v err=%v", pinfo, perr)
		}

		resumeXF := newXTXferFactory(t, map[string]string{"boxa": stateA}, nil)
		ansOK, err := runCrossHostTransfer(context.Background(), pool, resumeXF, crossHostTransferRequest{
			Command:    "copy",
			FromHost:   "local",
			ToHost:     "BoxA",
			Sources:    []string{src},
			To:         dst,
			ChunkBytes: 65_536,
			NoHistory:  true,
		}, nil)
		if err != nil || ansOK.ExitCode != 0 {
			t.Fatalf("resume failed: err=%v ans=%+v", err, ansOK)
		}
		if ansOK.Numbers["resumedFiles"] != 1 {
			t.Fatalf("expected resumedFiles=1, got %+v", ansOK.Numbers)
		}
		got, _ := os.ReadFile(dst)
		if !bytes.Equal(got, payload) || sha256Hex(got) != wantSHA {
			t.Fatalf("resumed bytes mismatch")
		}
		if _, serr := os.Stat(fsx.PartialName(dst)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("partial must be removed after resume commit: %v", serr)
		}
	})

	// 2. remote -> local interrupt & resume.
	t.Run("remote_to_local", func(t *testing.T) {
		localState := t.TempDir()
		stateA := t.TempDir()
		t.Setenv(statedir.EnvOverride, localState)
		work := t.TempDir()
		src := filepath.Join(work, "src.bin")
		dst := filepath.Join(work, "dst.bin")
		if err := os.WriteFile(src, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := fsx.SetFileTimes(src, wantTime, wantTime); err != nil {
			t.Fatal(err)
		}

		dropXF := newXTXferFactory(t, map[string]string{"boxa": stateA}, &xtProxyHooks{dropGetAfterBytes: 131_072})
		ansDrop, err := runCrossHostTransfer(context.Background(), pool, dropXF, crossHostTransferRequest{
			Command:    "copy",
			FromHost:   "BoxA",
			ToHost:     "local",
			Sources:    []string{src},
			To:         dst,
			ChunkBytes: 65_536,
			NoHistory:  true,
		}, nil)
		if err == nil || ansDrop.ExitCode != 15 || ansDrop.Data["retried"] != false {
			t.Fatalf("expected exit 15 retried=false on GET drop, got err=%v ans=%+v", err, ansDrop)
		}
		if _, serr := os.Stat(dst); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("final file must not exist after GET drop: %v", serr)
		}
		pinfo, perr := os.Stat(fsx.PartialName(dst))
		if perr != nil || pinfo.Size() < 65_536 {
			t.Fatalf("expected local partial file after GET drop: info=%v err=%v", pinfo, perr)
		}

		var gotOffset int64 = -1
		resumeXF := newXTXferFactory(t, map[string]string{"boxa": stateA}, &xtProxyHooks{
			onGetInit: func(_ string, req xferGetInitReq) {
				gotOffset = req.Offset
			},
		})
		ansOK, err := runCrossHostTransfer(context.Background(), pool, resumeXF, crossHostTransferRequest{
			Command:    "copy",
			FromHost:   "BoxA",
			ToHost:     "local",
			Sources:    []string{src},
			To:         dst,
			ChunkBytes: 65_536,
			NoHistory:  true,
		}, nil)
		if err != nil || ansOK.ExitCode != 0 {
			t.Fatalf("GET resume failed: err=%v ans=%+v", err, ansOK)
		}
		if gotOffset < 65_536 || ansOK.Numbers["resumedFiles"] != 1 {
			t.Fatalf("expected resume from checkpoint offset >= 65536, got offset=%d nums=%+v", gotOffset, ansOK.Numbers)
		}
		got, _ := os.ReadFile(dst)
		if !bytes.Equal(got, payload) {
			t.Fatalf("resumed local bytes mismatch")
		}
		info, _ := os.Stat(dst)
		if !fsx.ModTimeOf(info).Equal(wantTime) {
			t.Fatalf("resumed local mtime mismatch: got %v want %v", fsx.ModTimeOf(info), wantTime)
		}
	})

	// 3. remoteA -> remoteB interrupt & resume.
	t.Run("remoteA_to_remoteB", func(t *testing.T) {
		localState := t.TempDir()
		stateA := t.TempDir()
		stateB := t.TempDir()
		t.Setenv(statedir.EnvOverride, localState)
		work := t.TempDir()
		src := filepath.Join(work, "src.bin")
		dst := filepath.Join(work, "dst.bin")
		if err := os.WriteFile(src, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := fsx.SetFileTimes(src, wantTime, wantTime); err != nil {
			t.Fatal(err)
		}

		dropXF := newXTXferFactory(t, map[string]string{"boxa": stateA, "boxb": stateB}, &xtProxyHooks{dropPutAfterBytes: 131_072})
		ansDrop, err := runCrossHostTransfer(context.Background(), pool, dropXF, crossHostTransferRequest{
			Command:    "copy",
			FromHost:   "BoxA",
			ToHost:     "BoxB",
			Sources:    []string{src},
			To:         dst,
			ChunkBytes: 65_536,
			NoHistory:  true,
		}, nil)
		if err == nil || ansDrop.ExitCode != 15 || ansDrop.Data["retried"] != false {
			t.Fatalf("expected exit 15 retried=false on relay drop, got err=%v ans=%+v", err, ansDrop)
		}
		if _, serr := os.Stat(dst); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("final file must not exist after relay drop: %v", serr)
		}

		var resumedGetOffset int64 = -1
		var mu sync.Mutex
		resumeXF := newXTXferFactory(t, map[string]string{"boxa": stateA, "boxb": stateB}, &xtProxyHooks{
			onGetInit: func(host string, req xferGetInitReq) {
				if host == "BoxA" && req.Offset > 0 {
					mu.Lock()
					resumedGetOffset = req.Offset
					mu.Unlock()
				}
			},
		})
		ansOK, err := runCrossHostTransfer(context.Background(), pool, resumeXF, crossHostTransferRequest{
			Command:    "copy",
			FromHost:   "BoxA",
			ToHost:     "BoxB",
			Sources:    []string{src},
			To:         dst,
			ChunkBytes: 65_536,
			NoHistory:  true,
		}, nil)
		if err != nil || ansOK.ExitCode != 0 {
			t.Fatalf("relay resume failed: err=%v ans=%+v", err, ansOK)
		}
		mu.Lock()
		gotOff := resumedGetOffset
		mu.Unlock()
		if gotOff < 65_536 || ansOK.Numbers["resumedFiles"] != 1 {
			t.Fatalf("expected relay resume offset >= 65536, got offset=%d nums=%+v", gotOff, ansOK.Numbers)
		}
		got, _ := os.ReadFile(dst)
		if !bytes.Equal(got, payload) {
			t.Fatalf("relay resumed bytes mismatch")
		}
	})
}

func TestCrossHostTransfer_BatchCreateParentsAndProgressTicks(t *testing.T) {
	localState := t.TempDir()
	stateA := t.TempDir()
	t.Setenv(statedir.EnvOverride, localState)

	origInterval := crossHostProgressInterval
	crossHostProgressInterval = 0
	t.Cleanup(func() { crossHostProgressInterval = origInterval })

	work := t.TempDir()
	f1 := filepath.Join(work, "a.bin")
	f2 := filepath.Join(work, "b.bin")
	d1 := makeDeterministicBytes(260_000, 1)
	d2 := makeDeterministicBytes(180_000, 2)
	if err := os.WriteFile(f1, d1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, d2, 0o644); err != nil {
		t.Fatal(err)
	}
	dst1 := filepath.Join(work, "nested", "one", "a.bin")
	dst2 := filepath.Join(work, "nested", "two", "b.bin")

	pool := newXTGuardPool(t, []remoteHost{{Name: "BoxA", SSH: "box-a"}}, nil, nil)
	xf := newXTXferFactory(t, map[string]string{"boxa": stateA}, nil)

	type tick struct {
		doneItems, totalItems, doneBytes, totalBytes int64
	}
	var ticks []tick
	ans, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
		Command:       "copy_batch",
		FromHost:      "local",
		ToHost:        "BoxA",
		CreateParents: true,
		VerifySha256:  true,
		ChunkBytes:    65_536,
		Items: []mapFromRow{
			{Src: f1, Dst: dst1, ExpectSha256: sha256Hex(d1)},
			{Src: f2, Dst: dst2, ExpectSha256: sha256Hex(d2)},
		},
		NoHistory: true,
	}, func(doneItems, totalItems, doneBytes, totalBytes int64, _ string) {
		ticks = append(ticks, tick{doneItems, totalItems, doneBytes, totalBytes})
	})
	if err != nil || ans.ExitCode != 0 {
		t.Fatalf("copy_batch failed: err=%v ans=%+v", err, ans)
	}
	if len(ticks) < 4 {
		t.Fatalf("expected >= 4 monotonic progress ticks, got %d: %+v", len(ticks), ticks)
	}
	for i := 1; i < len(ticks); i++ {
		if ticks[i].doneItems < ticks[i-1].doneItems || ticks[i].doneBytes < ticks[i-1].doneBytes {
			t.Fatalf("non-monotonic progress tick at %d: %+v -> %+v", i, ticks[i-1], ticks[i])
		}
	}
	last := ticks[len(ticks)-1]
	wantTotal := int64(len(d1) + len(d2))
	if last.doneItems != 2 || last.totalItems != 2 || last.doneBytes != wantTotal || last.totalBytes != wantTotal {
		t.Fatalf("unexpected final progress tick: %+v (want total %d)", last, wantTotal)
	}

	// move_batch with invalid expectSha256 and duplicate dst are refused pre-flight.
	ansBad, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
		Command:  "move_batch",
		FromHost: "local",
		ToHost:   "BoxA",
		Yes:      true,
		Items: []mapFromRow{
			{Src: f1, Dst: dst1, ExpectSha256: "not-hex"},
		},
		NoHistory: true,
	}, nil)
	if err == nil || ansBad.ExitCode != 10 {
		t.Fatalf("expected invalid expectSha256 refusal exit 10, got err=%v ans=%+v", err, ansBad)
	}
	ansDup, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
		Command:  "copy_batch",
		FromHost: "local",
		ToHost:   "BoxA",
		Items: []mapFromRow{
			{Src: f1, Dst: dst1},
			{Src: f2, Dst: dst1},
		},
		NoHistory: true,
	}, nil)
	if err == nil || ansDup.ExitCode != 10 {
		t.Fatalf("expected duplicate dst refusal exit 10, got err=%v ans=%+v", err, ansDup)
	}
}

func TestCrossHostTransfer_ReadOnlyGuardsAndAndroidRefusal(t *testing.T) {
	localState := t.TempDir()
	stateA := t.TempDir()
	stateB := t.TempDir()
	t.Setenv(statedir.EnvOverride, localState)

	work := t.TempDir()
	roDir := filepath.Join(work, "Locked")
	roFile := filepath.Join(roDir, "keep.txt")
	writableDir := filepath.Join(work, "Writable")
	if err := os.MkdirAll(roDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(writableDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(roFile, []byte("read-only source data"), 0o644); err != nil {
		t.Fatal(err)
	}
	localSrc := filepath.Join(work, "local.txt")
	if err := os.WriteFile(localSrc, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	hosts := []remoteHost{
		{Name: "BoxA", SSH: "box-a", ReadOnly: []string{roDir}},
		{Name: "BoxB", SSH: "box-b"},
		{Name: "Phone", Kind: remoteHostKindAndroid, Serial: "EMULATOR-1"},
	}
	pool := newXTGuardPool(t, hosts, nil, nil)
	var xferOpens atomic.Int32
	xf := newXTXferFactory(t, map[string]string{"boxa": stateA, "boxb": stateB}, &xtProxyHooks{opens: &xferOpens})

	// Destination readOnly refused unconditionally on copy, move, copy_batch, move_batch.
	refusalCases := []crossHostTransferRequest{
		{Command: "copy", FromHost: "local", ToHost: "BoxA", Sources: []string{localSrc}, Destination: roDir, Replace: true, DryRun: true, NoHistory: true},
		{Command: "copy", FromHost: "local", ToHost: "BoxA", Sources: []string{localSrc}, To: filepath.Join(roDir, "new.txt"), Replace: true, NoHistory: true},
		{Command: "copy", FromHost: "local", ToHost: "BoxA", Sources: []string{roDir}, Destination: work, Replace: true, NoHistory: true},
		{Command: "move", FromHost: "local", ToHost: "BoxA", Sources: []string{localSrc}, Destination: roDir, Yes: true, Replace: true, NoHistory: true},
		{Command: "copy_batch", FromHost: "local", ToHost: "BoxA", Items: []mapFromRow{{Src: localSrc, Dst: filepath.Join(roDir, "b.txt")}}, Replace: true, NoHistory: true},
		{Command: "move_batch", FromHost: "local", ToHost: "BoxA", Items: []mapFromRow{{Src: localSrc, Dst: filepath.Join(roDir, "b.txt")}}, Yes: true, Replace: true, NoHistory: true},
		// Source readOnly refused on move and move_batch (at-or-under and parent-contains).
		{Command: "move", FromHost: "BoxA", ToHost: "local", Sources: []string{roFile}, Destination: writableDir, Yes: true, NoHistory: true},
		{Command: "move", FromHost: "BoxA", ToHost: "local", Sources: []string{work}, Destination: filepath.Join(t.TempDir(), "out"), Yes: true, DryRun: true, NoHistory: true},
		{Command: "move_batch", FromHost: "BoxA", ToHost: "BoxB", Items: []mapFromRow{{Src: roFile, Dst: filepath.Join(writableDir, "b.txt")}}, Yes: true, NoHistory: true},
	}
	for i, req := range refusalCases {
		ans, err := runCrossHostTransfer(context.Background(), pool, xf, req, nil)
		if err == nil || ans.ExitCode != 10 || ans.Reason != reasonRemoteReadOnly {
			t.Fatalf("case %d (%s): expected exit 10 reason=%q, got err=%v ans=%+v", i, req.Command, reasonRemoteReadOnly, err, ans)
		}
	}
	if xferOpens.Load() != 0 {
		t.Fatalf("readOnly refusals must open 0 _xfer connections, got %d", xferOpens.Load())
	}

	// Copy FROM readOnly folder to writable local destination MUST be allowed.
	ansCopyRO, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
		Command:     "copy",
		FromHost:    "BoxA",
		ToHost:      "local",
		Sources:     []string{roFile},
		Destination: writableDir,
		NoHistory:   true,
	}, nil)
	if err != nil || ansCopyRO.ExitCode != 0 {
		t.Fatalf("copy FROM readOnly should succeed, got err=%v ans=%+v", err, ansCopyRO)
	}
	gotRO, _ := os.ReadFile(filepath.Join(writableDir, "keep.txt"))
	if string(gotRO) != "read-only source data" {
		t.Fatalf("unexpected copied data from readOnly: %q", gotRO)
	}

	// Android hosts refused with exit 10 pointing to --host.
	for _, bad := range []struct{ from, to string }{
		{"Phone", "local"},
		{"local", "Phone"},
		{"adb:SERIAL123", "local"},
		{"local", "adb"},
	} {
		ans, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
			Command:   "copy",
			FromHost:  bad.from,
			ToHost:    bad.to,
			Sources:   []string{localSrc},
			To:        filepath.Join(writableDir, "x.txt"),
			NoHistory: true,
		}, nil)
		if err == nil || ans.ExitCode != 10 || !strings.Contains(ans.Message, "--host") {
			t.Fatalf("expected Android exit 10 pointing to --host for %v->%v, got err=%v ans=%+v", bad.from, bad.to, err, ans)
		}
	}

	// Local->local and same-remote->same-remote refused with exit 10.
	for _, same := range []struct{ from, to string }{
		{"local", "local"},
		{"", ""},
		{"BoxB", "BoxB"},
	} {
		ans, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
			Command:   "copy",
			FromHost:  same.from,
			ToHost:    same.to,
			Sources:   []string{localSrc},
			To:        filepath.Join(writableDir, "same.txt"),
			NoHistory: true,
		}, nil)
		if err == nil || ans.ExitCode != 10 {
			t.Fatalf("expected same-endpoint exit 10 for %v->%v, got err=%v ans=%+v", same.from, same.to, err, ans)
		}
	}
}

func TestCrossHostTransfer_MoveConfirmDeleteAfterVerifyAndUnknownDrops(t *testing.T) {
	localState := t.TempDir()
	stateA := t.TempDir()
	stateB := t.TempDir()
	t.Setenv(statedir.EnvOverride, localState)

	pool := newXTGuardPool(t, []remoteHost{
		{Name: "BoxA", SSH: "box-a"},
		{Name: "BoxB", SSH: "box-b"},
	}, nil, nil)

	// 1. Move without yes refused with 0 _xfer opens and source intact.
	var opens atomic.Int32
	xfCount := newXTXferFactory(t, map[string]string{"boxa": stateA, "boxb": stateB}, &xtProxyHooks{opens: &opens})
	work := t.TempDir()
	src := filepath.Join(work, "move_me.bin")
	dst := filepath.Join(work, "moved.bin")
	data := []byte("important payload to move")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	ansNoYes, err := runCrossHostTransfer(context.Background(), pool, xfCount, crossHostTransferRequest{
		Command:   "move",
		FromHost:  "BoxA",
		ToHost:    "local",
		Sources:   []string{src},
		To:        dst,
		NoHistory: true,
	}, nil)
	if err == nil || ansNoYes.ExitCode != 10 || ansNoYes.Reason != reasonNeedsConfirmation || ansNoYes.Next == nil || ansNoYes.Next.AllowOption != "yes" {
		t.Fatalf("expected move needs-confirmation exit 10, got err=%v ans=%+v", err, ansNoYes)
	}
	if opens.Load() != 0 {
		t.Fatalf("move without yes must open 0 _xfer connections, got %d", opens.Load())
	}

	// 2. move_batch with wrong expectSha256 leaves source intact.
	ansBadSHA, err := runCrossHostTransfer(context.Background(), pool, xfCount, crossHostTransferRequest{
		Command:      "move_batch",
		FromHost:     "BoxA",
		ToHost:       "local",
		Yes:          true,
		VerifySha256: true,
		Items:        []mapFromRow{{Src: src, Dst: dst, ExpectSha256: strings.Repeat("a", 64)}},
		NoHistory:    true,
	}, nil)
	if err == nil || ansBadSHA.ExitCode != 14 {
		t.Fatalf("expected move_batch mismatch exit 14, got err=%v ans=%+v", err, ansBadSHA)
	}
	if _, serr := os.Stat(src); serr != nil {
		t.Fatalf("source must remain intact after failed move_batch: %v", serr)
	}

	// 3. Valid folder move with yes moves files + empty dir and deletes emptied source tree.
	srcTree := filepath.Join(work, "tree src")
	dstParent := filepath.Join(work, "tree dst")
	wantFileTime := time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC)
	wantDirTime := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	xtMakeSampleTree(t, srcTree, wantFileTime, wantDirTime)
	ansMoveTree, err := runCrossHostTransfer(context.Background(), pool, xfCount, crossHostTransferRequest{
		Command:     "move",
		FromHost:    "BoxA",
		ToHost:      "BoxB",
		Sources:     []string{srcTree},
		Destination: dstParent,
		Yes:         true,
		NoHistory:   true,
	}, nil)
	if err != nil || ansMoveTree.ExitCode != 0 {
		t.Fatalf("folder move failed: err=%v ans=%+v", err, ansMoveTree)
	}
	if _, serr := os.Stat(srcTree); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("source folder should be removed after verified move, got: %v", serr)
	}
	if _, serr := os.Stat(filepath.Join(dstParent, "tree src", "порожня тека (empty)")); serr != nil {
		t.Fatalf("empty subfolder missing at destination: %v", serr)
	}

	// 4. Ambiguous commit (drop after PUT_FINISH) emits unknown/15/retried:false and preserves source.
	dropCommitXF := newRemoteXferClientFactory(remoteXferClientFactoryOptions{
		CloseGrace: 50 * time.Millisecond,
		Launch: func(_ context.Context, _ remoteHost) (*remoteXferProcess, error) {
			return startXTDropAfterCommitProcess(), nil
		},
	})
	t.Cleanup(func() { _ = dropCommitXF.Close() })
	ansAmb, err := runCrossHostTransfer(context.Background(), pool, dropCommitXF, crossHostTransferRequest{
		Command:   "move",
		FromHost:  "local",
		ToHost:    "BoxB",
		Sources:   []string{src},
		To:        filepath.Join(work, "amb.bin"),
		Yes:       true,
		NoHistory: true,
	}, nil)
	if err == nil || ansAmb.ExitCode != 15 || ansAmb.Status != remoteUnknownDropStatus || ansAmb.Data["retried"] != false || ansAmb.Data["remoteState"] != remoteStateUnknown {
		t.Fatalf("expected unknown/15/retried:false on ambiguous commit, got err=%v ans=%+v", err, ansAmb)
	}
	if _, serr := os.Stat(src); serr != nil {
		t.Fatalf("source must remain intact on ambiguous commit: %v", serr)
	}

	// 5. Post-commit DELETE_FILE drop emits unknown/15/retried:false/remoteState:"unknown".
	dropDelXF := newXTXferFactory(t, map[string]string{"boxa": stateA}, &xtProxyHooks{dropDeleteFile: true})
	delSrc := filepath.Join(work, "del_drop_src.bin")
	delDst := filepath.Join(work, "del_drop_dst.bin")
	if err := os.WriteFile(delSrc, data, 0o644); err != nil {
		t.Fatal(err)
	}
	ansDelDrop, err := runCrossHostTransfer(context.Background(), pool, dropDelXF, crossHostTransferRequest{
		Command:   "move",
		FromHost:  "BoxA",
		ToHost:    "local",
		Sources:   []string{delSrc},
		To:        delDst,
		Yes:       true,
		NoHistory: true,
	}, nil)
	if err == nil || ansDelDrop.ExitCode != 15 || ansDelDrop.Status != remoteUnknownDropStatus || ansDelDrop.Data["retried"] != false || ansDelDrop.Data["remoteState"] != remoteStateUnknown {
		t.Fatalf("expected unknown/15/retried:false on post-commit delete drop, got err=%v ans=%+v", err, ansDelDrop)
	}
	gotDelDst, _ := os.ReadFile(delDst)
	if !bytes.Equal(gotDelDst, data) {
		t.Fatalf("destination must hold verified committed bytes after delete drop")
	}
}

func startXTDropAfterCommitProcess() *remoteXferProcess {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	done := make(chan struct{})
	proc := &remoteXferProcess{
		stdin:  c2sW,
		stdout: s2cR,
		stderr: newRemoteStderrTail(remoteMCPErrorTailBytes),
		done:   done,
		kill: func() error {
			_ = c2sW.Close()
			_ = s2cR.Close()
			return nil
		},
	}
	go func() {
		defer func() {
			_ = s2cW.Close()
			close(done)
		}()
		ft, _, err := readXferFrame(c2sR)
		if err != nil || ft != xferFrameHello {
			proc.setWaitErr(fmt.Errorf("expected HELLO, got 0x%02x err=%v", ft, err))
			return
		}
		if err := writeXferJSON(s2cW, xferFrameHelloOK, xferHelloOKResp{
			ProtocolVersion: xferProtocolVersion,
			Version:         "2612271700",
			MaxChunkBytes:   maxXferDataChunk,
		}); err != nil {
			proc.setWaitErr(err)
			return
		}
		for {
			ft, payload, err := readXferFrame(c2sR)
			if err != nil {
				proc.setWaitErr(err)
				return
			}
			switch ft {
			case xferFrameStat:
				var req xferStatReq
				_ = json.Unmarshal(payload, &req)
				if err := writeXferJSON(s2cW, xferFrameStatResp, xferStatResp{
					Path:   req.Path,
					Exists: false,
				}); err != nil {
					proc.setWaitErr(err)
					return
				}
			case xferFramePutInit:
				var req xferPutInitReq
				if err := json.Unmarshal(payload, &req); err != nil {
					proc.setWaitErr(err)
					return
				}
				pf, err := fsx.CreatePartial(req.Path)
				if err != nil {
					proc.setWaitErr(err)
					return
				}
				if err := writeXferJSON(s2cW, xferFramePutAck, xferPutAckResp{ResumeOffset: 0}); err != nil {
					pf.Abort()
					proc.setWaitErr(err)
					return
				}
				for {
					pft, data, perr := readXferFrame(c2sR)
					if perr != nil {
						pf.Abort()
						proc.setWaitErr(perr)
						return
					}
					if pft == xferFrameData {
						if err := writeAll(pf.File, data); err != nil {
							pf.Abort()
							proc.setWaitErr(err)
							return
						}
						continue
					}
					if pft == xferFramePutFinish {
						partial := pf.PartialPath()
						if err := pf.CloseKeep(); err != nil {
							_ = os.Remove(partial)
							proc.setWaitErr(err)
							return
						}
						if req.Replace {
							_ = fsx.RenameReplace(partial, req.Path)
						} else {
							_ = fsx.RenameNoReplace(partial, req.Path)
						}
						proc.setWaitErr(errors.New("exit status 99"))
						return
					}
					pf.Abort()
					proc.setWaitErr(fmt.Errorf("unexpected frame 0x%02x", pft))
					return
				}
			default:
				proc.setWaitErr(fmt.Errorf("unexpected frame 0x%02x", ft))
				return
			}
		}
	}()
	return proc
}

func TestCrossHostTransfer_HistoryAttributionAndNoHistory(t *testing.T) {
	localState := t.TempDir()
	stateA := t.TempDir()
	stateB := t.TempDir()
	t.Setenv(statedir.EnvOverride, localState)

	origNoHist := noHistoryFlag
	noHistoryFlag = false
	t.Cleanup(func() { noHistoryFlag = origNoHist })

	pool := newXTGuardPool(t, []remoteHost{
		{Name: "BoxA", SSH: "box-a"},
		{Name: "BoxB", SSH: "box-b"},
	}, nil, nil)
	xf := newXTXferFactory(t, map[string]string{"boxa": stateA, "boxb": stateB}, nil)

	work := t.TempDir()
	src := filepath.Join(work, "hist.txt")
	if err := os.WriteFile(src, []byte("history test"), 0o644); err != nil {
		t.Fatal(err)
	}

	calls := []struct {
		from, to, wantHost string
		noHist             bool
	}{
		{"local", "BoxA", "BoxA", false},
		{"BoxA", "local", "BoxA", false},
		{"BoxA", "BoxB", "BoxA->BoxB", false},
		{"local", "BoxA", "BoxA", true},
	}
	for i, c := range calls {
		dst := filepath.Join(work, fmt.Sprintf("hist_dst_%d.txt", i))
		if _, err := runCrossHostTransfer(context.Background(), pool, xf, crossHostTransferRequest{
			Command:   "copy",
			FromHost:  c.from,
			ToHost:    c.to,
			Sources:   []string{src},
			To:        dst,
			NoHistory: c.noHist,
		}, nil); err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
	}

	histPath := filepath.Join(localState, "history.json")
	if err := foldPendingHistory(histPath, nil, true); err != nil {
		t.Fatalf("foldPendingHistory: %v", err)
	}
	raw, err := os.ReadFile(histPath)
	if err != nil {
		t.Fatalf("ReadFile(history.json): %v", err)
	}
	var entries []HistoryEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("Unmarshal(history.json): %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 history entries (noHistory call omitted), got %d: %+v", len(entries), entries)
	}
	want := []struct{ host, from, to string }{
		{"BoxA", "local", "BoxA"},
		{"BoxA", "BoxA", "local"},
		{"BoxA->BoxB", "BoxA", "BoxB"},
	}
	for i, w := range want {
		e := entries[i]
		if e.Host != w.host || e.Parameters["fromHost"] != w.from || e.Parameters["toHost"] != w.to {
			t.Fatalf("history entry %d mismatch: got host=%q params=%+v, want host=%q from=%q to=%q", i, e.Host, e.Parameters, w.host, w.from, w.to)
		}
	}
}
