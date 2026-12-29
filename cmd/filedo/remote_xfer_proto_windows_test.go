//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filedo/fsx"
	"filedo/statedir"
)

func startXferHelperProcess(stateDir, mode string) (*remoteXferProcess, error) {
	switch mode {
	case "xfer_server":
		if filedoExe == "" {
			return nil, errors.New("filedoExe was not built by TestMain")
		}
		cmd := exec.Command(filedoExe, xferInternalWord)
		cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+stateDir)
		return startRemoteXferCmd(cmd, nil, false)
	case "old_filedo_stderr":
		return newSyntheticXferProcess("", "Unknown command \"_xfer\"\n", errors.New("exit status 10")), nil
	case "old_filedo_stdout":
		return newSyntheticXferProcess("FileDO\nUnknown command \"_xfer\"\n", "", errors.New("exit status 10")), nil
	case "no_filedo_win":
		return newSyntheticXferProcess("", "'filedo' is not recognized as an internal or external command, operable program or batch file.\n", errors.New("exit status 1")), nil
	case "ssh_unreachable":
		return newSyntheticXferProcess("", "ssh: connect to host box port 22: Permission denied (publickey).\n", errors.New("exit status 255")), nil
	case "drop_after_commit":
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
			err := runDropAfterCommitServer(c2sR, s2cW)
			if err != nil {
				proc.setWaitErr(err)
			} else {
				proc.setWaitErr(errors.New("exit status 99"))
			}
			_ = s2cW.Close()
			close(done)
		}()
		return proc, nil
	default:
		return nil, fmt.Errorf("unknown helper mode: %s", mode)
	}
}

func newSyntheticXferProcess(stdoutText, stderrText string, waitErr error) *remoteXferProcess {
	done := make(chan struct{})
	close(done)
	tail := newRemoteStderrTail(remoteMCPErrorTailBytes)
	if stderrText != "" {
		_, _ = tail.Write([]byte(stderrText))
	}
	proc := &remoteXferProcess{
		stdin:  nopWriteCloser{},
		stdout: io.NopCloser(strings.NewReader(stdoutText)),
		stderr: tail,
		done:   done,
	}
	proc.setWaitErr(waitErr)
	return proc
}

type nopWriteCloser struct{}

