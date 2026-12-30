//go:build windows

package shellops

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"filedo/cmdmask"
	"filedo/lazyre"

	"golang.org/x/sys/windows"
)

// Clipboard format identifiers, limits, modes, and privacy format names
// conforming to CLIPBOARD-GUARD 0.13 (rules 1, 2, 3, 6 and amendment I).
const (
	CFUnicodeText uint32 = 13
	CFHDrop       uint32 = 15

	ClipboardOpenAttempts   = 12
	ClipboardOpenRetryDelay = 15 * time.Millisecond

	DefaultClipboardMaxBytes = 1 << 20  // 1 MiB
	MaxClipboardBytesCeiling = 16 << 20 // 16 MiB
	DefaultClipboardMaxFiles = 1000
	MaxClipboardFilesCeiling = 1000

	ClipboardFormatAuto  = "auto"
	ClipboardFormatText  = "text"
	ClipboardFormatFiles = "files"
	ClipboardFormatEmpty = "empty"

	SecretModeWarn   = "warn"
	SecretModeRefuse = "refuse"
	SecretModeMask   = "mask"

	ClipboardFormatHistoryExclude = "CanIncludeInClipboardHistory"
	ClipboardFormatCloudExclude   = "CanUploadToCloudClipboard"
	ClipboardFormatMonitorExclude = "ExcludeClipboardContentFromMonitorProcessing"
	ClipboardFormatViewerIgnore   = "Clipboard Viewer Ignore"

	clipGMEMMoveable = 0x0002
	clipHWNDMessage  = ^uintptr(2) // HWND_MESSAGE = (HWND)-3
	clipHDropCount   = 0xFFFFFFFF
)

var (
	clipUser32DLL   = windows.NewLazySystemDLL("user32.dll")
	clipKernel32DLL = windows.NewLazySystemDLL("kernel32.dll")
	clipShell32DLL  = windows.NewLazySystemDLL("shell32.dll")

	clipProcCreateWindowExW          = clipUser32DLL.NewProc("CreateWindowExW")
	clipProcDestroyWindow            = clipUser32DLL.NewProc("DestroyWindow")
	clipProcOpenClipboard            = clipUser32DLL.NewProc("OpenClipboard")
	clipProcCloseClipboard           = clipUser32DLL.NewProc("CloseClipboard")
	clipProcEmptyClipboard           = clipUser32DLL.NewProc("EmptyClipboard")
	clipProcGetClipboardData         = clipUser32DLL.NewProc("GetClipboardData")
	clipProcSetClipboardData         = clipUser32DLL.NewProc("SetClipboardData")
	clipProcIsClipboardFormatAvail   = clipUser32DLL.NewProc("IsClipboardFormatAvailable")
	clipProcRegisterClipboardFormatW = clipUser32DLL.NewProc("RegisterClipboardFormatW")

	clipProcGlobalAlloc   = clipKernel32DLL.NewProc("GlobalAlloc")
	clipProcGlobalLock    = clipKernel32DLL.NewProc("GlobalLock")
	clipProcGlobalUnlock  = clipKernel32DLL.NewProc("GlobalUnlock")
	clipProcGlobalFree    = clipKernel32DLL.NewProc("GlobalFree")
	clipProcGlobalSize    = clipKernel32DLL.NewProc("GlobalSize")
	clipProcRtlMoveMemory = clipKernel32DLL.NewProc("RtlMoveMemory")

	clipProcDragQueryFileW = clipShell32DLL.NewProc("DragQueryFileW")

	clipErrOp    = errors.New("shellops: windows clipboard operation failed")
	clipErrOwner = errors.New("shellops: cannot create clipboard owner window")
)

type clipSecretRule struct {
	category string
	re       *lazyre.Regexp
	repl     string
}

