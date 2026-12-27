package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"filedo/callstat"
	"filedo/fsx"
	"filedo/statedir"
)

const (
	copyResumeSchema  = "filedo.copy-resume"
	copyResumeVersion = 1
	copyResumeDirName = "copy_resume"

	defaultResumeMinBytes        int64 = 16 << 20 // 16 MiB
	defaultResumeCheckpointBytes int64 = 4 << 20  // 4 MiB
	resumeSampleSize                   = 64 << 10 // 64 KiB
	resumeRetention                    = 7 * 24 * time.Hour
	corruptStateGrace                  = time.Hour
)

// resumeNow is a test seam for advancing time in 7-day retention tests.
var resumeNow = time.Now

func resumeMinBytesThreshold() int64 {
	if raw := strings.TrimSpace(os.Getenv("FILEDO_COPY_RESUME_MIN_BYTES")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			return v
		}
	}
	return defaultResumeMinBytes
}

func resumeCheckpointBytesThreshold() int64 {
	if raw := strings.TrimSpace(os.Getenv("FILEDO_COPY_RESUME_CHUNK_BYTES")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			if v < minCopyBuffer {
				return minCopyBuffer
			}
			if v > 64<<20 {
				return 64 << 20
			}
			return v
		}
	}
	return defaultResumeCheckpointBytes
}

