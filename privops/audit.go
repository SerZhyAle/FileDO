package privops

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"filedo/cmdmask"
)

const (
	// AuditFolder is the dedicated privileged audit log directory under dataDir.
	AuditFolder = "priv-audit"
	// AuditDayLayout formats UTC daily audit filenames (YYYYMMDD.jsonl).
	AuditDayLayout = "20060102"
	// AuditExt is the daily JSONL audit file extension.
	AuditExt = ".jsonl"
	// AuditOverExt holds the overflow counter for a full day.
	AuditOverExt = ".over"
	// AuditRetentionDays is the rolling retention window for audit files.
	AuditRetentionDays = 14
	// AuditDailyLimit is the default 5 MiB per-day file limit.
	AuditDailyLimit int64 = 5 << 20

	// Audit entry phases.
	PhasePre     = "pre"
	PhasePost    = "post"
	PhaseRefused = "refused"
	PhaseLogFull = "log-full"

	// Standard audit entry outcomes.
	OutcomeAsked     = "asked"
	OutcomeSucceeded = "succeeded"
	OutcomeFailed    = "failed"
	OutcomeRefused   = "refused"
	OutcomeLogFull   = "log-full"

	auditScannerMaxBytes = 1 << 20
	redactedMark         = "***"
)

// ErrAuditLogFull is returned when the daily audit log reached its size cap.
var ErrAuditLogFull = errors.New("the privileged audit log of this day is full")

// AuditEntry is one line in <dataDir>/priv-audit/YYYYMMDD.jsonl.
type AuditEntry struct {
	T             time.Time `json:"t"`
	Phase         string    `json:"phase"`
	Category      Category  `json:"category,omitempty"`
	Action        string    `json:"action,omitempty"`
	CallerSID     string    `json:"callerSid,omitempty"`
	CallerProgram string    `json:"callerProgram,omitempty"`
	Target        string    `json:"target,omitempty"`
	Checksum      string    `json:"checksum,omitempty"`
	Summary       string    `json:"summary,omitempty"`
	Outcome       string    `json:"outcome,omitempty"`
	RollbackID    string    `json:"rollbackId,omitempty"`
	Skipped       int       `json:"skipped,omitempty"`
}

// SanitizeSummary masks any explicit secret values (longest-first) and then
// applies cmdmask.Mask so raw passwords, tokens, or keys are never logged.
func SanitizeSummary(summary string, secretValues ...string) string {
	s := replaceExplicitSecrets(summary, secretValues)
	return cmdmask.Mask(s)
}

// MaskEnvValue redacts the value of an environment variable for audit logging.
// Sensitive variable names always become "***"; non-sensitive names still pass
// through cmdmask.Mask to catch secret-shaped values such as tokens or JWTs.
func MaskEnvValue(name, value string) string {
	if cmdmask.SensitiveName(name) {
		return redactedMark
	}
	if value == "" {
		return ""
	}
	prefix := name + "="
	masked := cmdmask.Mask(prefix + value)
	if strings.HasPrefix(masked, prefix) {
		return masked[len(prefix):]
	}
	return cmdmask.Mask(value)
}

// FormatMaskedArgs formats a literal argument slice into a single masked audit
// summary string.
func FormatMaskedArgs(args []string, secretValues ...string) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, len(args))
	for i, arg := range args {
		s := replaceExplicitSecrets(arg, secretValues)
		if strings.ContainsAny(s, " \t\"") {
			parts[i] = strconv.Quote(s)
		} else {
			parts[i] = s
		}
	}
	return cmdmask.Mask(strings.Join(parts, " "))
}

// SanitizeAuditEntry normalizes timestamp to UTC and redacts Summary and Target.
func SanitizeAuditEntry(e AuditEntry, secretValues ...string) AuditEntry {
	if !e.T.IsZero() {
		e.T = e.T.UTC()
	}
	if e.Target != "" {
		e.Target = SanitizeSummary(e.Target, secretValues...)
	}
	if e.Summary != "" {
		e.Summary = SanitizeSummary(e.Summary, secretValues...)
	}
	return e
}

func replaceExplicitSecrets(s string, secretValues []string) string {
	if s == "" || len(secretValues) == 0 {
		return s
	}
	var cleaned []string
	for _, v := range secretValues {
		if v != "" {
			cleaned = append(cleaned, v)
		}
	}
	if len(cleaned) == 0 {
		return s
	}
	sort.Slice(cleaned, func(i, j int) bool {
		return len(cleaned[i]) > len(cleaned[j])
	})
	for _, secret := range cleaned {
		s = strings.ReplaceAll(s, secret, redactedMark)
	}
	return s
}

// AuditLog is a fail-closed, daily-rotated JSONL audit store under priv-audit/.
type AuditLog struct {
	dir   string
	now   func() time.Time
	limit int64

	mu  sync.Mutex
	day string
}

// OpenAuditLog opens the audit log using the default 5 MiB daily cap and runs
// initial retention/overflow tidying. The log is returned even when tidy fails
// so subsequent writes continue attempting to fail closed cleanly.
func OpenAuditLog(dir string, now func() time.Time) (*AuditLog, error) {
	return OpenAuditLogWithLimit(dir, AuditDailyLimit, now)
}

// OpenAuditLogWithLimit opens an audit log with an explicit daily byte limit.
func OpenAuditLogWithLimit(dir string, limit int64, now func() time.Time) (*AuditLog, error) {
	if now == nil {
		now = time.Now
	}
	if limit <= 0 {
		limit = AuditDailyLimit
	}
	l := &AuditLog{dir: dir, now: now, limit: limit}
	return l, l.Tidy()
}