// High-signal secret detectors compiled lazily on first use (lazy-init safe).
var clipSecretRules = []clipSecretRule{
	{
		category: "pem_private_key",
		re:       lazyre.New(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`),
		repl:     "***",
	},
	{
		category: "aws_access_key",
		re:       lazyre.New(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
		repl:     "***",
	},
	{
		category: "github_token",
		re:       lazyre.New(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b|\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
		repl:     "***",
	},
	{
		category: "jwt_token",
		re:       lazyre.New(`\beyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\b`),
		repl:     "***",
	},
	{
		category: "bearer_token",
		re:       lazyre.New(`(?i)(\b(?:authorization\s*:\s*)?bearer\s+)[A-Za-z0-9+/=._~-]{8,}`),
		repl:     "${1}***",
	},
	{
		category: "api_token",
		re:       lazyre.New(`\b(?:sk-[A-Za-z0-9_-]{16,}|xox[a-z]-[A-Za-z0-9-]{10,}|AIza[0-9A-Za-z_-]{35})\b`),
		repl:     "***",
	},
	{
		category: "password_assignment",
		re:       lazyre.New(`(?i)(\b(?:password|passwd|pwd|passphrase|secret|api[_-]?key|access[_-]?token|auth[_-]?token)\s*[:=]\s*)(?:["'][^"']*["']|[^\s"'&;]{4,})`),
		repl:     "${1}***",
	},
}

type clipPrivacyFlag struct {
	name  string
	value uint32
}

var clipPrivacyFlags = []clipPrivacyFlag{
	{name: ClipboardFormatHistoryExclude, value: 0},
	{name: ClipboardFormatCloudExclude, value: 0},
	{name: ClipboardFormatMonitorExclude, value: 0},
	{name: ClipboardFormatViewerIgnore, value: 1},
}

// dropFilesHeader mirrors the 20-byte Win32 DROPFILES structure.
type dropFilesHeader struct {
	pFiles uint32
	ptX    int32
	ptY    int32
	fNC    uint32
	fWide  uint32
}

const clipDropFilesHeaderSize = 20

// ClipboardBackend abstracts low-level Win32 clipboard operations so unit
// tests run deterministically without touching the live desktop clipboard.
type ClipboardBackend interface {
	LockThread() func()
	CreateOwner() (uintptr, error)
	DestroyOwner(hwnd uintptr)
	Open(hwnd uintptr) error
	Close()
	Empty() error
	IsFormatAvailable(format uint32) bool
	RegisterFormat(name string) (uint32, error)
	// GetRawData checks GlobalSize against maxBytes before GlobalLock/copying.
	GetRawData(format uint32, maxBytes int) (rawSize int, data []byte, err error)
	SetRawData(format uint32, data []byte) error
	// GetHDropFiles checks entry count against maxFiles before reading paths.
	GetHDropFiles(maxFiles int) (count int, files []string, err error)
	Sleep(d time.Duration)
}

var (
	clipboardBackendMu      sync.RWMutex
	defaultClipboardBackend ClipboardBackend = win32ClipboardBackend{}
)

// SetClipboardBackend replaces the package-level clipboard backend (nil resets
// to the default Win32 backend) and returns a restore function.
func SetClipboardBackend(b ClipboardBackend) func() {
	clipboardBackendMu.Lock()
	prev := defaultClipboardBackend
	if b == nil {
		defaultClipboardBackend = win32ClipboardBackend{}
	} else {
		defaultClipboardBackend = b
	}
	clipboardBackendMu.Unlock()
	return func() {
		clipboardBackendMu.Lock()
		defaultClipboardBackend = prev
		clipboardBackendMu.Unlock()
	}
}

func currentClipboardBackend() ClipboardBackend {
	clipboardBackendMu.RLock()
	b := defaultClipboardBackend
	clipboardBackendMu.RUnlock()
	if b == nil {
		return win32ClipboardBackend{}
	}
	return b
}

// ClipboardReadRequest configures a guarded local clipboard read.
type ClipboardReadRequest struct {
	Format     string `json:"format,omitempty"`
	MaxBytes   int    `json:"maxBytes,omitempty"`
	MaxFiles   int    `json:"maxFiles,omitempty"`
	SecretMode string `json:"secretMode,omitempty"`
}

// ClipboardReadResult reports the outcome of a guarded local clipboard read.
// Never log Text when SecretWarning is true.
type ClipboardReadResult struct {
	Format           string   `json:"format"`
	Empty            bool     `json:"empty"`
	Text             string   `json:"text,omitempty"`
	Files            []string `json:"files,omitempty"`
	ByteCount        int      `json:"byteCount"`
	FileCount        int      `json:"fileCount"`
	MaxBytes         int      `json:"maxBytes"`
	MaxFiles         int      `json:"maxFiles"`
	SecretMode       string   `json:"secretMode"`
	SecretWarning    bool     `json:"secretWarning,omitempty"`
	SecretCategory   string   `json:"secretCategory,omitempty"`
	SecretCategories []string `json:"secretCategories,omitempty"`
	Masked           bool     `json:"masked,omitempty"`
	OpenAttempts     int      `json:"openAttempts"`
}

// ClipboardWriteRequest configures a guarded local clipboard write.
type ClipboardWriteRequest struct {
	Format     string   `json:"format,omitempty"`
	Text       string   `json:"text,omitempty"`
	Files      []string `json:"files,omitempty"`
	MaxBytes   int      `json:"maxBytes,omitempty"`
	MaxFiles   int      `json:"maxFiles,omitempty"`
	SecretMode string   `json:"secretMode,omitempty"`
	Private    bool     `json:"private,omitempty"`
	DryRun     bool     `json:"dryRun,omitempty"`
}

// ClipboardWriteResult reports the validated, previewed, or executed write outcome.
type ClipboardWriteResult struct {
	Format           string   `json:"format"`
	ByteCount        int      `json:"byteCount"`
	FileCount        int      `json:"fileCount"`
	MaxBytes         int      `json:"maxBytes"`
	MaxFiles         int      `json:"maxFiles"`
	SecretMode       string   `json:"secretMode"`
	SecretWarning    bool     `json:"secretWarning,omitempty"`
	SecretCategory   string   `json:"secretCategory,omitempty"`
	SecretCategories []string `json:"secretCategories,omitempty"`
	Private          bool     `json:"private,omitempty"`
	PrivacyFormats   []string `json:"privacyFormats,omitempty"`
	DryRun           bool     `json:"dryRun"`
	Written          bool     `json:"written"`
	OpenAttempts     int      `json:"openAttempts"`
}

// ClipboardClearRequest configures clearing the local clipboard.
type ClipboardClearRequest struct {
	DryRun bool `json:"dryRun,omitempty"`
}

// ClipboardClearResult reports the previewed or executed clear outcome.
type ClipboardClearResult struct {
	DryRun       bool `json:"dryRun"`
	Cleared      bool `json:"cleared"`
	OpenAttempts int  `json:"openAttempts"`
}

// ReadClipboard reads plain text or a file list from the active clipboard backend.
func ReadClipboard(req ClipboardReadRequest) (ClipboardReadResult, error) {
	return ReadClipboardWithBackend(req, currentClipboardBackend())
}

// ReadClipboardWithBackend reads plain text or a file list using backend.
func ReadClipboardWithBackend(req ClipboardReadRequest, backend ClipboardBackend) (ClipboardReadResult, error) {
	if backend == nil {
		return ClipboardReadResult{}, fmt.Errorf("%w: clipboard backend is nil", ErrInvalidTarget)
	}
	format, err := clipNormalizeReadFormat(req.Format)
	if err != nil {
		return ClipboardReadResult{}, err
	}
	maxBytes, err := clipResolveMaxBytes(req.MaxBytes)
	if err != nil {
		return ClipboardReadResult{}, err
	}
	maxFiles, err := clipResolveMaxFiles(req.MaxFiles)
	if err != nil {
		return ClipboardReadResult{}, err
	}
	secretMode, err := clipNormalizeSecretMode(req.SecretMode)
	if err != nil {
		return ClipboardReadResult{}, err
	}

	res := ClipboardReadResult{
		Format:     ClipboardFormatEmpty,
		MaxBytes:   maxBytes,
		MaxFiles:   maxFiles,
		SecretMode: secretMode,
	}

	var readText string
	var readFiles []string
	var detectedFormat string

	err = clipWithOpen(backend, &res.OpenAttempts, func() error {
		switch format {
		case ClipboardFormatAuto:
			if backend.IsFormatAvailable(CFHDrop) {
				detectedFormat = ClipboardFormatFiles
			} else if backend.IsFormatAvailable(CFUnicodeText) {
				detectedFormat = ClipboardFormatText
			} else {
				return nil
			}
		case ClipboardFormatFiles:
			if !backend.IsFormatAvailable(CFHDrop) {
				return nil
			}
			detectedFormat = ClipboardFormatFiles
		case ClipboardFormatText:
			if !backend.IsFormatAvailable(CFUnicodeText) {
				return nil
			}
			detectedFormat = ClipboardFormatText
		}

		if detectedFormat == ClipboardFormatFiles {
			count, files, fErr := backend.GetHDropFiles(maxFiles)
			if fErr != nil {
				if errors.Is(fErr, ErrOversized) {
					return fErr
				}
				return fmt.Errorf("%w: cannot read clipboard file list: %v", clipErrOp, fErr)
			}
			if count > maxFiles {
				return fmt.Errorf("%w: clipboard file list has %d entries, exceeds cap %d", ErrOversized, count, maxFiles)
			}
			readFiles = files
			return nil
		}

		maxUTF16Bytes := maxBytes*2 + 2
		rawSize, raw, rErr := backend.GetRawData(CFUnicodeText, maxUTF16Bytes)
		if rErr != nil {
			if errors.Is(rErr, ErrOversized) {
				return rErr
			}
			return fmt.Errorf("%w: cannot read clipboard text: %v", clipErrOp, rErr)
		}
		if rawSize > maxUTF16Bytes {
			return fmt.Errorf("%w: clipboard text size %d bytes exceeds cap %d bytes", ErrOversized, rawSize, maxUTF16Bytes)
		}
		readText = clipDecodeUTF16LE(raw)
		if len(readText) > maxBytes {
			return fmt.Errorf("%w: clipboard text length %d bytes exceeds cap %d bytes", ErrOversized, len(readText), maxBytes)
		}
		return nil
	})
	if err != nil {
		return res, err
	}

	if detectedFormat == "" {
		res.Empty = true
		res.Format = ClipboardFormatEmpty
		return res, nil
	}

	res.Format = detectedFormat
	if detectedFormat == ClipboardFormatFiles {
		res.Files = readFiles
		res.FileCount = len(readFiles)
		return res, nil
	}

	// Secret detection and redaction run after CloseClipboard.
	res.ByteCount = len(readText)
	cats := DetectClipboardSecrets(readText)
	if len(cats) > 0 {
		res.SecretWarning = true
		res.SecretCategory = cats[0]
		res.SecretCategories = cats
		switch secretMode {
		case SecretModeRefuse:
			return res, fmt.Errorf("%w: matched categories %s", ErrSecretDetected, strings.Join(cats, ", "))
		case SecretModeMask:
			res.Text = redactClipboardSecrets(readText)
			res.ByteCount = len(res.Text)
			res.Masked = true
			return res, nil
		}
	}

	res.Text = readText
	return res, nil
}

// WriteClipboard writes plain text or a file list to the active clipboard backend.
func WriteClipboard(req ClipboardWriteRequest) (ClipboardWriteResult, error) {
	return WriteClipboardWithBackend(req, currentClipboardBackend())
}

// WriteClipboardWithBackend writes plain text or a file list using backend.
func WriteClipboardWithBackend(req ClipboardWriteRequest, backend ClipboardBackend) (ClipboardWriteResult, error) {
	if backend == nil {
		return ClipboardWriteResult{}, fmt.Errorf("%w: clipboard backend is nil", ErrInvalidTarget)
	}
	maxBytes, err := clipResolveMaxBytes(req.MaxBytes)
	if err != nil {
		return ClipboardWriteResult{}, err
	}
	maxFiles, err := clipResolveMaxFiles(req.MaxFiles)
	if err != nil {
		return ClipboardWriteResult{}, err
	}
	secretMode, err := clipNormalizeSecretMode(req.SecretMode)
	if err != nil {
		return ClipboardWriteResult{}, err
	}
	if secretMode == SecretModeMask {
		return ClipboardWriteResult{}, fmt.Errorf("%w: secret mode %q is read-only and cannot be used for writes", ErrInvalidTarget, SecretModeMask)
	}

	format, err := clipNormalizeWriteFormat(req)
	if err != nil {
		return ClipboardWriteResult{}, err
	}

	res := ClipboardWriteResult{
		Format:     format,
		MaxBytes:   maxBytes,
		MaxFiles:   maxFiles,
		SecretMode: secretMode,
		Private:    req.Private,
		DryRun:     req.DryRun,
	}
	if req.Private {
		res.PrivacyFormats = clipPrivacyFormatNames()
	}

	var payloadFormat uint32
	var payloadBytes []byte

	switch format {
	case ClipboardFormatText:
		if hasControlOrNul(req.Text) {
			return res, fmt.Errorf("%w: clipboard text contains NUL byte", ErrInvalidTarget)
		}
		normalized := clipNormalizeCRLF(req.Text)
		if len(normalized) > maxBytes {
			return res, fmt.Errorf("%w: clipboard text length %d bytes exceeds cap %d bytes", ErrOversized, len(normalized), maxBytes)
		}
		res.ByteCount = len(normalized)

		// Secret check runs before opening the clipboard.
		cats := DetectClipboardSecrets(normalized)
		if len(cats) > 0 {
			res.SecretWarning = true
			res.SecretCategory = cats[0]
			res.SecretCategories = cats
			if secretMode == SecretModeRefuse {
				return res, fmt.Errorf("%w: matched categories %s", ErrSecretDetected, strings.Join(cats, ", "))
			}
		}

		payloadFormat = CFUnicodeText
		payloadBytes, err = clipEncodeUTF16LE(normalized)
		if err != nil {
			return res, err
		}

	case ClipboardFormatFiles:
		if len(req.Files) == 0 {
			return res, fmt.Errorf("%w: clipboard file list is empty", ErrInvalidTarget)
		}
		if len(req.Files) > maxFiles {
			return res, fmt.Errorf("%w: clipboard file list has %d entries, exceeds cap %d", ErrOversized, len(req.Files), maxFiles)
		}
		cleaned := make([]string, 0, len(req.Files))
		for _, f := range req.Files {
			if hasAnyControlChar(f) {
				return res, fmt.Errorf("%w: file path contains control character", ErrInvalidTarget)
			}
			trimmed := strings.TrimSpace(f)
			if trimmed == "" {
				return res, fmt.Errorf("%w: file list contains an empty path", ErrInvalidTarget)
			}
			if IsRawDevicePath(trimmed) {
				return res, fmt.Errorf("%w: raw device path %q is blocked", ErrRefused, trimmed)
			}
			cleaned = append(cleaned, trimmed)
		}
		payloadFormat = CFHDrop
		payloadBytes = encodeDropFilesBytes(cleaned)
		if len(payloadBytes) > MaxClipboardBytesCeiling {
			return res, fmt.Errorf("%w: encoded CF_HDROP size %d bytes exceeds ceiling %d bytes", ErrOversized, len(payloadBytes), MaxClipboardBytesCeiling)
		}
		res.FileCount = len(cleaned)
		res.ByteCount = len(payloadBytes)
	}

	if req.DryRun {
		return res, nil
	}

	err = clipWithOpen(backend, &res.OpenAttempts, func() error {
		if eErr := backend.Empty(); eErr != nil {
			return eErr
		}
		if sErr := backend.SetRawData(payloadFormat, payloadBytes); sErr != nil {
			return sErr
		}
		if req.Private {
			for _, pf := range clipPrivacyFlags {
				regID, rErr := backend.RegisterFormat(pf.name)
				if rErr != nil {
					return fmt.Errorf("%w: cannot register privacy format %q: %v", clipErrOp, pf.name, rErr)
				}
				var dword [4]byte
				binary.LittleEndian.PutUint32(dword[:], pf.value)
				if sErr := backend.SetRawData(regID, dword[:]); sErr != nil {
					return fmt.Errorf("%w: cannot set privacy format %q: %v", clipErrOp, pf.name, sErr)
				}
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	res.Written = true
	return res, nil
}

// ClearClipboard empties the active clipboard backend unless DryRun is set.
func ClearClipboard(req ClipboardClearRequest) (ClipboardClearResult, error) {
	return ClearClipboardWithBackend(req, currentClipboardBackend())
}

// ClearClipboardWithBackend empties the clipboard using backend unless DryRun is set.
func ClearClipboardWithBackend(req ClipboardClearRequest, backend ClipboardBackend) (ClipboardClearResult, error) {
	if backend == nil {
		return ClipboardClearResult{}, fmt.Errorf("%w: clipboard backend is nil", ErrInvalidTarget)
	}
	res := ClipboardClearResult{
		DryRun: req.DryRun,
	}
	if req.DryRun {
		return res, nil
	}
	err := clipWithOpen(backend, &res.OpenAttempts, func() error {
		return backend.Empty()
	})
	if err != nil {
		return res, err
	}
	res.Cleared = true
	return res, nil
}

// DetectClipboardSecrets returns deterministic secret category names detected in
// text without ever returning the secret values themselves.
func DetectClipboardSecrets(text string) []string {
	if text == "" {
		return nil
	}
	var cats []string
	for _, rule := range clipSecretRules {
		if rule.re.MatchString(text) {
			cats = append(cats, rule.category)
		}
	}
	if len(cats) == 0 && cmdmask.Mask(text) != text {
		cats = append(cats, "credential_pattern")
	}
	return cats
}

func redactClipboardSecrets(text string) string {
	out := text
	for _, rule := range clipSecretRules {
		out = rule.re.ReplaceAllString(out, rule.repl)
	}
	return cmdmask.Mask(out)
}

func clipPrivacyFormatNames() []string {
	names := make([]string, len(clipPrivacyFlags))
	for i, pf := range clipPrivacyFlags {
		names[i] = pf.name
	}
	return names
}

func clipNormalizeReadFormat(raw string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(raw))
	if f == "" {
		return ClipboardFormatAuto, nil
	}
	switch f {
	case ClipboardFormatAuto, ClipboardFormatText, ClipboardFormatFiles:
		return f, nil
	default:
		return "", fmt.Errorf("%w: unknown clipboard read format %q (expected auto, text, or files)", ErrInvalidTarget, raw)
	}
}

func clipNormalizeWriteFormat(req ClipboardWriteRequest) (string, error) {
	f := strings.ToLower(strings.TrimSpace(req.Format))
	if f == "" {
		if len(req.Files) > 0 {
			f = ClipboardFormatFiles
		} else {
			f = ClipboardFormatText
		}
	}
	switch f {
	case ClipboardFormatText:
		if len(req.Files) > 0 {
			return "", fmt.Errorf("%w: format %q cannot be combined with files", ErrInvalidTarget, f)
		}
		return f, nil
	case ClipboardFormatFiles:
		if req.Text != "" {
			return "", fmt.Errorf("%w: format %q cannot be combined with text", ErrInvalidTarget, f)
		}
		if len(req.Files) == 0 {
			return "", fmt.Errorf("%w: format %q requires at least one file", ErrInvalidTarget, f)
		}
		return f, nil
	default:
		return "", fmt.Errorf("%w: unknown clipboard write format %q (expected text or files)", ErrInvalidTarget, req.Format)
	}
}

func clipNormalizeSecretMode(raw string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(raw))
	if m == "" {
		return SecretModeWarn, nil
	}
	switch m {
	case SecretModeWarn, SecretModeRefuse, SecretModeMask:
		return m, nil
	default:
		return "", fmt.Errorf("%w: unknown secret mode %q (expected warn, refuse, or mask)", ErrInvalidTarget, raw)
	}
}

func clipResolveMaxBytes(maxBytes int) (int, error) {
	if maxBytes < 0 {
		return 0, fmt.Errorf("%w: maxBytes must be non-negative (got %d)", ErrInvalidTarget, maxBytes)
	}
	if maxBytes == 0 {
		return DefaultClipboardMaxBytes, nil
	}
	if maxBytes > MaxClipboardBytesCeiling {
		return 0, fmt.Errorf("%w: requested maxBytes %d exceeds ceiling %d bytes", ErrOversized, maxBytes, MaxClipboardBytesCeiling)
	}
	return maxBytes, nil
}

func clipResolveMaxFiles(maxFiles int) (int, error) {
	if maxFiles < 0 {
		return 0, fmt.Errorf("%w: maxFiles must be non-negative (got %d)", ErrInvalidTarget, maxFiles)
	}
	if maxFiles == 0 {
		return DefaultClipboardMaxFiles, nil
	}
	if maxFiles > MaxClipboardFilesCeiling {
		return 0, fmt.Errorf("%w: requested maxFiles %d exceeds ceiling %d", ErrOversized, maxFiles, MaxClipboardFilesCeiling)
	}
	return maxFiles, nil
}

func clipWithOpen(backend ClipboardBackend, attempts *int, fn func() error) error {
	unlock := backend.LockThread()
	if unlock != nil {
		defer unlock()
	}
	hwnd, err := backend.CreateOwner()
	if err != nil {
		return err
	}
	if hwnd == 0 {
		return clipErrOwner
	}
	defer backend.DestroyOwner(hwnd)

	count, openErr := openClipboardWithRetry(backend, hwnd)
	if attempts != nil {
		*attempts = count
	}
	if openErr != nil {
		return openErr
	}
	defer backend.Close()

	return fn()
}

func openClipboardWithRetry(backend ClipboardBackend, hwnd uintptr) (int, error) {
	var lastErr error
	for attempt := 0; attempt < ClipboardOpenAttempts; attempt++ {
		if err := backend.Open(hwnd); err == nil {
			return attempt + 1, nil
		} else {
			lastErr = err
		}
		if attempt+1 < ClipboardOpenAttempts {
			backend.Sleep(ClipboardOpenRetryDelay)
		}
	}
	if lastErr == nil {
		lastErr = clipErrOp
	}
	return ClipboardOpenAttempts, fmt.Errorf("shellops: OpenClipboard failed after %d attempts: %w", ClipboardOpenAttempts, lastErr)
}

func clipNormalizeCRLF(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}

func clipEncodeUTF16LE(s string) ([]byte, error) {
	units, err := windows.UTF16FromString(s)
	if err != nil {
		return nil, fmt.Errorf("%w: clipboard text cannot be encoded as UTF-16: %v", ErrInvalidTarget, err)
	}
	buf := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[i*2:], u)
	}
	return buf, nil
}

// clipDecodeUTF16LE decodes raw UTF-16LE bytes bounded by len(raw)/2
// (GlobalSize/2) and stops at the first embedded NUL code unit.
func clipDecodeUTF16LE(raw []byte) string {
	n := len(raw) / 2
	if n == 0 {
		return ""
	}
	units := make([]uint16, 0, n)
	for i := 0; i < n; i++ {
		u := binary.LittleEndian.Uint16(raw[i*2:])
		if u == 0 {
			break
		}
		units = append(units, u)
	}
	if len(units) == 0 {
		return ""
	}
	return string(utf16.Decode(units))
}

// encodeDropFilesBytes encodes file paths into a Win32 DROPFILES structure
// (20-byte header with fWide=1 followed by double-NUL-terminated UTF-16LE).
func encodeDropFilesBytes(files []string) []byte {
	hdr := make([]byte, clipDropFilesHeaderSize)
	binary.LittleEndian.PutUint32(hdr[0:4], clipDropFilesHeaderSize) // pFiles
	binary.LittleEndian.PutUint32(hdr[16:20], 1)                     // fWide = TRUE

	out := hdr
	for _, f := range files {
		units := utf16.Encode([]rune(f))
		for _, u := range units {
			var b [2]byte
			binary.LittleEndian.PutUint16(b[:], u)
			out = append(out, b[0], b[1])
		}
		out = append(out, 0, 0)
	}
	out = append(out, 0, 0) // double-NUL terminator
	return out
}

// parseDropFilesBytes decodes a Win32 DROPFILES buffer (UTF-16LE when fWide!=0,
// else ANSI) and enforces maxFiles.
func parseDropFilesBytes(raw []byte, maxFiles int) ([]string, error) {
	if len(raw) < clipDropFilesHeaderSize {
		return nil, fmt.Errorf("%w: DROPFILES buffer too short (%d bytes)", ErrInvalidTarget, len(raw))
	}
	pFiles := binary.LittleEndian.Uint32(raw[0:4])
	fWide := binary.LittleEndian.Uint32(raw[16:20])
	if pFiles < clipDropFilesHeaderSize || uint64(pFiles) > uint64(len(raw)) {
		return nil, fmt.Errorf("%w: invalid DROPFILES offset %d (size %d)", ErrInvalidTarget, pFiles, len(raw))
	}
	payload := raw[pFiles:]
	var files []string
	if fWide != 0 {
		n := len(payload) / 2
		pos := 0
		for pos < n {
			end := pos
			for end < n && binary.LittleEndian.Uint16(payload[end*2:]) != 0 {
				end++
			}
			if end == pos {
				break // double-NUL
			}
			count := end - pos
			units := make([]uint16, count)
			for i := 0; i < count; i++ {
				units[i] = binary.LittleEndian.Uint16(payload[(pos+i)*2:])
			}
			files = append(files, string(utf16.Decode(units)))
			pos = end + 1
		}
	} else {
		pos := 0
		for pos < len(payload) {
			end := pos
			for end < len(payload) && payload[end] != 0 {
				end++
			}
			if end == pos {
				break // double-NUL
			}
			files = append(files, string(payload[pos:end]))
			pos = end + 1
		}
	}
	if maxFiles > 0 && len(files) > maxFiles {
		return nil, fmt.Errorf("%w: clipboard file list has %d entries, exceeds cap %d", ErrOversized, len(files), maxFiles)
	}
	return files, nil
}

func clipWin32Err(callErr, fallback error) error {
	if errno, ok := callErr.(syscall.Errno); ok {
		if errno != 0 {
			return errno
		}
		return fallback
	}
	if callErr != nil {
		return callErr
	}
	return fallback
}

type win32ClipboardBackend struct{}

func (win32ClipboardBackend) LockThread() func() {
	runtime.LockOSThread()
	return runtime.UnlockOSThread
}

func (win32ClipboardBackend) CreateOwner() (uintptr, error) {
	className, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		return 0, err
	}
	hwnd, _, callErr := clipProcCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		0,
		0,
		0, 0, 0, 0,
		clipHWNDMessage,
		0, 0, 0,
	)
	if hwnd == 0 {
		return 0, clipWin32Err(callErr, clipErrOwner)
	}
	return hwnd, nil
}

func (win32ClipboardBackend) DestroyOwner(hwnd uintptr) {
	if hwnd != 0 {
		_, _, _ = clipProcDestroyWindow.Call(hwnd)
	}
}

func (win32ClipboardBackend) Open(hwnd uintptr) error {
	r, _, callErr := clipProcOpenClipboard.Call(hwnd)
	if r == 0 {
		return clipWin32Err(callErr, clipErrOp)
	}
	return nil
}

func (win32ClipboardBackend) Close() {
	_, _, _ = clipProcCloseClipboard.Call()
}

func (win32ClipboardBackend) Empty() error {
	r, _, callErr := clipProcEmptyClipboard.Call()
	if r == 0 {
		return clipWin32Err(callErr, clipErrOp)
	}
	return nil
}

func (win32ClipboardBackend) IsFormatAvailable(format uint32) bool {
	r, _, _ := clipProcIsClipboardFormatAvail.Call(uintptr(format))
	return r != 0
}

func (win32ClipboardBackend) RegisterFormat(name string) (uint32, error) {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	r, _, callErr := clipProcRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(ptr)))
	if r == 0 {
		return 0, clipWin32Err(callErr, clipErrOp)
	}
	return uint32(r), nil
}

