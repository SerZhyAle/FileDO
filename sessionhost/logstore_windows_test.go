//go:build windows

package sessionhost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogPath_UsesStateDirAndRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", dir)

	p, err := LogPath("sess-abc123")
	if err != nil {
		t.Fatalf("LogPath failed: %v", err)
	}
	want := filepath.Join(dir, "sessions", "sess-abc123.log")
	if !strings.EqualFold(p, want) {
		t.Fatalf("LogPath = %q, want %q", p, want)
	}

	if _, err := LogPath("../outside"); err == nil {
		t.Fatalf("expected traversal rejection")
	}
	if _, err := LogPathInDir(dir, "CON"); err == nil {
		t.Fatalf("expected reserved name rejection")
	}
}

func TestLogStore_TwoSimultaneousReadersLiveAndAfterClose(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", dir)

	writer, err := OpenSessionLogWriter("sess-live01")
	if err != nil {
		t.Fatalf("OpenSessionLogWriter failed: %v", err)
	}

	const part1 = "line-1: alpha\n"
	const part2 = "line-2: beta-gamma\n"
	const part3 = "line-3: final-delta\n"

	if _, err := writer.WriteString(part1); err != nil {
		t.Fatalf("Write part1 failed: %v", err)
	}
	if err := writer.Sync(); err != nil {
		t.Fatalf("Sync part1 failed: %v", err)
	}

	// Open two simultaneous readers while writer is still open.
	r1, err := OpenSessionLogReader("sess-live01")
	if err != nil {
		t.Fatalf("OpenSessionLogReader r1 failed: %v", err)
	}
	defer r1.Close()

	r2, err := OpenSessionLogReader("sess-live01")
	if err != nil {
		t.Fatalf("OpenSessionLogReader r2 failed: %v", err)
	}
	defer r2.Close()

	// Reader 1 reads from offset 0 with a bounded maxBytes.
	c1, err := r1.ReadAtOffset(0, 7)
	if err != nil {
		t.Fatalf("r1 ReadAtOffset(0, 7) failed: %v", err)
	}
	if string(c1.Data) != part1[:7] || c1.NextOffset != 7 || c1.EOF {
		t.Fatalf("unexpected r1 chunk: %q next=%d eof=%v total=%d", c1.Data, c1.NextOffset, c1.EOF, c1.TotalSize)
	}

	// Reader 2 starts from mid-stream offset 8.
	c2, err := r2.ReadAtOffset(8, 0)
	if err != nil {
		t.Fatalf("r2 ReadAtOffset(8, 0) failed: %v", err)
	}
	if string(c2.Data) != part1[8:] || !c2.EOF {
		t.Fatalf("unexpected r2 chunk: %q next=%d eof=%v", c2.Data, c2.NextOffset, c2.EOF)
	}

	// Append second chunk live while both readers remain open.
	if _, err := writer.WriteString(part2); err != nil {
		t.Fatalf("Write part2 failed: %v", err)
	}
	if err := writer.Sync(); err != nil {
		t.Fatalf("Sync part2 failed: %v", err)
	}

	// Both readers catch up independently from their saved offsets.
	c1b, err := r1.ReadAtOffset(c1.NextOffset, 0)
	if err != nil {
		t.Fatalf("r1 catchup failed: %v", err)
	}
	if string(c1b.Data) != (part1 + part2)[7:] || !c1b.EOF {
		t.Fatalf("r1 catchup mismatch: %q", c1b.Data)
	}

	c2b, err := r2.ReadAtOffset(c2.NextOffset, 0)
	if err != nil {
		t.Fatalf("r2 catchup failed: %v", err)
	}
	if string(c2b.Data) != part2 || !c2b.EOF {
		t.Fatalf("r2 catchup mismatch: %q", c2b.Data)
	}

	// Append final chunk and close writer.
	if _, err := writer.WriteString(part3); err != nil {
		t.Fatalf("Write part3 failed: %v", err)
	}
	if err := writer.Sync(); err != nil {
		t.Fatalf("Sync part3 failed: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("writer.Close failed: %v", err)
	}
	// Closing twice is a safe no-op.
	if err := writer.Close(); err != nil {
		t.Fatalf("second writer.Close failed: %v", err)
	}

	// Both live readers and a fresh reader see the complete saved file after close.
	c1c, err := r1.ReadAtOffset(c1b.NextOffset, 0)
	if err != nil {
		t.Fatalf("r1 post-close read failed: %v", err)
	}
	if string(c1c.Data) != part3 || !c1c.EOF {
		t.Fatalf("r1 post-close mismatch: %q", c1c.Data)
	}

	full := part1 + part2 + part3
	saved, err := ReadLogChunk(writer.Path(), 0, 0)
	if err != nil {
		t.Fatalf("ReadLogChunk post-close failed: %v", err)
	}
	if string(saved.Data) != full || !saved.EOF || saved.TotalSize != int64(len(full)) {
		t.Fatalf("saved file mismatch: got %q (total=%d), want %q (%d)", saved.Data, saved.TotalSize, full, len(full))
	}

	// Verify writer size matches disk size.
	if writer.Size() != int64(len(full)) {
		t.Fatalf("writer.Size() = %d, want %d", writer.Size(), len(full))
	}
	raw, err := os.ReadFile(writer.Path())
	if err != nil {
		t.Fatalf("os.ReadFile failed: %v", err)
	}
	if string(raw) != full {
		t.Fatalf("disk content mismatch: %q", raw)
	}

	// Reopening an existing writer appends instead of truncating.
	w2, err := OpenLogWriter(writer.Path())
	if err != nil {
		t.Fatalf("reopen writer failed: %v", err)
	}
	const part4 = "line-4: appended\n"
	if _, err := w2.WriteString(part4); err != nil {
		t.Fatalf("append part4 failed: %v", err)
	}
	_ = w2.Close()
	if w2.Size() != int64(len(full)+len(part4)) {
		t.Fatalf("reopened writer.Size() = %d, want %d", w2.Size(), len(full)+len(part4))
	}
	tail, err := ReadLogChunk(writer.Path(), int64(len(full)), 0)
	if err != nil {
		t.Fatalf("tail read failed: %v", err)
	}
	if string(tail.Data) != part4 {
		t.Fatalf("tail mismatch: %q", tail.Data)
	}
}