func (nopWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (nopWriteCloser) Close() error                { return nil }

// runDropAfterCommitServer handles HELLO and one PUT, commits the destination
// file on disk, and terminates before sending PUT_DONE.
func runDropAfterCommitServer(in io.Reader, out io.Writer) error {
	ft, payload, err := readXferFrame(in)
	if err != nil || ft != xferFrameHello {
		return fmt.Errorf("expected HELLO, got 0x%02x err=%v", ft, err)
	}
	if err := writeXferJSON(out, xferFrameHelloOK, xferHelloOKResp{
		ProtocolVersion: xferProtocolVersion,
		Version:         "2612271700",
		MaxChunkBytes:   maxXferDataChunk,
	}); err != nil {
		return err
	}
	ft, payload, err = readXferFrame(in)
	if err != nil || ft != xferFramePutInit {
		return fmt.Errorf("expected PUT_INIT, got 0x%02x err=%v", ft, err)
	}
	var req xferPutInitReq
	if err := json.Unmarshal(payload, &req); err != nil {
		return err
	}
	pf, err := fsx.CreatePartial(req.Path)
	if err != nil {
		return err
	}
	if err := writeXferJSON(out, xferFramePutAck, xferPutAckResp{ResumeOffset: 0}); err != nil {
		pf.Abort()
		return err
	}
	for {
		ft, data, err := readXferFrame(in)
		if err != nil {
			pf.Abort()
			return err
		}
		if ft == xferFrameData {
			if err := writeAll(pf.File, data); err != nil {
				pf.Abort()
				return err
			}
			continue
		}
		if ft == xferFramePutFinish {
			partial := pf.PartialPath()
			if err := pf.CloseKeep(); err != nil {
				_ = os.Remove(partial)
				return err
			}
			if req.Replace {
				return fsx.RenameReplace(partial, req.Path)
			}
			return fsx.RenameNoReplace(partial, req.Path)
		}
		pf.Abort()
		return fmt.Errorf("unexpected frame 0x%02x", ft)
	}
}

func newChildXferFactory(t *testing.T, stateDir, mode string, probe func(context.Context, remoteHost) string) *remoteXferClientFactory {
	t.Helper()
	t.Setenv(statedir.EnvOverride, stateDir)
	f := newRemoteXferClientFactory(remoteXferClientFactoryOptions{
		Launch: func(_ context.Context, _ remoteHost) (*remoteXferProcess, error) {
			return startXferHelperProcess(stateDir, mode)
		},
		VersionProbe: probe,
	})
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func makeDeterministicBytes(size int, seed byte) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte((i*31 + int(seed)*17 + i/257) & 0xff)
	}
	return b
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestRemoteXfer_IsXferInternalAndSSHArgs(t *testing.T) {
	if !isXferInternal([]string{"filedo", "_xfer"}) {
		t.Fatal("expected isXferInternal to accept exact [filedo, _xfer]")
	}
	for _, args := range [][]string{
		{"filedo"},
		{"filedo", "_xfer", "extra"},
		{"filedo", "mcp"},
		{"filedo", "_XFER"},
		{"filedo", "xfer"},
	} {
		if isXferInternal(args) {
			t.Fatalf("isXferInternal unexpectedly accepted %v", args)
		}
	}

	args, err := sshXferCommandArgs(remoteHost{Name: "LabBox", SSH: "lab-alias"})
	if err != nil {
		t.Fatalf("sshXferCommandArgs error: %v", err)
	}
	want := []string{"-T", "-o", "BatchMode=yes", "--", "lab-alias", "filedo", "_xfer"}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("got args %v, want %v", args, want)
	}

	for _, bad := range []string{"-oProxyCommand=bad", "user@host extra", "user:pass@host", ""} {
		if _, err := sshXferCommandArgs(remoteHost{Name: "Bad", SSH: bad}); err == nil {
			t.Fatalf("expected sshXferCommandArgs to reject %q", bad)
		}
	}
}

func TestRemoteXfer_HandshakeAndOldFileDODiagnostic(t *testing.T) {
	stateDir := t.TempDir()
	host := remoteHost{Name: "OldBox", SSH: "old-box-alias"}

	t.Run("ok_handshake", func(t *testing.T) {
		f := newChildXferFactory(t, stateDir, "xfer_server", nil)
		c, err := f.Open(context.Background(), host)
		if err != nil {
			t.Fatalf("Open failed: %v", err)
		}
		defer c.Close()
		if c.MaxChunkBytes() != maxXferDataChunk {
			t.Fatalf("unexpected maxChunkBytes: %d", c.MaxChunkBytes())
		}
	})

	for _, tc := range []struct {
		name      string
		mode      string
		probeVer  string
		wantKind  remoteXferErrorKind
		wantParts []string
	}{
		{
			name:      "old_stderr_with_version",
			mode:      "old_filedo_stderr",
			probeVer:  "2612201100",
			wantKind:  remoteXferErrNoXfer,
			wantParts: []string{"OldBox", "2612201100", "Update FileDO"},
		},
		{
			name:      "old_stdout_with_version",
			mode:      "old_filedo_stdout",
			probeVer:  "2612201100",
			wantKind:  remoteXferErrNoXfer,
			wantParts: []string{"OldBox", "2612201100", "Update FileDO"},
		},
		{
			name:      "old_stderr_no_version",
			mode:      "old_filedo_stderr",
			probeVer:  "",
			wantKind:  remoteXferErrNoXfer,
			wantParts: []string{"OldBox", "Update FileDO"},
		},
		{
			name:      "missing_filedo",
			mode:      "no_filedo_win",
			wantKind:  remoteXferErrNoFileDO,
			wantParts: []string{"OldBox", "not installed"},
		},
		{
			name:      "ssh_unreachable",
			mode:      "ssh_unreachable",
			wantKind:  remoteXferErrUnreachable,
			wantParts: []string{"OldBox", "unreachable"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var probe func(context.Context, remoteHost) string
			if tc.probeVer != "" {
				v := tc.probeVer
				probe = func(context.Context, remoteHost) string { return v }
			}
			f := newChildXferFactory(t, stateDir, tc.mode, probe)
			c, err := f.Open(context.Background(), host)
			if c != nil {
				_ = c.Close()
			}
			if err == nil {
				t.Fatalf("expected error %s, got nil", tc.wantKind)
			}
			var re *remoteXferError
			if !errors.As(err, &re) || re.Kind != tc.wantKind {
				t.Fatalf("expected error kind %s, got %v", tc.wantKind, err)
			}
			for _, part := range tc.wantParts {
				if !strings.Contains(re.Message, part) {
					t.Fatalf("error %q missing expected substring %q", re.Message, part)
				}
			}
		})
	}
}

