//go:build windows

package main

// Shared resumable checkpoint infrastructure - FILEDO-0325.
//
// Extends persistent, source-fingerprinted checkpointed execution (`--resume`)
// and explicit checkpoint clearing (`--reset`) across `from` batches,
// cross-volume `move`, `restore`, `backup`, `hash`, `secure`/`unsecure`, and
// `vd verify`/`export`/`clone`/`seal`, while preserving existing `copy --resume`
// and `check --resume` behaviour and adding uniform `--reset` and structured
// `outcomeNext` resume guidance across all resumable operations.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedo/fsx"
	"filedo/statedir"
)

const (
	checkpointDirName   = "checkpoints"
	checkpointRetention = 7 * 24 * time.Hour
)

// checkpointNow is a test seam for advancing time in retention tests.
var checkpointNow = time.Now

// ResumeOptions carries per-dispatch `--resume` and `--reset` settings.
type ResumeOptions struct {
	Resume   bool
	Reset    bool
	Explicit bool
}

func (o ResumeOptions) Any() bool {
	return o.Resume || o.Reset
}

var (
	pendingResume   ResumeOptions
	rawDispatchArgs []string
)

func activeResume() ResumeOptions { return pendingResume }

func isResumeMode() bool { return pendingResume.Resume }

func isResetMode() bool { return pendingResume.Reset }

func setActiveResume(o ResumeOptions) ResumeOptions {
	prev := pendingResume
	pendingResume = o
	return prev
}

func activeRawDispatchArgs() []string { return rawDispatchArgs }

func setActiveRawDispatchArgs(args []string) []string {
	prev := rawDispatchArgs
	if args == nil {
		rawDispatchArgs = nil
	} else {
		cp := make([]string, len(args))
		copy(cp, args)
		rawDispatchArgs = cp
	}
	return prev
}

// extractResumeFlags strips `--resume`/`-resume` and `--reset`/`-reset` (bare
// or `=true/1/false/0`, stopping at `--`) from args.
func extractResumeFlags(args []string) (filtered []string, opts ResumeOptions, err error) {
	filtered = make([]string, 0, len(args))
	endOpts := false
	for _, arg := range args {
		if !endOpts && arg == "--" {
			endOpts = true
			filtered = append(filtered, arg)
			continue
		}
		if !endOpts {
			key, val, hasEq := splitFlagToken(arg)
			switch key {
			case "--resume", "-resume":
				opts.Explicit = true
				b, berr := parseBoolFlagValue(key, val, hasEq)
				if berr != nil {
					return nil, ResumeOptions{}, berr
				}
				opts.Resume = b
				continue
			case "--reset", "-reset":
				opts.Explicit = true
				b, berr := parseBoolFlagValue(key, val, hasEq)
				if berr != nil {
					return nil, ResumeOptions{}, berr
				}
				opts.Reset = b
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	return filtered, opts, nil
}

func parseBoolFlagValue(key, val string, hasEq bool) (bool, error) {
	if !hasEq {
		return true, nil
	}
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("%s takes true or false, not %q", key, val),
		}
	}
}

func isResumeRedactionSafeFlag(lowerTok string) bool {
	key, _, _ := splitFlagToken(lowerTok)
	switch key {
	case "--resume", "-resume", "--reset", "-reset":
		return true
	}
	return false
}

// resumeSupport reports whether verb honours `--resume` / `--reset`.
func resumeSupport(verb string) bool {
	switch strings.ToLower(strings.TrimSpace(verb)) {
	case "from", "batch",
		"move",
		"copy", "auto-copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy",
		"check",
		"restore", "backup", "offload",
		"hash",
		"fetch",
		"secure", "sec", "unsecure", "uns", "unsec",
		"vd verify", "vd export", "vd clone", "vd seal":
		return true
	default:
		return false
	}
}

func refuseUnsupportedResume(verb string, opts ResumeOptions) error {
	if !opts.Any() || resumeSupport(verb) {
		return nil
	}
	var flags []string
	if opts.Resume {
		flags = append(flags, "--resume")
	}
	if opts.Reset {
		flags = append(flags, "--reset")
	}
	return exitClassf(10, "%s does not support %s", verb, strings.Join(flags, ", "))
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func sha256HexString(s string) string {
	return sha256HexBytes([]byte(s))
}

func checkpointDir() (string, error) {
	base, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, checkpointDirName), nil
}

func checkpointPath(kind, key string) (string, error) {
	dir, err := checkpointDir()
	if err != nil {
		return "", err
	}
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		k = "op"
	}
	digest := sha256HexString(k + "\x00" + key)
	return filepath.Join(dir, k+"_"+digest+".json"), nil
}