func (win32ClipboardBackend) GetRawData(format uint32, maxBytes int) (int, []byte, error) {
	hMem, _, callErr := clipProcGetClipboardData.Call(uintptr(format))
	if hMem == 0 {
		return 0, nil, clipWin32Err(callErr, clipErrOp)
	}
	size, _, sizeErr := clipProcGlobalSize.Call(hMem)
	if size == 0 {
		if errno, ok := sizeErr.(syscall.Errno); ok && errno != 0 {
			return 0, nil, errno
		}
		return 0, nil, nil
	}
	if maxBytes > 0 && uint64(size) > uint64(maxBytes) {
		return int(size), nil, fmt.Errorf("%w: clipboard format %d size %d bytes exceeds cap %d bytes", ErrOversized, format, size, maxBytes)
	}
	maxInt := uint64(^uint(0) >> 1)
	if uint64(size) > maxInt {
		return 0, nil, fmt.Errorf("%w: clipboard format %d size %d bytes overflows int", ErrOversized, format, size)
	}
	ptr, _, lockErr := clipProcGlobalLock.Call(hMem)
	if ptr == 0 {
		return int(size), nil, clipWin32Err(lockErr, clipErrOp)
	}
	defer clipProcGlobalUnlock.Call(hMem)

	buf := make([]byte, int(size))
	_, _, _ = clipProcRtlMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), ptr, size)
	return int(size), buf, nil
}