// Tidy removes files older than 14 days and rolls prior-day .over counters into
// today's log file.
func (l *AuditLog) Tidy() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.newDayLocked(l.now().UTC())
}

// RunTidy tidies the audit directory periodically until ctx is cancelled.
func (l *AuditLog) RunTidy(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			_ = l.Tidy()
		}
	}
}

func (l *AuditLog) newDayLocked(now time.Time) error {
	now = now.UTC()
	day := now.Format(AuditDayLayout)
	if day == l.day {
		return nil
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return err
	}
	oldest := now.AddDate(0, 0, -AuditRetentionDays).Format(AuditDayLayout)
	for _, e := range entries {
		name := e.Name()
		ext := filepath.Ext(name)
		if ext != AuditExt && ext != AuditOverExt {
			continue
		}
		of := strings.TrimSuffix(name, ext)
		if _, err := time.Parse(AuditDayLayout, of); err != nil {
			continue
		}
		path := filepath.Join(l.dir, name)
		switch {
		case of < oldest:
			if err := os.Remove(path); err != nil {
				return err
			}
		case ext == AuditOverExt && of < day:
			if n := readOverCount(path); n > 0 {
				marker := AuditEntry{
					T:       now,
					Phase:   PhaseLogFull,
					Outcome: OutcomeLogFull,
					Skipped: n,
				}
				if err := l.writeRawLocked(day, marker); err != nil {
					return err
				}
			}
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	l.day = day
	return nil
}

// WritePre writes a mandatory pre-execution audit entry. Callers must NOT
// execute any privileged mutation when WritePre returns an error.
func (l *AuditLog) WritePre(entry AuditEntry, secretValues ...string) error {
	entry.Phase = PhasePre
	if entry.Outcome == "" {
		entry.Outcome = OutcomeAsked
	}
	return l.append(entry, secretValues...)
}

// WritePost writes a post-execution audit outcome entry.
func (l *AuditLog) WritePost(entry AuditEntry, secretValues ...string) error {
	entry.Phase = PhasePost
	return l.append(entry, secretValues...)
}

// WriteRefused writes a refusal audit entry.
func (l *AuditLog) WriteRefused(entry AuditEntry, secretValues ...string) error {
	entry.Phase = PhaseRefused
	if entry.Outcome == "" {
		entry.Outcome = OutcomeRefused
	}
	return l.append(entry, secretValues...)
}

func (l *AuditLog) append(entry AuditEntry, secretValues ...string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now().UTC()
	if err := l.newDayLocked(now); err != nil {
		return err
	}
	if entry.T.IsZero() {
		entry.T = now
	}
	entry = SanitizeAuditEntry(entry, secretValues...)
	day := now.Format(AuditDayLayout)
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}

	logPath := filepath.Join(l.dir, day+AuditExt)
	var size int64
	switch st, err := os.Stat(logPath); {
	case err == nil:
		size = st.Size()
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}

	overPath := filepath.Join(l.dir, day+AuditOverExt)
	_, overErr := os.Stat(overPath)
	full := overErr == nil

	marker := AuditEntry{T: now, Phase: PhaseLogFull, Outcome: OutcomeLogFull}
	markerBytes, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	reserve := int64(len(markerBytes) + 1)

	if !full && size+int64(len(data))+1 <= l.limit-reserve {
		return l.writeBytesLocked(logPath, data)
	}

	n := 0
	if full {
		n = readOverCount(overPath)
	} else {
		if err := l.writeBytesLocked(logPath, markerBytes); err != nil {
			return err
		}
	}
	if err := os.WriteFile(overPath, []byte(strconv.Itoa(n+1)), 0o600); err != nil {
		return err
	}
	return ErrAuditLogFull
}

func (l *AuditLog) writeRawLocked(day string, entry AuditEntry) error {
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return l.writeBytesLocked(filepath.Join(l.dir, day+AuditExt), data)
}

func (l *AuditLog) writeBytesLocked(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	line := make([]byte, len(data)+1)
	copy(line, data)
	line[len(data)] = '\n'
	_, writeErr := f.Write(line)
	syncErr := f.Sync()
	closeErr := f.Close()
	return errors.Join(writeErr, syncErr, closeErr)
}

func readOverCount(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return n
}

// ReadAudit reads all daily JSONL audit files under dir in chronological order.
// Missing or empty directories return an empty slice with nil error.
func ReadAudit(dir string) (entries []AuditEntry, damaged int, err error) {
	entries = []AuditEntry{}
	if _, statErr := os.Stat(dir); errors.Is(statErr, fs.ErrNotExist) {
		return entries, 0, nil
	}
	names, err := filepath.Glob(filepath.Join(dir, "*"+AuditExt))
	if err != nil {
		return entries, 0, err
	}
	slices.Sort(names)
	for _, name := range names {
		f, err := os.Open(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return entries, damaged, err
		}
		s := bufio.NewScanner(f)
		s.Buffer(make([]byte, 64<<10), auditScannerMaxBytes)
		for s.Scan() {
			raw := s.Bytes()
			if len(raw) == 0 {
				continue
			}
			var e AuditEntry
			if json.Unmarshal(raw, &e) != nil {
				damaged++
				continue
			}
			entries = append(entries, e)
		}
		if err := errors.Join(s.Err(), f.Close()); err != nil {
			return entries, damaged, err
		}
	}
	return entries, damaged, nil
}