func TestRemoteXfer_PutAndGetSmallMultiChunkUnicodeAndMtime(t *testing.T) {
	stateDir := t.TempDir()
	work := t.TempDir()
	host := remoteHost{Name: "BoxA", SSH: "box-a"}
	wantTime := time.Date(2025, 3, 14, 15, 9, 26, 0, time.UTC)

	f := newChildXferFactory(t, stateDir, "xfer_server", nil)
	c, err := f.Open(context.Background(), host)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer c.Close()

	// Exercise zero-byte, small, and >1 MiB multi-chunk payloads with spaces and Unicode.
	cases := []struct {
		name string
		data []byte
	}{
		{"empty.bin", nil},
		{"привіт & test (1).bin", makeDeterministicBytes(17_321, 3)},
		{"big 100% & файл (2).bin", makeDeterministicBytes(maxXferDataChunk+300_000, 9)},
	}
	for _, tc := range cases {
		src := filepath.Join(work, "src_"+tc.name)
		dst := filepath.Join(work, "dst_"+tc.name)
		if err := os.WriteFile(src, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := fsx.SetFileTimes(src, wantTime, wantTime); err != nil {
			t.Fatal(err)
		}

		done, err := c.PutFile(context.Background(), src, dst, xferPutOptions{Replace: false})
		if err != nil {
			t.Fatalf("PutFile(%s) failed: %v", tc.name, err)
		}
		wantSHA := sha256Hex(tc.data)
		if done.Size != int64(len(tc.data)) || !strings.EqualFold(done.SHA256, wantSHA) || done.ResumedFrom != 0 {
			t.Fatalf("unexpected PutDone for %s: %+v (want sha=%s)", tc.name, done, wantSHA)
		}
		gotBytes, err := os.ReadFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(gotBytes, tc.data) {
			t.Fatalf("PUT bytes mismatch for %s", tc.name)
		}
		info, err := os.Stat(dst)
		if err != nil {
			t.Fatal(err)
		}
		if !fsx.ModTimeOf(info).Equal(wantTime) {
			t.Fatalf("mtime mismatch for %s: got %v, want %v", tc.name, fsx.ModTimeOf(info), wantTime)
		}

		// GET from offset 0.
		var buf bytes.Buffer
		meta, getDone, err := c.GetToWriter(context.Background(), dst, 0, &buf, nil)
		if err != nil {
			t.Fatalf("GetToWriter(%s, 0) failed: %v", tc.name, err)
		}
		if meta.Size != int64(len(tc.data)) || !strings.EqualFold(getDone.SHA256, wantSHA) || !bytes.Equal(buf.Bytes(), tc.data) {
			t.Fatalf("GET(0) mismatch for %s", tc.name)
		}

		// GET from mid-file offset verifies full-file SHA-256 across [0..size).
		if len(tc.data) > 5000 {
			const offset = int64(4099)
			var tail bytes.Buffer
			meta2, getDone2, err := c.GetToWriter(context.Background(), dst, offset, &tail, nil)
			if err != nil {
				t.Fatalf("GetToWriter(%s, %d) failed: %v", tc.name, offset, err)
			}
			if meta2.Offset != offset || !strings.EqualFold(getDone2.SHA256, wantSHA) || !bytes.Equal(tail.Bytes(), tc.data[offset:]) {
				t.Fatalf("GET(%d) mismatch for %s: meta=%+v done=%+v", offset, tc.name, meta2, getDone2)
			}
		}
	}

	// Verify framing directly over in-memory io.Pipe as well.
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- runXferServer(c2sR, s2cW)
		_ = s2cW.Close()
	}()
	pipeFactory := newRemoteXferClientFactory(remoteXferClientFactoryOptions{
		Launch: func(_ context.Context, _ remoteHost) (*remoteXferProcess, error) {
			return newPipeXferProcess(c2sW, s2cR), nil
		},
	})
	defer pipeFactory.Close()
	pc, err := pipeFactory.Open(context.Background(), host)
	if err != nil {
		t.Fatalf("pipe Open failed: %v", err)
	}
	pipeFile := filepath.Join(work, "pipe тест.txt")
	if err := os.WriteFile(pipeFile, []byte("hello pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := pc.Stat(context.Background(), pipeFile)
	if err != nil || !st.Exists || st.Size != 10 {
		t.Fatalf("pipe Stat failed: st=%+v err=%v", st, err)
	}
	_ = pc.Close()
	if err := <-srvDone; err != nil {
		t.Fatalf("pipe server error: %v", err)
	}
}

func TestRemoteXfer_PutChecksumMismatchAndExistingTargetPreserved(t *testing.T) {
	stateDir := t.TempDir()
	work := t.TempDir()
	f := newChildXferFactory(t, stateDir, "xfer_server", nil)
	c, err := f.Open(context.Background(), remoteHost{Name: "BoxA", SSH: "box-a"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	payload := []byte("new bytes with wrong digest")
	wrongSHA := strings.Repeat("0", 64)

	// Missing target must stay absent after mismatch.
	missingDst := filepath.Join(work, "missing.bin")
	if _, err := c.PutBegin(context.Background(), xferPutInitReq{
		Path: missingDst, Size: int64(len(payload)), ModTimeUnixNano: time.Now().UnixNano(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.PutChunk(context.Background(), payload); err != nil {
		t.Fatal(err)
	}
	_, err = c.PutFinish(context.Background(), int64(len(payload)), wrongSHA)
	if !isRemoteXferErrorKind(err, remoteXferErrChecksumMismatch) {
		t.Fatalf("expected checksum_mismatch, got %v", err)
	}
	if _, serr := os.Stat(missingDst); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("missing target appeared after checksum mismatch: err=%v", serr)
	}
	if _, serr := os.Stat(fsx.PartialName(missingDst)); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("partial file left behind after checksum mismatch: err=%v", serr)
	}

	// Existing target with replace=true must stay untouched byte-for-byte on mismatch.
	existingDst := filepath.Join(work, "existing.bin")
	const orig = "EXISTING-BYTES-MUST-STAY"
	if err := os.WriteFile(existingDst, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PutBegin(context.Background(), xferPutInitReq{
		Path: existingDst, Size: int64(len(payload)), ModTimeUnixNano: time.Now().UnixNano(), Replace: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.PutChunk(context.Background(), payload); err != nil {
		t.Fatal(err)
	}
	_, err = c.PutFinish(context.Background(), int64(len(payload)), wrongSHA)
	if !isRemoteXferErrorKind(err, remoteXferErrChecksumMismatch) {
		t.Fatalf("expected checksum_mismatch on replace, got %v", err)
	}
	got, err := os.ReadFile(existingDst)
	if err != nil || string(got) != orig {
		t.Fatalf("existing target corrupted after checksum mismatch: got=%q err=%v", string(got), err)
	}
}

func waitForResumeCheckpoint(t *testing.T, statePath string, wantBytes int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := loadXferResumeState(statePath); err == nil && st.ConfirmedBytes == wantBytes {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for resume checkpoint at %d bytes in %s", wantBytes, statePath)
}

func seedInterruptedPut(t *testing.T, stateDir, src, dst string, data []byte, wantTime time.Time, confirmed int) string {
	t.Helper()
	t.Setenv("FILEDO_COPY_RESUME_MIN_BYTES", "131072")
	t.Setenv("FILEDO_COPY_RESUME_CHUNK_BYTES", "65536")
	t.Setenv(statedir.EnvOverride, stateDir)

	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fsx.SetFileTimes(src, wantTime, wantTime); err != nil {
		t.Fatal(err)
	}
	f := newChildXferFactory(t, stateDir, "xfer_server", nil)
	c, err := f.Open(context.Background(), remoteHost{Name: "BoxA", SSH: "box-a"})
	if err != nil {
		t.Fatal(err)
	}
	headLen := min(len(data), resumeSampleSize)
	ack, err := c.PutBegin(context.Background(), xferPutInitReq{
		Path:            dst,
		Size:            int64(len(data)),
		ModTimeUnixNano: wantTime.UnixNano(),
		HeadLen:         headLen,
		HeadSHA256:      sha256Hex(data[:headLen]),
		Replace:         true,
		Resume:          true,
	})
	if err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	if ack.ResumeOffset != 0 {
		_ = c.Close()
		t.Fatalf("expected fresh ResumeOffset=0, got %d", ack.ResumeOffset)
	}
	for off := 0; off < confirmed; off += 65536 {
		end := min(off+65536, confirmed)
		if err := c.PutChunk(context.Background(), data[off:end]); err != nil {
			_ = c.Close()
			t.Fatal(err)
		}
	}
	sp, err := xferResumeStatePath(dst)
	if err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	waitForResumeCheckpoint(t, sp, int64(confirmed))
	// Abruptly close without PUT_FINISH.
	_ = c.Close()
	return sp
}

func TestRemoteXfer_PutInterruptResumeAndAtomicCommit(t *testing.T) {
	stateDir := t.TempDir()
	work := t.TempDir()
	data := makeDeterministicBytes(256*1024, 42)
	wantTime := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)

	src := filepath.Join(work, "source.bin")
	dst := filepath.Join(work, "target.bin")
	const confirmed = 192 * 1024

	// Existing target must stay untouched across an interrupted replace=true upload.
	const orig = "KEEP-ORIGINAL-UNTIL-COMMIT"
	if err := os.WriteFile(dst, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	sp := seedInterruptedPut(t, stateDir, src, dst, data, wantTime, confirmed)
	gotOrig, err := os.ReadFile(dst)
	if err != nil || string(gotOrig) != orig {
		t.Fatalf("existing target modified during interrupted upload: got=%q err=%v", string(gotOrig), err)
	}

	// Remove original so we also prove missing target is absent before commit.
	_ = os.Remove(dst)
	partial := fsx.PartialName(dst)
	if _, err := os.Stat(partial); err != nil {
		t.Fatalf("expected partial file to be kept on interruption: %v", err)
	}
	// Append unconfirmed trailing garbage bytes past checkpoint to prove truncation.
	pf, err := os.OpenFile(partial, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pf.Write([]byte("UNCONFIRMED-GARBAGE-BYTES"))
	_ = pf.Close()

	// Retry resumes from exact checkpoint, truncates garbage, verifies SHA-256, commits atomically.
	f := newChildXferFactory(t, stateDir, "xfer_server", nil)
	c, err := f.Open(context.Background(), remoteHost{Name: "BoxA", SSH: "box-a"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	done, err := c.PutFile(context.Background(), src, dst, xferPutOptions{Replace: true, Resume: true})
	if err != nil {
		t.Fatalf("resumed PutFile failed: %v", err)
	}
	if done.ResumedFrom != confirmed {
		t.Fatalf("expected ResumedFrom=%d, got %d", confirmed, done.ResumedFrom)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("resumed file bytes mismatch: err=%v", err)
	}
	info, err := os.Stat(dst)
	if err != nil || !fsx.ModTimeOf(info).Equal(wantTime) {
		t.Fatalf("resumed file mtime mismatch: got=%v want=%v err=%v", fsx.ModTimeOf(info), wantTime, err)
	}
	if _, err := os.Stat(partial); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial file was not cleaned up after commit: err=%v", err)
	}
	if _, err := os.Stat(sp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("resume sidecar was not cleaned up after commit: err=%v", err)
	}
}

func TestRemoteXfer_ResumeRejectsStaleAndDamagedPrefix(t *testing.T) {
	data := makeDeterministicBytes(256*1024, 77)
	wantTime := time.Date(2025, 7, 10, 8, 30, 0, 0, time.UTC)
	const confirmed = 192 * 1024

	cases := []struct {
		name   string
		tamper func(t *testing.T, src, partial string, restoreNow func(time.Time))
	}{
		{
			name: "stale_mtime",
			tamper: func(t *testing.T, src, _ string, _ func(time.Time)) {
				newTime := wantTime.Add(5 * time.Minute)
				if err := fsx.SetFileTimes(src, newTime, newTime); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "stale_expired",
			tamper: func(_ *testing.T, _, _ string, setNow func(time.Time)) {
				setNow(time.Now().Add(8 * 24 * time.Hour))
			},
		},
		{
			name: "damaged_head",
			tamper: func(t *testing.T, _, partial string, _ func(time.Time)) {
				flipByteAt(t, partial, 100)
			},
		},
		{
			name: "damaged_middle",
			tamper: func(t *testing.T, _, partial string, _ func(time.Time)) {
				// Strictly between 64 KiB head and 64 KiB tail of 192 KiB prefix.
				flipByteAt(t, partial, 80*1024)
			},
		},
		{
			name: "damaged_tail",
			tamper: func(t *testing.T, _, partial string, _ func(time.Time)) {
				flipByteAt(t, partial, confirmed-100)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := t.TempDir()
			work := t.TempDir()
			src := filepath.Join(work, "source.bin")
			dst := filepath.Join(work, "target.bin")
			sp := seedInterruptedPut(t, stateDir, src, dst, data, wantTime, confirmed)

			if tc.name == "stale_expired" {
				// Backdate sidecar timestamp by 8 days so the child server process observes expiry too.
				st, err := loadXferResumeState(sp)
				if err != nil {
					t.Fatal(err)
				}
				st.UpdatedAt = time.Now().Add(-8 * 24 * time.Hour).UTC()
				if err := saveXferResumeState(sp, st); err != nil {
					t.Fatal(err)
				}
			}
			tc.tamper(t, src, fsx.PartialName(dst), func(time.Time) {})

			f := newChildXferFactory(t, stateDir, "xfer_server", nil)
			c, err := f.Open(context.Background(), remoteHost{Name: "BoxA", SSH: "box-a"})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()

			done, err := c.PutFile(context.Background(), src, dst, xferPutOptions{Replace: true, Resume: true})
			if err != nil {
				t.Fatalf("PutFile failed after %s: %v", tc.name, err)
			}
			if done.ResumedFrom != 0 {
				t.Fatalf("expected ResumedFrom=0 after %s, got %d", tc.name, done.ResumedFrom)
			}
			got, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("final file corrupted after %s: err=%v", tc.name, err)
			}
		})
	}
}

func flipByteAt(t *testing.T, path string, offset int64) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var b [1]byte
	if _, err := f.ReadAt(b[:], offset); err != nil {
		t.Fatal(err)
	}
	b[0] ^= 0xff
	if _, err := f.WriteAt(b[:], offset); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteXfer_ReplacePolicyAndRenameRace(t *testing.T) {
	stateDir := t.TempDir()
	work := t.TempDir()
	f := newChildXferFactory(t, stateDir, "xfer_server", nil)
	c, err := f.Open(context.Background(), remoteHost{Name: "BoxA", SSH: "box-a"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	src := filepath.Join(work, "src.bin")
	dst := filepath.Join(work, "dst.bin")
	if err := os.WriteFile(src, []byte("NEW-DATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("OLD-DATA"), 0o644); err != nil {
		t.Fatal(err)
	}

	// replace=false must refuse and preserve OLD-DATA.
	_, err = c.PutFile(context.Background(), src, dst, xferPutOptions{Replace: false})
	if !isRemoteXferErrorKind(err, remoteXferErrAlreadyExists) {
		t.Fatalf("expected already_exists, got %v", err)
	}
	got, _ := os.ReadFile(dst)
	if string(got) != "OLD-DATA" {
		t.Fatalf("existing file overwritten when replace=false: %q", string(got))
	}

	// replace=true replaces atomically.
	if _, err := c.PutFile(context.Background(), src, dst, xferPutOptions{Replace: true}); err != nil {
		t.Fatalf("replace=true failed: %v", err)
	}
	got, _ = os.ReadFile(dst)
	if string(got) != "NEW-DATA" {
		t.Fatalf("replace=true did not update file: %q", string(got))
	}

	// Rename race: absent at PutBegin, created before PutFinish with replace=false.
	raceDst := filepath.Join(work, "race.bin")
	payload := []byte("STREAMED-BYTES")
	if _, err := c.PutBegin(context.Background(), xferPutInitReq{
		Path: raceDst, Size: int64(len(payload)), ModTimeUnixNano: time.Now().UnixNano(), Replace: false,
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.PutChunk(context.Background(), payload); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(raceDst, []byte("RACING-WINNER"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = c.PutFinish(context.Background(), int64(len(payload)), sha256Hex(payload))
	if !isRemoteXferErrorKind(err, remoteXferErrAlreadyExists) {
		t.Fatalf("expected already_exists on rename race, got %v", err)
	}
	got, _ = os.ReadFile(raceDst)
	if string(got) != "RACING-WINNER" {
		t.Fatalf("rename race overwrote racing file: %q", string(got))
	}
	if _, serr := os.Stat(fsx.PartialName(raceDst)); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("partial not cleaned after rename race: %v", serr)
	}
}

func TestRemoteXfer_CommitAmbiguousOnDropAfterCommit(t *testing.T) {
	stateDir := t.TempDir()
	work := t.TempDir()
	src := filepath.Join(work, "src.bin")
	dst := filepath.Join(work, "dst.bin")
	if err := os.WriteFile(src, []byte("committed-before-drop"), 0o644); err != nil {
		t.Fatal(err)
	}

	f := newChildXferFactory(t, stateDir, "drop_after_commit", nil)
	c, err := f.Open(context.Background(), remoteHost{Name: "BoxA", SSH: "box-a"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	_, err = c.PutFile(context.Background(), src, dst, xferPutOptions{Replace: false})
	if !isRemoteXferCommitAmbiguous(err) {
		t.Fatalf("expected commit_ambiguous error, got %v", err)
	}
	got, rerr := os.ReadFile(dst)
	if rerr != nil || string(got) != "committed-before-drop" {
		t.Fatalf("expected server file to be committed before drop, got=%q err=%v", string(got), rerr)
	}
}

func TestRemoteXfer_StatListTreeMkdirDeleteAndRemoveEmptyDir(t *testing.T) {
	stateDir := t.TempDir()
	root := t.TempDir()
	f := newChildXferFactory(t, stateDir, "xfer_server", nil)
	c, err := f.Open(context.Background(), remoteHost{Name: "BoxA", SSH: "box-a"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	ctx := context.Background()
	dirTime := time.Date(2025, 4, 20, 10, 15, 0, 0, time.UTC)
	nestedDir := filepath.Join(root, "папка 1", "sub & 100%")
	emptyDir := filepath.Join(root, "папка 1", "empty dir")
	if _, err := c.Mkdir(ctx, nestedDir, dirTime); err != nil {
		t.Fatalf("Mkdir nested failed: %v", err)
	}
	if _, err := c.Mkdir(ctx, emptyDir, dirTime); err != nil {
		t.Fatalf("Mkdir empty failed: %v", err)
	}
	filePath := filepath.Join(nestedDir, "привіт & test (1).bin")
	if err := os.WriteFile(filePath, []byte("nested content"), 0o644); err != nil {
		t.Fatal(err)
	}

	stFile, err := c.Stat(ctx, filePath)
	if err != nil || !stFile.Exists || stFile.IsDir || stFile.Size != 14 {
		t.Fatalf("Stat file unexpected: %+v err=%v", stFile, err)
	}
	stDir, err := c.Stat(ctx, emptyDir)
	if err != nil || !stDir.Exists || !stDir.IsDir {
		t.Fatalf("Stat dir unexpected: %+v err=%v", stDir, err)
	}
	stMiss, err := c.Stat(ctx, filepath.Join(root, "nope"))
	if err != nil || stMiss.Exists {
		t.Fatalf("Stat missing unexpected: %+v err=%v", stMiss, err)
	}

	tree, err := c.ListTree(ctx, root)
	if err != nil {
		t.Fatalf("ListTree failed: %v", err)
	}
	if !tree.RootIsDir || len(tree.Files) != 1 || tree.Files[0].RelPath != "папка 1/sub & 100%/привіт & test (1).bin" {
		t.Fatalf("unexpected tree files: %+v", tree.Files)
	}
	if len(tree.EmptyDirs) != 1 || tree.EmptyDirs[0] != "папка 1/empty dir" {
		t.Fatalf("unexpected empty dirs: %+v", tree.EmptyDirs)
	}

	// Refuse RemoveEmptyDir on non-empty dir, and refuse DeleteFile on dir.
	if _, err := c.RemoveEmptyDir(ctx, nestedDir); !isRemoteXferErrorKind(err, remoteXferErrNotEmpty) {
		t.Fatalf("expected not_empty, got %v", err)
	}
	if _, err := c.DeleteFile(ctx, nestedDir); !isRemoteXferErrorKind(err, remoteXferErrIsDir) {
		t.Fatalf("expected is_dir, got %v", err)
	}
	if _, err := c.DeleteFile(ctx, filePath); err != nil {
		t.Fatalf("DeleteFile failed: %v", err)
	}
	if _, err := c.RemoveEmptyDir(ctx, nestedDir); err != nil {
		t.Fatalf("RemoveEmptyDir on now-empty dir failed: %v", err)
	}
	if _, err := c.RemoveEmptyDir(ctx, emptyDir); err != nil {
		t.Fatalf("RemoveEmptyDir on empty dir failed: %v", err)
	}
}

func TestRemoteXfer_JobObjectKillsChildOnFactoryClose(t *testing.T) {
	if filedoExe == "" {
		t.Fatal("filedoExe was not built by TestMain")
	}
	stateDir := t.TempDir()
	f := newRemoteXferClientFactory(remoteXferClientFactoryOptions{})
	job, err := f.ensureJob()
	if err != nil {
		t.Fatalf("ensureJob failed: %v", err)
	}
	cmd := exec.Command(filedoExe, xferInternalWord)
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+stateDir)
	proc, err := startRemoteXferCmd(cmd, job, true)
	if err != nil {
		t.Fatalf("startRemoteXferCmd failed: %v", err)
	}
	pid := proc.cmd.Process.Pid
	if waitForProcessExit(pid, 150*time.Millisecond) {
		t.Fatalf("child pid %d exited before factory job close", pid)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("factory Close failed: %v", err)
	}
	if !waitForProcessExit(pid, 3*time.Second) {
		t.Fatalf("child pid %d survived factory job close", pid)
	}
}

func TestRemoteXfer_CloseExitsPromptlyWithoutForceKill(t *testing.T) {
	if filedoExe == "" {
		t.Fatal("filedoExe was not built by TestMain")
	}
	stateDir := t.TempDir()
	f := newRemoteXferClientFactory(remoteXferClientFactoryOptions{
		CloseGrace: defaultRemoteXferCloseGrace,
		Launch: func(_ context.Context, _ remoteHost) (*remoteXferProcess, error) {
			return startXferHelperProcess(stateDir, "xfer_server")
		},
	})
	t.Cleanup(func() { _ = f.Close() })

	c, err := f.Open(context.Background(), remoteHost{Name: "BoxA", SSH: "box-a"})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	var killed atomic.Bool
	c.proc.kill = func() error {
		killed.Store(true)
		if c.proc.cmd != nil && c.proc.cmd.Process != nil {
			return c.proc.cmd.Process.Kill()
		}
		return nil
	}

	start := time.Now()
	if err := c.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	elapsed := time.Since(start)

	if killed.Load() {
		t.Fatalf("Close force-killed a peer that should exit cleanly on stdin EOF (elapsed=%v)", elapsed)
	}
	if elapsed >= defaultRemoteXferCloseGrace/2 {
		t.Fatalf("Close stalled too long: elapsed=%v, closeGrace=%v", elapsed, defaultRemoteXferCloseGrace)
	}
	select {
	case <-c.proc.done:
	default:
		t.Fatal("expected proc.done to be closed when Close returned")
	}
	waitErr, waited := c.proc.getWaitErr()
	if !waited || waitErr != nil {
		t.Fatalf("expected clean wait completion (waited=true, err=nil), got waited=%v err=%v", waited, waitErr)
	}
}
