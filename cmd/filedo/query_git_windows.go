package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	queryGitDefaultLimit = 10
	queryGitMaxLimit     = 100
	queryGitTimeout      = 4 * time.Second
)

type queryGitCommit struct {
	Hash    string `json:"hash"`
	Date    string `json:"committedAt"`
	Subject string `json:"subject"`
}

func queryGit(ctx context.Context, args []string) (map[string]any, []string, error) {
	rawPath, limit, err := queryGitArgs(args)
	if err != nil {
		return nil, nil, err
	}
	path, err := filepath.Abs(rawPath)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve the file path: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, preRunError(err)
	}
	if info != nil && info.IsDir() {
		return nil, nil, exitClassf(10, "query git needs one file path")
	}

	git, err := exec.LookPath("git.exe")
	if err != nil {
		return map[string]any{"gitStatus": "missing-git"}, nil, exitClassf(11, "Git for Windows is unavailable on PATH")
	}
	ctx, cancel := context.WithTimeout(ctx, queryGitTimeout)
	defer cancel()
	dir := filepath.Dir(path)
	inside, err := runQueryGit(ctx, git, dir, "rev-parse", "--is-inside-work-tree")
	var gitError *exec.ExitError
	if (err == nil && strings.TrimSpace(inside) != "true") ||
		(errors.As(err, &gitError) && bytes.HasPrefix(gitError.Stderr, []byte("fatal: not a git repository"))) {
		return map[string]any{"gitStatus": "not-worktree"}, nil, exitClassf(11, "The file's parent is outside a Git worktree")
	}
	if err != nil {
		return nil, nil, queryGitError(err)
	}

	repoRoot := ""
	if rootOut, rerr := runQueryGit(ctx, git, dir, "rev-parse", "--show-toplevel"); rerr == nil {
		if trimmed := strings.TrimSpace(rootOut); trimmed != "" {
			repoRoot = filepath.Clean(filepath.FromSlash(trimmed))
		}
	} else if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}

	branch := ""
	if brOut, berr := runQueryGit(ctx, git, dir, "symbolic-ref", "--quiet", "--short", "HEAD"); berr == nil {
		branch = strings.TrimSpace(brOut)
	} else if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if branch == "" {
		if brOut, berr := runQueryGit(ctx, git, dir, "rev-parse", "--abbrev-ref", "HEAD"); berr == nil {
			branch = strings.TrimSpace(brOut)
		} else if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
	}

	var dirty bool
	reason := queryGitStatusGuard(ctx, git, dir)
	if reason == "" {
		stOut, serr := runQueryGit(ctx, git, dir, "status", "--porcelain=v1", "--", filepath.Base(path))
		if serr != nil {
			reason = "status-failed"
		} else {
			dirty = strings.TrimSpace(stOut) != ""
		}
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}

	log, err := runQueryGit(ctx, git, dir, "log", "HEAD", "--follow", "--max-count="+strconv.Itoa(limit),
		"--no-ext-diff", "--no-textconv", "--no-notes", "--no-color", "--encoding=UTF-8",
		"--format=%H%x1f%cI%x1f%s", "--", filepath.Base(path))
	if err != nil {
		if !(errors.As(err, &gitError) && bytes.HasPrefix(gitError.Stderr, []byte("fatal: bad revision 'HEAD'"))) {
			return nil, nil, queryGitError(err)
		}
		// In an unborn worktree Git has no HEAD to log.
		log = ""
	}

	commits := make([]queryGitCommit, 0)
	if log != "" {
		for _, line := range strings.Split(strings.TrimSuffix(log, "\n"), "\n") {
			fields := strings.SplitN(strings.TrimSuffix(line, "\r"), "\x1f", 3)
			if len(fields) != 3 || (len(fields[0]) != 40 && len(fields[0]) != 64) {
				return nil, nil, errors.New("Git returned an unrecognized history record")
			}
			commits = append(commits, queryGitCommit{Hash: fields[0], Date: fields[1], Subject: fields[2]})
		}
	}
	status := "history"
	if len(commits) == 0 {
		status = "no-history"
	}
	runNumber("total", len(commits))
	runNumber("matched", len(commits))

	header := fmt.Sprintf("%d local commits for %q", len(commits), path)
	meta := make([]string, 0, 2)
	if branch != "" {
		meta = append(meta, "branch "+branch)
	}
	if reason != "" {
		meta = append(meta, "working tree status unknown")
	} else if dirty {
		meta = append(meta, "uncommitted changes")
	} else {
		meta = append(meta, "clean")
	}
	if len(meta) > 0 {
		header += " (" + strings.Join(meta, ", ") + ")"
	}
	lines := []string{header}
	for _, commit := range commits {
		lines = append(lines, fmt.Sprintf("%s  %s  %q", commit.Hash, commit.Date, commit.Subject))
	}
	data := map[string]any{
		"gitStatus": status,
		"path":      path,
		"commits":   commits,
	}
	if reason == "" {
		data["dirty"] = dirty
	} else {
		data["dirtyReason"] = reason
	}
	if repoRoot != "" {
		data["repoRoot"] = repoRoot
	}
	if branch != "" {
		data["branch"] = branch
	}
	return data, lines, nil
}