type copyResumeState struct {
	Schema            string    `json:"schema"`
	Version           int       `json:"version"`
	SourcePath        string    `json:"sourcePath"`
	TargetPath        string    `json:"targetPath"`
	PartialPath       string    `json:"partialPath"`
	SourceSize        int64     `json:"sourceSize"`
	SourceModUnixNano int64     `json:"sourceModUnixNano"`
	SourceChangeTime  int64     `json:"sourceChangeTime,omitempty"`
	SourceVolSerial   uint32    `json:"sourceVolSerial,omitempty"`
	SourceFileIndex   uint64    `json:"sourceFileIndex,omitempty"`
	HasSourceID       bool      `json:"hasSourceId,omitempty"`
	HeadSampleLen     int       `json:"headSampleLen"`
	HeadSHA256        string    `json:"headSha256"`
	ConfirmedBytes    int64     `json:"confirmedBytes"`
	TailOffset        int64     `json:"tailOffset"`
	TailLen           int       `json:"tailLen"`
	TailSHA256        string    `json:"tailSha256"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

type copyResumePlan struct {
	statePath string
	state     copyResumeState
	resumed   bool
}

func copyResumeDir() (string, error) {
	base, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, copyResumeDirName), nil
}

func canonicalResumePath(p string) string {
	if r, err := fsx.Resolve(p); err == nil && r != "" {
		return filepath.Clean(r)
	}
	if a, err := fsx.Abs(p); err == nil {
		return filepath.Clean(a)
	}
	return filepath.Clean(p)
}

func copyResumeStatePath(src, dst string) (statePath, canonSrc, canonDst string, err error) {
	canonSrc = canonicalResumePath(src)
	canonDst = canonicalResumePath(dst)
	dir, err := copyResumeDir()
	if err != nil {
		return "", canonSrc, canonDst, err
	}
	sum := sha256.Sum256([]byte(strings.ToLower(canonSrc) + "\x00" + strings.ToLower(canonDst)))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".json"), canonSrc, canonDst, nil
}

func loadCopyResumeState(statePath string) (copyResumeState, error) {
	var st copyResumeState
	data, err := os.ReadFile(statePath)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, err
	}
	return st, nil
}

func saveCopyResumeState(statePath string, st copyResumeState) error {
	if statePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return statedir.WriteFileAtomic(statePath, data, 0o600)
}

func removeCopyResumeState(statePath string) {
	if statePath != "" {
		_ = os.Remove(statePath)
	}
}

func removePartialIfOurs(partialPath string) {
	if partialPath != "" && fsx.IsPartialName(partialPath) {
		_ = os.Remove(partialPath)
	}
}

func cleanupCompletedCopyResume(src, dst string) {
	statePath, _, _, err := copyResumeStatePath(src, dst)
	if err != nil || statePath == "" {
		return
	}
	if st, lerr := loadCopyResumeState(statePath); lerr == nil {
		removePartialIfOurs(st.PartialPath)
	}
	removePartialIfOurs(fsx.PartialName(dst))
	removeCopyResumeState(statePath)
}

func sweepExpiredCopyResumeStates() {
	dir, err := copyResumeDir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	now := resumeNow()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		p := filepath.Join(dir, entry.Name())
		st, lerr := loadCopyResumeState(p)
		if lerr != nil {
			if fi, serr := entry.Info(); serr == nil && now.Sub(fi.ModTime()) > corruptStateGrace {
				_ = os.Remove(p)
			}
			continue
		}
		if st.Schema != copyResumeSchema || st.Version != copyResumeVersion || st.UpdatedAt.IsZero() || now.Sub(st.UpdatedAt) > resumeRetention {
			removePartialIfOurs(st.PartialPath)
			_ = os.Remove(p)
		}
	}
}

func hashFileRange(path string, offset int64, length int) (string, error) {
	if offset < 0 || length <= 0 {
		return "", fmt.Errorf("invalid range offset=%d length=%d", offset, length)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return hashOpenRange(f, offset, length)
}

func hashOpenRange(f *os.File, offset int64, length int) (string, error) {
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return "", err
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(f, buf); err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:]), nil
}

func prepareCopyResume(src string, info os.FileInfo, dst string) copyResumePlan {
	statePath, canonSrc, canonDst, err := copyResumeStatePath(src, dst)
	if err != nil {
		statePath = ""
	}
	partialPath := fsx.PartialName(dst)

	fid, fidErr := fsx.FileIDOf(src)
	fresh := copyResumeState{
		Schema:            copyResumeSchema,
		Version:           copyResumeVersion,
		SourcePath:        canonSrc,
		TargetPath:        canonDst,
		PartialPath:       partialPath,
		SourceSize:        info.Size(),
		SourceModUnixNano: info.ModTime().UnixNano(),
	}
	if fidErr == nil {
		fresh.SourceChangeTime = fid.ChangeTime
		fresh.SourceVolSerial = fid.VolSerial
		fresh.SourceFileIndex = fid.FileIndex
		fresh.HasSourceID = true
	}

	if statePath == "" {
		return copyResumePlan{state: fresh}
	}

	st, lerr := loadCopyResumeState(statePath)
	if lerr != nil {
		if !errors.Is(lerr, os.ErrNotExist) {
			removePartialIfOurs(partialPath)
			removeCopyResumeState(statePath)
			fmt.Printf("Previous resume checkpoint was unreadable; discarding partial data and starting a fresh copy: %s\n", dst)
		}
		return copyResumePlan{statePath: statePath, state: fresh}
	}

	discard := func(msg string) copyResumePlan {
		removePartialIfOurs(st.PartialPath)
		removePartialIfOurs(partialPath)
		removeCopyResumeState(statePath)
		if msg != "" {
			fmt.Println(msg)
		}
		return copyResumePlan{statePath: statePath, state: fresh}
	}

	if st.Schema != copyResumeSchema ||
		st.Version != copyResumeVersion ||
		st.ConfirmedBytes <= 0 ||
		st.ConfirmedBytes > info.Size() ||
		st.HeadSampleLen <= 0 ||
		st.HeadSampleLen > resumeSampleSize ||
		int64(st.HeadSampleLen) > st.ConfirmedBytes ||
		st.TailLen <= 0 ||
		st.TailLen > resumeSampleSize ||
		st.TailOffset < 0 ||
		st.TailOffset+int64(st.TailLen) != st.ConfirmedBytes {
		return discard(fmt.Sprintf("Previous resume checkpoint is invalid; discarding partial data and starting a fresh copy: %s", dst))
	}

	if st.UpdatedAt.IsZero() || resumeNow().Sub(st.UpdatedAt) > resumeRetention {
		return discard(fmt.Sprintf("Previous partial transfer expired (older than 7 days); discarding partial data and starting a fresh copy: %s", dst))
	}

	var srcMismatch string
	switch {
	case st.SourceSize != info.Size():
		srcMismatch = "file size changed"
	case st.SourceModUnixNano != info.ModTime().UnixNano():
		srcMismatch = "modification time changed"
	case st.HasSourceID && fidErr == nil && (st.SourceVolSerial != fid.VolSerial || st.SourceFileIndex != fid.FileIndex):
		srcMismatch = "file identity changed"
	case st.SourceChangeTime != 0 && fidErr == nil && fid.ChangeTime != 0 && st.SourceChangeTime != fid.ChangeTime:
		srcMismatch = "change time changed"
	}
	if srcMismatch == "" {
		headHash, herr := hashFileRange(src, 0, st.HeadSampleLen)
		if herr != nil || headHash != st.HeadSHA256 {
			srcMismatch = "file contents changed"
		}
	}
	if srcMismatch == "" {
		tailHash, terr := hashFileRange(src, st.TailOffset, st.TailLen)
		if terr != nil || tailHash != st.TailSHA256 {
			srcMismatch = "file contents changed"
		}
	}
	if srcMismatch != "" {
		return discard(fmt.Sprintf("Source changed since the interrupted transfer (%s); discarding old partial data and starting a fresh copy: %s", srcMismatch, src))
	}

	pinfo, perr := os.Lstat(partialPath)
	if perr != nil || !pinfo.Mode().IsRegular() || pinfo.Size() < st.ConfirmedBytes {
		reason := "partial file missing or shorter than checkpoint"
		if perr != nil && !errors.Is(perr, os.ErrNotExist) {
			reason = perr.Error()
		}
		return discard(fmt.Sprintf("Saved partial file cannot be resumed (%s); discarding partial data and starting a fresh copy: %s", reason, dst))
	}

	pHead, herr := hashFileRange(partialPath, 0, st.HeadSampleLen)
	if herr != nil || pHead != st.HeadSHA256 {
		return discard(fmt.Sprintf("Saved partial file does not match checkpoint head; discarding partial data and starting a fresh copy: %s", dst))
	}
	pTail, terr := hashFileRange(partialPath, st.TailOffset, st.TailLen)
	if terr != nil || pTail != st.TailSHA256 {
		return discard(fmt.Sprintf("Saved partial file does not match checkpoint tail; discarding partial data and starting a fresh copy: %s", dst))
	}

	return copyResumePlan{
		statePath: statePath,
		state:     st,
		resumed:   true,
	}
}

type resumableWriter struct {
	file             *os.File
	state            copyResumeState
	statePath        string
	checkpointBytes  int64
	writtenTotal     int64
	lastCheckpointed int64
	headBuf          []byte
	tailRing         []byte
	warnedSave       bool
}

func newResumableWriter(file *os.File, state copyResumeState, statePath string, checkpointBytes int64) *resumableWriter {
	if checkpointBytes < minCopyBuffer {
		checkpointBytes = minCopyBuffer
	}
	rw := &resumableWriter{
		file:             file,
		state:            state,
		statePath:        statePath,
		checkpointBytes:  checkpointBytes,
		writtenTotal:     state.ConfirmedBytes,
		lastCheckpointed: state.ConfirmedBytes,
	}
	if state.ConfirmedBytes > 0 {
		n := int64(resumeSampleSize)
		if state.ConfirmedBytes < n {
			n = state.ConfirmedBytes
		}
		buf := make([]byte, n)
		if _, err := file.ReadAt(buf, state.ConfirmedBytes-n); err == nil {
			rw.tailRing = buf
		}
	}
	return rw
}

func (w *resumableWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	total := 0
	for total < len(p) {
		n, err := w.file.Write(p[total:])
		if n > 0 {
			chunk := p[total : total+n]
			total += n
			w.recordBytes(chunk)
		}
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	if w.writtenTotal-w.lastCheckpointed >= w.checkpointBytes {
		if err := w.checkpoint(); err != nil {
			return total, err
		}
	}
	return total, nil
}

func (w *resumableWriter) recordBytes(chunk []byte) {
	w.writtenTotal += int64(len(chunk))
	if w.state.HeadSHA256 == "" && len(w.headBuf) < resumeSampleSize {
		need := resumeSampleSize - len(w.headBuf)
		if len(chunk) < need {
			need = len(chunk)
		}
		w.headBuf = append(w.headBuf, chunk[:need]...)
	}
	if len(chunk) >= resumeSampleSize {
		if cap(w.tailRing) < resumeSampleSize {
			w.tailRing = make([]byte, resumeSampleSize)
		} else {
			w.tailRing = w.tailRing[:resumeSampleSize]
		}
		copy(w.tailRing, chunk[len(chunk)-resumeSampleSize:])
		return
	}
	combined := len(w.tailRing) + len(chunk)
	if combined <= resumeSampleSize {
		w.tailRing = append(w.tailRing, chunk...)
		return
	}
	drop := combined - resumeSampleSize
	copy(w.tailRing, w.tailRing[drop:])
	w.tailRing = append(w.tailRing[:len(w.tailRing)-drop], chunk...)
}

func (w *resumableWriter) checkpoint() error {
	if w.writtenTotal <= w.lastCheckpointed {
		return nil
	}
	if err := callstat.Sync("flush.file", w.file); err != nil {
		return err
	}
	if w.state.HeadSHA256 == "" && len(w.headBuf) > 0 {
		sum := sha256.Sum256(w.headBuf)
		w.state.HeadSampleLen = len(w.headBuf)
		w.state.HeadSHA256 = hex.EncodeToString(sum[:])
	}
	if len(w.tailRing) == 0 {
		return nil
	}
	tailSum := sha256.Sum256(w.tailRing)
	w.state.TailLen = len(w.tailRing)
	w.state.TailOffset = w.writtenTotal - int64(len(w.tailRing))
	w.state.TailSHA256 = hex.EncodeToString(tailSum[:])
	w.state.ConfirmedBytes = w.writtenTotal
	w.state.UpdatedAt = resumeNow().UTC()

	if w.statePath != "" {
		if err := saveCopyResumeState(w.statePath, w.state); err != nil {
			if !w.warnedSave {
				w.warnedSave = true
				fmt.Printf("\nWarning: cannot save resume checkpoint (%v) - transfer continues without updating checkpoint.\n", err)
			}
			return nil
		}
		w.lastCheckpointed = w.writtenTotal
	}
	return nil
}

func (w *resumableWriter) FlushFinal() error {
	if w.writtenTotal > w.lastCheckpointed {
		return w.checkpoint()
	}
	return nil
}

func (w *resumableWriter) ConfirmedBytes() int64 {
	return w.lastCheckpointed
}

func (w *resumableWriter) WrittenTotal() int64 {
	return w.writtenTotal
}

func isReadOnlyOrAccessTargetError(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && (errno == errWriteProtect || errno == errAccessDenied)
}

func reportResumeInterruption(err error, dst string, confirmedBytes, totalBytes int64, kept bool) {
	reason := "Transfer interrupted"
	switch {
	case isStopError(err):
		reason = "Transfer stopped"
	case isDiskFullError(err):
		reason = "Destination drive ran out of space"
	case isReadOnlyOrAccessTargetError(err):
		reason = "Destination became read-only or denied write access"
	}

	if kept && confirmedBytes > 0 {
		pct := 0.0
		if totalBytes > 0 {
			pct = float64(confirmedBytes) / float64(totalBytes) * 100
		}
		fmt.Printf("\n%s: kept partial progress at %.1f%% (%s / %s) for up to 7 days; final destination %s was left untouched.\n",
			reason, pct, formatFileSize(confirmedBytes), formatFileSize(totalBytes), dst)
		return
	}
	fmt.Printf("\n%s: no durable checkpoint was reached yet, so temporary partial data was cleaned up and final destination %s was left untouched.\n",
		reason, dst)
}