func saveCheckpointJSON(path string, v interface{}) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return statedir.WriteFileAtomic(path, data, 0o600)
}

func loadCheckpointJSON(path string, out interface{}) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func removeCheckpoint(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

type checkpointEnvelope struct {
	Schema      string    `json:"schema"`
	Version     int       `json:"version"`
	PartialPath string    `json:"partialPath,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func sweepExpiredCheckpoints() {
	dir, err := checkpointDir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	now := checkpointNow()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		p := filepath.Join(dir, entry.Name())
		var env checkpointEnvelope
		if lerr := loadCheckpointJSON(p, &env); lerr != nil {
			if fi, serr := entry.Info(); serr == nil && now.Sub(fi.ModTime()) > corruptStateGrace {
				_ = os.Remove(p)
			}
			continue
		}
		if env.Schema == "" || env.Version <= 0 || env.UpdatedAt.IsZero() || now.Sub(env.UpdatedAt) > checkpointRetention {
			if env.PartialPath != "" && fsx.IsPartialName(env.PartialPath) {
				_ = os.RemoveAll(env.PartialPath)
			}
			_ = os.Remove(p)
		}
	}
}

// fileFingerprint validates that an input file on disk has not changed since a
// checkpoint was recorded (size, mtime, volume/file identity, and head/tail
// SHA-256 samples).
type fileFingerprint struct {
	Size          int64  `json:"size"`
	ModUnixNano   int64  `json:"modUnixNano"`
	VolSerial     uint32 `json:"volSerial,omitempty"`
	FileIndex     uint64 `json:"fileIndex,omitempty"`
	HasID         bool   `json:"hasId,omitempty"`
	HeadSampleLen int    `json:"headSampleLen,omitempty"`
	HeadSHA256    string `json:"headSha256,omitempty"`
	TailOffset    int64  `json:"tailOffset,omitempty"`
	TailLen       int    `json:"tailLen,omitempty"`
	TailSHA256    string `json:"tailSha256,omitempty"`
}

func computeFileFingerprint(path string, info os.FileInfo) (fileFingerprint, error) {
	if info == nil {
		var err error
		info, err = os.Lstat(path)
		if err != nil {
			return fileFingerprint{}, err
		}
	}
	fp := fileFingerprint{
		Size:        info.Size(),
		ModUnixNano: info.ModTime().UnixNano(),
	}
	setID := func(fid fsx.FileID, ferr error) {
		if ferr == nil {
			fp.VolSerial = fid.VolSerial
			fp.FileIndex = fid.FileIndex
			fp.HasID = true
		}
	}
	sz := info.Size()
	if sz <= 0 {
		setID(fsx.FileIDOf(path))
		return fp, nil
	}
	// One open for the identity and both samples: opening is most of the cost
	// of a small file.
	f, err := os.Open(path)
	if err != nil {
		return fileFingerprint{}, err
	}
	defer f.Close()
	setID(fsx.FileIDOfOpen(f))
	headLen := resumeSampleSize
	if sz < int64(headLen) {
		headLen = int(sz)
	}
	headSum, err := hashOpenRange(f, 0, headLen)
	if err != nil {
		return fileFingerprint{}, err
	}
	fp.HeadSampleLen = headLen
	fp.HeadSHA256 = headSum

	tailLen := resumeSampleSize
	if sz < int64(tailLen) {
		tailLen = int(sz)
	}
	tailOff := sz - int64(tailLen)
	tailSum := headSum
	if tailOff > 0 { // else both samples are the whole file
		if tailSum, err = hashOpenRange(f, tailOff, tailLen); err != nil {
			return fileFingerprint{}, err
		}
	}
	fp.TailOffset = tailOff
	fp.TailLen = tailLen
	fp.TailSHA256 = tailSum
	return fp, nil
}

// verifyFileFingerprint checks path against fp, returning "" when unchanged or
// a concise mismatch reason when the file changed or cannot be read.
func verifyFileFingerprint(path string, info os.FileInfo, fp fileFingerprint) string {
	if info == nil {
		var err error
		info, err = os.Lstat(path)
		if err != nil {
			return fmt.Sprintf("cannot inspect file: %v", err)
		}
	}
	if info.Size() != fp.Size {
		return "file size changed"
	}
	if info.ModTime().UnixNano() != fp.ModUnixNano {
		return "modification time changed"
	}
	if fp.HasID {
		if fid, ferr := fsx.FileIDOf(path); ferr == nil {
			if fid.VolSerial != fp.VolSerial || fid.FileIndex != fp.FileIndex {
				return "file identity changed"
			}
		}
	}
	if fp.Size == 0 {
		if fp.HeadSampleLen != 0 || fp.TailLen != 0 {
			return "invalid empty-file checkpoint"
		}
		return ""
	}
	if fp.HeadSampleLen <= 0 || fp.HeadSampleLen > resumeSampleSize || int64(fp.HeadSampleLen) > fp.Size ||
		fp.TailLen <= 0 || fp.TailLen > resumeSampleSize || fp.TailOffset < 0 || fp.TailOffset+int64(fp.TailLen) != fp.Size {
		return "invalid checkpoint sample range"
	}
	headSum, err := hashFileRange(path, 0, fp.HeadSampleLen)
	if err != nil || headSum != fp.HeadSHA256 {
		return "file contents changed"
	}
	tailSum, err := hashFileRange(path, fp.TailOffset, fp.TailLen)
	if err != nil || tailSum != fp.TailSHA256 {
		return "file contents changed"
	}
	return ""
}

// hashFileFingerprint collapses a fileFingerprint to an opaque SHA-256 digest
// so sealed-container checkpoints never persist file metadata in the clear.
func hashFileFingerprint(fp fileFingerprint) string {
	raw := fmt.Sprintf("%d|%d|%t|%x|%x|%d|%s|%d|%d|%s",
		fp.Size, fp.ModUnixNano, fp.HasID, fp.VolSerial, fp.FileIndex,
		fp.HeadSampleLen, fp.HeadSHA256, fp.TailOffset, fp.TailLen, fp.TailSHA256)
	return sha256HexString(raw)
}

func quoteCommandArg(a string) string {
	if a == "" || strings.ContainsAny(a, " \t\"") {
		return `"` + strings.ReplaceAll(a, `"`, `\"`) + `"`
	}
	return a
}

// buildResumeSuggestedCommand returns a credential-redacted `filedo ... --resume`
// command line derived from the active command arguments.
func buildResumeSuggestedCommand(rawArgs []string) string {
	if len(rawArgs) == 0 {
		return ""
	}
	redacted := redactCredentialArgs(rawArgs)
	out := make([]string, 0, len(redacted)+1)
	hasResume := false
	endOpts := false
	for i := 0; i < len(redacted); i++ {
		arg := redacted[i]
		if !endOpts && arg == "--" {
			endOpts = true
			if !hasResume {
				out = append(out, "--resume")
				hasResume = true
			}
			out = append(out, arg)
			continue
		}
		if !endOpts {
			key, _, hasEq := splitFlagToken(arg)
			switch key {
			case "--reset", "-reset":
				continue
			case "--max-duration", "-max-duration":
				if !hasEq && i+1 < len(redacted) {
					i++
				}
				continue
			case "--resume", "-resume":
				if hasResume {
					continue
				}
				hasResume = true
				out = append(out, "--resume")
				continue
			}
		}
		out = append(out, arg)
	}
	if !hasResume {
		out = append(out, "--resume")
	}
	quoted := make([]string, len(out))
	for i, a := range out {
		quoted[i] = quoteCommandArg(a)
	}
	return "filedo " + strings.Join(quoted, " ")
}

// recordResumeNext attaches uniform resume guidance to the current run's
// structured answer (`next.resumable`, `next.allowOption`, `next.suggestedCommand`).
func recordResumeNext(hint string) {
	if strings.TrimSpace(hint) == "" {
		hint = "Re-run with --resume to continue from the saved checkpoint."
	}
	runNext(outcomeNext{
		Retryable:        true,
		Resumable:        true,
		AllowOption:      "--resume",
		SuggestedCommand: buildResumeSuggestedCommand(activeRawDispatchArgs()),
		Hint:             hint,
	})
}