func (win32ClipboardBackend) SetRawData(format uint32, data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: cannot write zero-byte clipboard block for format %d", ErrInvalidTarget, format)
	}
	size := uintptr(len(data))
	mem, _, callErr := clipProcGlobalAlloc.Call(clipGMEMMoveable, size)
	if mem == 0 {
		return clipWin32Err(callErr, clipErrOp)
	}
	locked := false
	defer func() {
		if locked {
			_, _, _ = clipProcGlobalUnlock.Call(mem)
		}
		if mem != 0 {
			_, _, _ = clipProcGlobalFree.Call(mem)
		}
	}()
	ptr, _, lockErr := clipProcGlobalLock.Call(mem)
	if ptr == 0 {
		return clipWin32Err(lockErr, clipErrOp)
	}
	locked = true
	_, _, _ = clipProcRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&data[0])), size)
	_, _, _ = clipProcGlobalUnlock.Call(mem)
	locked = false

	r, _, setErr := clipProcSetClipboardData.Call(uintptr(format), mem)
	if r == 0 {
		return clipWin32Err(setErr, clipErrOp)
	}
	mem = 0 // OS owns the allocated handle now
	return nil
}

func (win32ClipboardBackend) GetHDropFiles(maxFiles int) (int, []string, error) {
	hDrop, _, callErr := clipProcGetClipboardData.Call(uintptr(CFHDrop))
	if hDrop == 0 {
		return 0, nil, clipWin32Err(callErr, clipErrOp)
	}
	n, _, _ := clipProcDragQueryFileW.Call(hDrop, clipHDropCount, 0, 0)
	count := int(n)
	if maxFiles > 0 && count > maxFiles {
		return count, nil, fmt.Errorf("%w: clipboard file list has %d entries, exceeds cap %d", ErrOversized, count, maxFiles)
	}
	files := make([]string, 0, count)
	for i := 0; i < count; i++ {
		cch, _, _ := clipProcDragQueryFileW.Call(hDrop, uintptr(i), 0, 0)
		if cch == 0 {
			continue
		}
		buf := make([]uint16, int(cch)+1)
		copied, _, _ := clipProcDragQueryFileW.Call(hDrop, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if copied == 0 {
			return count, nil, clipErrOp
		}
		files = append(files, windows.UTF16ToString(buf[:int(copied)]))
	}
	return count, files, nil
}

func (win32ClipboardBackend) Sleep(d time.Duration) {
	time.Sleep(d)
}