func queryGitArgs(args []string) (string, int, error) {
	limit := queryGitDefaultLimit
	if len(args) > 0 && strings.EqualFold(args[0], "--limit") {
		if len(args) < 2 {
			return "", 0, exitClassf(10, "--limit needs a number")
		}
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 || n > queryGitMaxLimit {
			return "", 0, exitClassf(10, "--limit must be between 1 and %d", queryGitMaxLimit)
		}
		limit, args = n, args[2:]
	}
	literal := len(args) > 0 && args[0] == "--"
	if literal {
		args = args[1:]
	}
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" || (!literal && strings.HasPrefix(args[0], "-")) {
		return "", 0, exitClassf(10, "Expected query git [--limit N] [--] <file>")
	}
	return args[0], limit, nil
}

// Status can run filters even with optional locks disabled. List names only:
// no match is a successful list, and values cannot forge scope records.
func queryGitStatusGuard(ctx context.Context, git, dir string) string {
	keys, err := runQueryGit(ctx, git, dir, "config", "--includes", "--show-scope", "--null", "--name-only", "--list")
	if err != nil || keys == "" {
		return "config-unavailable"
	}
	for keys != "" {
		scope, rest, ok := strings.Cut(keys, "\x00")
		key, tail, complete := strings.Cut(rest, "\x00")
		if !ok || !complete || key == "" {
			return "config-unavailable"
		}
		switch scope {
		case "local", "worktree":
			if strings.HasPrefix(key, "filter.") {
				return "repository-filter"
			}
		case "global", "system", "command":
		default:
			return "config-unavailable"
		}
		keys = tail
	}
	return ""
}

func runQueryGit(ctx context.Context, git, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, git, append([]string{"--no-optional-locks", "--no-pager", "--literal-pathspecs", "-c", "log.showSignature=false", "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = dir
	cmd.WaitDelay = 200 * time.Millisecond
	// Honor the path argument even when the caller runs inside a different Git worktree.
	env := os.Environ()
	localEnv := env[:0]
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE":
			continue
		}
		if !strings.HasPrefix(key, "GIT_TRACE") {
			localEnv = append(localEnv, entry)
		}
	}
	cmd.Env = append(localEnv, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0",
		"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "LC_ALL=C", "LANGUAGE=C")

	var data, stderr queryGitBuffer
	cmd.Stdout, cmd.Stderr = &data, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if data.truncated {
		return "", errors.New("Git history exceeded the output limit; rerun with a smaller --limit")
	}
	if failure, ok := err.(*exec.ExitError); ok {
		failure.Stderr = stderr.buf.Bytes()
	}
	return data.buf.String(), err
}

type queryGitBuffer struct {
	buf       bytes.Buffer
	truncated bool
}

func (b *queryGitBuffer) Write(p []byte) (int, error) {
	const maxOutput = 1 << 20
	n := len(p)
	remaining := maxOutput - b.buf.Len()
	if n > remaining {
		b.truncated = true
		p = p[:remaining]
	}
	_, _ = b.buf.Write(p)
	return n, nil
}

func queryGitError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("local Git history query exceeded %s: %w", queryGitTimeout, err)
	}
	var failure *exec.ExitError
	if errors.As(err, &failure) {
		text := strings.TrimSpace(string(failure.Stderr))
		if len(text) > 512 {
			text = text[:512]
		}
		return fmt.Errorf("Git history query failed: %q", text)
	}
	return fmt.Errorf("Git history query failed: %w", err)
}
