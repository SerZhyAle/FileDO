//go:build windows

package supervise

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func buildBoundaryUTF8(prefixLen int, runeStr string, suffixRepeat int) []byte {
	var b bytes.Buffer
	b.Write(bytes.Repeat([]byte("A"), prefixLen))
	b.WriteString(runeStr)
	b.Write(bytes.Repeat([]byte("B"), suffixRepeat))
	return b.Bytes()
}

func TestReadOutputChunkLiveAndPostExit(t *testing.T) {
	testStore(t)
	tmp := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	// Place a 3-byte UTF-8 rune ("€") right across the 65536 byte boundary, and a 4-byte emoji across the next boundary.
	part1Out := buildBoundaryUTF8(MaxOutputChunkBytes-1, "€привет", 200)
	part2Out := buildBoundaryUTF8(MaxOutputChunkBytes-2, "😀мир", 300)
	part1Err := buildBoundaryUTF8(MaxOutputChunkBytes-1, "ё", 100)
	part2Err := []byte("stderr-final-line\n")

	p1OutPath := filepath.Join(tmp, "p1.out")
	p2OutPath := filepath.Join(tmp, "p2.out")
	p1ErrPath := filepath.Join(tmp, "p1.err")
	p2ErrPath := filepath.Join(tmp, "p2.err")
	sigPath := filepath.Join(tmp, "go.sig")
	for p, data := range map[string][]byte{
		p1OutPath: part1Out,
		p2OutPath: part2Out,
		p1ErrPath: part1Err,
		p2ErrPath: part2Err,
	} {
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	env, _, err := MergeEnv(nil, map[string]string{helperEnv: "stream-burst"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	started, err := StartDetachedMCP(MCPMeta{Tool: "run_program"}, func(id int, runsDir string) (Config, []string, error) {
		return Config{
			Program: os.Args[0],
			Args:    []string{p1OutPath, p2OutPath, sigPath, p1ErrPath, p2ErrPath},
			Env:     env,
		}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait until part 1 stdout and stderr are visible live while running == true.
	var firstChunk OutputChunk
	for {
		c, err := ReadOutputChunk(started.ID, "stdout", 0, 200000)
		if err != nil {
			t.Fatal(err)
		}
		if c.SizeBytes >= int64(len(part1Out)) {
			firstChunk = c
			break
		}
		if ctx.Err() != nil {
			t.Fatal("timed out waiting for live stdout part 1")
		}
		time.Sleep(15 * time.Millisecond)
	}

	if !firstChunk.Running {
		t.Fatalf("expected live chunk with Running=true, got %+v", firstChunk)
	}
	if firstChunk.EOF {
		t.Fatalf("EOF must be false while running: %+v", firstChunk)
	}
	if !firstChunk.HasMore {
		t.Fatalf("expected HasMore=true when capped below SizeBytes: %+v", firstChunk)
	}
	if n := len(firstChunk.Chunk); n == 0 || n > MaxOutputChunkBytes {
		t.Fatalf("chunk byte length %d violates 64 KiB cap", n)
	}
	if !utf8.ValidString(firstChunk.Chunk) {
		t.Fatal("first live chunk is not valid UTF-8")
	}
	// Verify the € rune straddling byte 65535..65537 was held back for the next chunk.
	if firstChunk.NextOffset != int64(MaxOutputChunkBytes-1) {
		t.Fatalf("NextOffset = %d, want %d (boundary before €)", firstChunk.NextOffset, MaxOutputChunkBytes-1)
	}

	var gotOut, gotErr bytes.Buffer
	gotOut.WriteString(firstChunk.Chunk)
	outOffset := firstChunk.NextOffset

	// Signal the child to emit part 2 and finish.
	if err := os.WriteFile(sigPath, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := WaitRun(ctx, started.ID)
	if err != nil || rec.Status != StatusPassed {
		t.Fatalf("wait = %+v, err = %v", rec, err)
	}

	// Continue reading stdout post-exit in capped chunks until EOF.
	chunks := 1
	for {
		c, err := ReadOutputChunk(started.ID, "stdout", outOffset, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Chunk) > MaxOutputChunkBytes {
			t.Fatalf("post-exit chunk exceeded 64 KiB: %d", len(c.Chunk))
		}
		if !utf8.ValidString(c.Chunk) {
			t.Fatalf("invalid UTF-8 in chunk at offset %d", outOffset)
		}
		gotOut.WriteString(c.Chunk)
		outOffset = c.NextOffset
		chunks++
		if c.EOF {
			if c.Running || c.HasMore {
				t.Fatalf("unexpected flags at EOF: %+v", c)
			}
			break
		}
		if chunks > 10 {
			t.Fatalf("too many chunks reading stdout (offset=%d, size=%d)", outOffset, c.SizeBytes)
		}
	}
	wantOut := append(append([]byte(nil), part1Out...), part2Out...)
	if !bytes.Equal(gotOut.Bytes(), wantOut) {
		t.Fatalf("reassembled stdout mismatch: got %d bytes, want %d bytes", gotOut.Len(), len(wantOut))
	}

	// Read stderr in capped chunks until EOF.
	var errOffset int64
	for {
		c, err := ReadOutputChunk(started.ID, "stderr", errOffset, 200000)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Chunk) > MaxOutputChunkBytes {
			t.Fatalf("stderr chunk exceeded 64 KiB: %d", len(c.Chunk))
		}
		if !utf8.ValidString(c.Chunk) {
			t.Fatalf("invalid UTF-8 in stderr chunk at offset %d", errOffset)
		}
		gotErr.WriteString(c.Chunk)
		errOffset = c.NextOffset
		if c.EOF {
			break
		}
	}
	wantErr := append(append([]byte(nil), part1Err...), part2Err...)
	if !bytes.Equal(gotErr.Bytes(), wantErr) {
		t.Fatalf("reassembled stderr mismatch: got %d bytes, want %d bytes", gotErr.Len(), len(wantErr))
	}
}

func TestReadOutputChunkEdgeCases(t *testing.T) {
	testStore(t)
	tmp := t.TempDir()

	if _, err := ReadOutputChunk(1, "stdin", 0, 100); !errors.Is(err, ErrInvalidStream) {
		t.Fatalf("invalid stream err = %v", err)
	}
	if _, err := ReadOutputChunk(1, "stdout", -1, 100); !errors.Is(err, ErrInvalidOffset) {
		t.Fatalf("negative offset err = %v", err)
	}
	if _, err := ReadOutputChunk(999, "stdout", 0, 100); !errors.Is(err, ErrUnknownRun) {
		t.Fatalf("unknown run err = %v", err)
	}

	missingPath := filepath.Join(tmp, "missing.log")
	cLive, err := ReadLogChunk(missingPath, "stdout", 0, 100, true, false)
	if err != nil || cLive.EOF || !cLive.Running || cLive.SizeBytes != 0 {
		t.Fatalf("missing live = %+v, err = %v", cLive, err)
	}
	cDone, err := ReadLogChunk(missingPath, "stderr", 0, 100, false, true)
	if err != nil || !cDone.EOF || cDone.Running || !cDone.Truncated {
		t.Fatalf("missing finished = %+v, err = %v", cDone, err)
	}

	// Small maxBytes splits mid-rune "€" (3 bytes). Cursor must stop before € and deliver € in the next chunk.
	utfPath := filepath.Join(tmp, "utf.log")
	if err := os.WriteFile(utfPath, []byte("abcdefgh€Z"), 0o600); err != nil {
		t.Fatal(err)
	}
	c1, err := ReadLogChunk(utfPath, "stdout", 0, 10, false, false)
	if err != nil || c1.Chunk != "abcdefgh" || c1.NextOffset != 8 || !c1.HasMore || c1.EOF {
		t.Fatalf("mid-rune c1 = %+v, err = %v", c1, err)
	}
	c2, err := ReadLogChunk(utfPath, "stdout", c1.NextOffset, 10, false, false)
	if err != nil || c2.Chunk != "€Z" || c2.NextOffset != 12 || c2.HasMore || !c2.EOF {
		t.Fatalf("mid-rune c2 = %+v, err = %v", c2, err)
	}

	// Live writer with only a partial multi-byte rune flushed waits cleanly instead of returning replacement chars.
	partialPath := filepath.Join(tmp, "partial.log")
	if err := os.WriteFile(partialPath, []byte{0xE2, 0x82}, 0o600); err != nil {
		t.Fatal(err)
	}
	cPartial, err := ReadLogChunk(partialPath, "stdout", 0, 10, true, false)
	if err != nil || cPartial.Chunk != "" || cPartial.NextOffset != 0 || cPartial.EOF || !cPartial.HasMore {
		t.Fatalf("partial live = %+v, err = %v", cPartial, err)
	}

	// Invalid UTF-8 bytes are replaced with U+FFFD while advancing the raw byte offset cleanly.
	badPath := filepath.Join(tmp, "bad.log")
	if err := os.WriteFile(badPath, []byte{'A', 0xFF, 0xFE, 'B'}, 0o600); err != nil {
		t.Fatal(err)
	}
	cBad, err := ReadLogChunk(badPath, "stdout", 0, 10, false, false)
	if err != nil || cBad.NextOffset != 4 || !cBad.EOF || !strings.Contains(cBad.Chunk, "\uFFFD") {
		t.Fatalf("invalid utf8 = %+v, err = %v", cBad, err)
	}

	// Default maxBytes <= 0 clamps to MaxOutputChunkBytes (65536).
	bigPath := filepath.Join(tmp, "big.log")
	if err := os.WriteFile(bigPath, bytes.Repeat([]byte("Z"), MaxOutputChunkBytes+100), 0o600); err != nil {
		t.Fatal(err)
	}
	cDefault, err := ReadLogChunk(bigPath, "", 0, 0, false, true)
	if err != nil || len(cDefault.Chunk) != MaxOutputChunkBytes || !cDefault.HasMore || !cDefault.Truncated || cDefault.Stream != "stdout" {
		t.Fatalf("default maxBytes = %+v (len=%d), err = %v", cDefault, len(cDefault.Chunk), err)
	}
}
