//go:build windows

package privops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

const (
	// Hosts actions accepted by HostsController.Execute.
	HostsActionSet     = "set"
	HostsActionRemove  = "remove"
	HostsActionRestore = "restore"

	// MaxHostsBlockIDChars bounds a managed block identifier.
	MaxHostsBlockIDChars = 64
	// MaxHostsEntries bounds the number of IP-to-hostnames entries in one set call.
	MaxHostsEntries = 1024
	// MaxHostnamesPerEntry bounds hostnames attached to one IP entry.
	MaxHostnamesPerEntry = 64
	// MaxHostsFileBytes bounds the size of the hosts file read into memory.
	MaxHostsFileBytes int64 = 16 << 20
	// maxHostnameChars is the RFC 1035 total domain name length limit.
	maxHostnameChars = 253
	// maxHostLabelChars is the RFC 1035 single label length limit.
	maxHostLabelChars = 63
)

// HostsBlockBegin returns the exact opening marker line for blockID.
func HostsBlockBegin(blockID string) string {
	return "# BEGIN FileDO-Managed (" + blockID + ")"
}

// HostsBlockEnd returns the exact closing marker line for blockID.
func HostsBlockEnd(blockID string) string {
	return "# END FileDO-Managed (" + blockID + ")"
}

func windowsSystemRoot() string {
	if s := strings.TrimSpace(os.Getenv("SystemRoot")); s != "" {
		return s
	}
	if s := strings.TrimSpace(os.Getenv("WINDIR")); s != "" {
		return s
	}
	return `C:\Windows`
}

// DefaultHostsPath returns %SystemRoot%\System32\drivers\etc\hosts.
func DefaultHostsPath() string {
	return filepath.Join(windowsSystemRoot(), "System32", "drivers", "etc", "hosts")
}

// ValidateHostsBlockID enforces ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$.
func ValidateHostsBlockID(id string) error {
	if id == "" || len(id) > MaxHostsBlockIDChars {
		return NewRefusal(RefusalBadRequest, CategoryHosts,
			fmt.Sprintf("hosts blockId must be 1..%d characters", MaxHostsBlockIDChars))
	}
	if !isASCIIAlphaNum(id[0]) {
		return NewRefusal(RefusalBadRequest, CategoryHosts,
			"hosts blockId must start with an ASCII letter or digit")
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if !isASCIIAlphaNum(c) && c != '.' && c != '_' && c != '-' {
			return NewRefusal(RefusalBadRequest, CategoryHosts,
				"hosts blockId may contain only ASCII letters, digits, dot, underscore, and hyphen")
		}
	}
	return nil
}

// ValidateHostsIP parses raw via net/netip.ParseAddr and rejects whitespace,
// control characters, and IPv6 zone identifiers.
func ValidateHostsIP(raw string) (string, error) {
	if raw == "" || raw != strings.TrimSpace(raw) {
		return "", NewRefusal(RefusalBadRequest, CategoryHosts, fmt.Sprintf("invalid IP address %q", raw))
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return "", NewRefusal(RefusalBadRequest, CategoryHosts, fmt.Sprintf("invalid IP address %q: %v", raw, err))
	}
	if addr.Zone() != "" {
		return "", NewRefusal(RefusalBadRequest, CategoryHosts, fmt.Sprintf("IP address %q must not contain a zone identifier", raw))
	}
	return addr.String(), nil
}

// ValidateHostname enforces RFC-safe ASCII hostname labels with no whitespace,
// newlines, comments, or control characters.
func ValidateHostname(raw string) error {
	if raw == "" || len(raw) > maxHostnameChars {
		return NewRefusal(RefusalBadRequest, CategoryHosts,
			fmt.Sprintf("hostname %q must be 1..%d ASCII characters", raw, maxHostnameChars))
	}
	if strings.HasPrefix(raw, ".") || strings.HasSuffix(raw, ".") {
		return NewRefusal(RefusalBadRequest, CategoryHosts,
			fmt.Sprintf("hostname %q must not start or end with a dot", raw))
	}
	labels := strings.Split(raw, ".")
	for _, label := range labels {
		if label == "" || len(label) > maxHostLabelChars {
			return NewRefusal(RefusalBadRequest, CategoryHosts,
				fmt.Sprintf("hostname %q contains an invalid label length", raw))
		}
		if !isASCIIAlphaNum(label[0]) || !isASCIIAlphaNum(label[len(label)-1]) {
			return NewRefusal(RefusalBadRequest, CategoryHosts,
				fmt.Sprintf("hostname label %q must start and end with an ASCII letter or digit", label))
		}
		for i := 1; i < len(label)-1; i++ {
			c := label[i]
			if !isASCIIAlphaNum(c) && c != '-' {
				return NewRefusal(RefusalBadRequest, CategoryHosts,
					fmt.Sprintf("hostname label %q contains disallowed character %q", label, c))
			}
		}
	}
	return nil
}

// ValidateHostsEntries validates and normalizes a non-empty hosts entry slice.
func ValidateHostsEntries(entries []HostsEntry) ([]HostsEntry, error) {
	if len(entries) == 0 {
		return nil, NewRefusal(RefusalBadRequest, CategoryHosts, "at least one hosts entry is required")
	}
	if len(entries) > MaxHostsEntries {
		return nil, NewRefusal(RefusalBadRequest, CategoryHosts,
			fmt.Sprintf("%d hosts entries supplied; at most %d are allowed", len(entries), MaxHostsEntries))
	}
	out := make([]HostsEntry, len(entries))
	for i, e := range entries {
		ip, err := ValidateHostsIP(e.IP)
		if err != nil {
			return nil, err
		}
		if len(e.Hostnames) == 0 {
			return nil, NewRefusal(RefusalBadRequest, CategoryHosts,
				fmt.Sprintf("hosts entry %d (%s) requires at least one hostname", i+1, ip))
		}
		if len(e.Hostnames) > MaxHostnamesPerEntry {
			return nil, NewRefusal(RefusalBadRequest, CategoryHosts,
				fmt.Sprintf("hosts entry %d (%s) exceeds %d hostnames", i+1, ip, MaxHostnamesPerEntry))
		}
		names := make([]string, len(e.Hostnames))
		for j, h := range e.Hostnames {
			if err := ValidateHostname(h); err != nil {
				return nil, err
			}
			names[j] = h
		}
		out[i] = HostsEntry{IP: ip, Hostnames: names}
	}
	return out, nil
}

// FormatHostsAuditSummary builds a sanitized audit summary for req.
func FormatHostsAuditSummary(req HostsRequest) string {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	blockID := strings.TrimSpace(req.BlockID)
	switch action {
	case HostsActionSet:
		return SanitizeSummary(fmt.Sprintf("set block=%s entries=%d", blockID, len(req.Entries)))
	case HostsActionRemove:
		return SanitizeSummary(fmt.Sprintf("remove block=%s", blockID))
	case HostsActionRestore:
		if blockID != "" {
			return SanitizeSummary(fmt.Sprintf("restore block=%s snapshot=%s", blockID, strings.TrimSpace(req.SnapshotID)))
		}
		return SanitizeSummary(fmt.Sprintf("restore snapshot=%s", strings.TrimSpace(req.SnapshotID)))
	default:
		return SanitizeSummary(fmt.Sprintf("%s block=%s", action, blockID))
	}
}

// checkNoReparsePoints validates that path is an absolute local drive path and
// that neither the target nor any ancestor directory below the volume root is a
// reparse point (symlink, junction, or mount point).
func checkNoReparsePoints(path string, cat Category, label string, allowMissingTarget bool) error {
	if err := ValidateAbsoluteLocalPath(label, path); err != nil {
		return rewrapRefusalCategory(err, cat)
	}
	clean := filepath.Clean(path)
	vol := filepath.VolumeName(clean)
	root := vol + `\`
	cur := clean
	for !strings.EqualFold(cur, root) {
		p16, err := windows.UTF16PtrFromString(cur)
		if err != nil {
			return NewRefusal(RefusalBadRequest, cat, fmt.Sprintf("invalid %s: %v", label, err))
		}
		attrs, err := windows.GetFileAttributes(p16)
		if err != nil {
			if (errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND)) &&
				allowMissingTarget && strings.EqualFold(cur, clean) {
				parent := filepath.Dir(cur)
				if parent == cur {
					break
				}
				cur = parent
				continue
			}
			return NewRefusal(RefusalFailed, cat, fmt.Sprintf("inspect %s %q: %v", label, cur, err))
		}
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return NewRefusal(RefusalNotAllowed, cat,
				fmt.Sprintf("%s %q traverses or targets a reparse point/symlink", label, cur))
		}
		if strings.EqualFold(cur, clean) && attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
			return NewRefusal(RefusalBadRequest, cat,
				fmt.Sprintf("%s %q must be a regular file, not a directory", label, clean))
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

// readRegularFileBounded opens path without following leaf reparse points,
// verifies it is a regular file within maxBytes, and returns its exact contents.
func readRegularFileBounded(path string, cat Category, maxBytes int64) (data []byte, exists bool, err error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, false, NewRefusal(RefusalBadRequest, cat, fmt.Sprintf("invalid path: %v", err))
	}
	h, err := windows.CreateFile(
		p16,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("open %q: %w", path, err)
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, true, fmt.Errorf("inspect %q: %w", path, err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, true, NewRefusal(RefusalNotAllowed, cat, fmt.Sprintf("path %q is a reparse point/symlink", path))
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return nil, true, NewRefusal(RefusalBadRequest, cat, fmt.Sprintf("path %q is a directory", path))
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	if size > maxBytes {
		return nil, true, NewRefusal(RefusalFailed, cat,
			fmt.Sprintf("file %q exceeds maximum size (%d bytes)", path, maxBytes))
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, true, fmt.Errorf("read %q: %w", path, err)
	}
	if int64(len(raw)) > maxBytes {
		return nil, true, NewRefusal(RefusalFailed, cat,
			fmt.Sprintf("file %q exceeds maximum size (%d bytes)", path, maxBytes))
	}
	return raw, true, nil
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func detectHostsEOL(orig []byte) string {
	if bytes.Contains(orig, []byte("\r\n")) {
		return "\r\n"
	}
	if bytes.Contains(orig, []byte("\n")) {
		return "\n"
	}
	return "\r\n"
}

func findHostsBlock(orig []byte, blockID string) (start, end int, found bool, err error) {
	beginMarker := []byte(HostsBlockBegin(blockID))
	endMarker := []byte(HostsBlockEnd(blockID))

	inBlock := false
	blockStart := 0
	blockEnd := 0

	for pos := 0; pos < len(orig); {
		nl := bytes.IndexByte(orig[pos:], '\n')
		var lineEnd int
		var lineContent []byte
		if nl < 0 {
			lineEnd = len(orig)
			lineContent = orig[pos:lineEnd]
		} else {
			lineEnd = pos + nl + 1
			lineContent = orig[pos : pos+nl]
		}
		if len(lineContent) > 0 && lineContent[len(lineContent)-1] == '\r' {
			lineContent = lineContent[:len(lineContent)-1]
		}

		switch {
		case bytes.Equal(lineContent, beginMarker):
			if found || inBlock {
				return 0, 0, false, NewRefusal(RefusalFailed, CategoryHosts,
					fmt.Sprintf("hosts file contains duplicate begin marker for block %q", blockID))
			}
			inBlock = true
			blockStart = pos
		case bytes.Equal(lineContent, endMarker):
			if !inBlock {
				return 0, 0, false, NewRefusal(RefusalFailed, CategoryHosts,
					fmt.Sprintf("hosts file contains stray end marker for block %q", blockID))
			}
			if found {
				return 0, 0, false, NewRefusal(RefusalFailed, CategoryHosts,
					fmt.Sprintf("hosts file contains duplicate end marker for block %q", blockID))
			}
			inBlock = false
			found = true
			blockEnd = lineEnd
		}
		pos = lineEnd
	}

	if inBlock {
		return 0, 0, false, NewRefusal(RefusalFailed, CategoryHosts,
			fmt.Sprintf("hosts file contains unclosed begin marker for block %q", blockID))
	}
	if !found {
		return 0, 0, false, nil
	}
	return blockStart, blockEnd, true, nil
}

func formatHostsBlock(blockID string, entries []HostsEntry, eol string) []byte {
	var buf bytes.Buffer
	buf.WriteString(HostsBlockBegin(blockID))
	buf.WriteString(eol)
	for _, e := range entries {
		buf.WriteString(e.IP)
		buf.WriteByte(' ')
		buf.WriteString(strings.Join(e.Hostnames, " "))
		buf.WriteString(eol)
	}
	buf.WriteString(HostsBlockEnd(blockID))
	buf.WriteString(eol)
	return buf.Bytes()
}

func writeHostsAtomic(path string, data []byte) error {
	if err := checkNoReparsePoints(path, CategoryHosts, "hosts path", true); err != nil {
		return err
	}
	p, err := fsx.CreatePartialUnique(path)
	if err != nil {
		return fmt.Errorf("create partial hosts file: %w", err)
	}
	defer p.Abort()
	if _, err := p.Write(data); err != nil {
		return fmt.Errorf("write partial hosts file: %w", err)
	}
	if err := p.Commit(time.Time{}, true); err != nil {
		return fmt.Errorf("commit hosts file: %w", err)
	}
	return nil
}

// HostsController executes managed-block hosts edits with pre-mutation snapshots
// and byte-for-byte preservation outside managed markers.
type HostsController struct {
	HostsPath string
	Snapshots *SnapshotStore
}

// DefaultHostsController returns a controller targeting the system hosts file.
func DefaultHostsController(snapshots *SnapshotStore) *HostsController {
	return &HostsController{
		HostsPath: DefaultHostsPath(),
		Snapshots: snapshots,
	}
}

func (c *HostsController) hostsPath() string {
	if c != nil && strings.TrimSpace(c.HostsPath) != "" {
		return filepath.Clean(c.HostsPath)
	}
	return filepath.Clean(DefaultHostsPath())
}

// Execute validates and runs one managed hosts block operation.
func (c *HostsController) Execute(ctx context.Context, callerSID string, req HostsRequest) (HostsResult, error) {
	if err := ctx.Err(); err != nil {
		return HostsResult{}, err
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case HostsActionSet:
		return c.setBlock(ctx, callerSID, req.BlockID, req.Entries)
	case HostsActionRemove:
		return c.removeBlock(ctx, callerSID, req.BlockID)
	case HostsActionRestore:
		return c.restoreBlock(ctx, req.BlockID, req.SnapshotID)
	default:
		return HostsResult{}, NewRefusal(RefusalBadRequest, CategoryHosts,
			fmt.Sprintf("unsupported hosts action %q (want set, remove, or restore)", req.Action))
	}
}

func (c *HostsController) setBlock(ctx context.Context, callerSID, blockID string, rawEntries []HostsEntry) (HostsResult, error) {
	if err := ctx.Err(); err != nil {
		return HostsResult{}, err
	}
	if err := ValidateHostsBlockID(blockID); err != nil {
		return HostsResult{}, err
	}
	entries, err := ValidateHostsEntries(rawEntries)
	if err != nil {
		return HostsResult{}, err
	}
	if c == nil || c.Snapshots == nil {
		return HostsResult{}, NewRefusal(RefusalFailed, CategoryHosts, "snapshot store is required for hosts set")
	}

	targetPath := c.hostsPath()
	if err := checkNoReparsePoints(targetPath, CategoryHosts, "hosts path", true); err != nil {
		return HostsResult{}, err
	}
	orig, fileExisted, err := readRegularFileBounded(targetPath, CategoryHosts, MaxHostsFileBytes)
	if err != nil {
		return HostsResult{}, err
	}

	start, end, blockExisted, err := findHostsBlock(orig, blockID)
	if err != nil {
		return HostsResult{}, err
	}

	eol := detectHostsEOL(orig)
	addedLeadingEOL := ""
	if !blockExisted && len(orig) > 0 && !bytes.HasSuffix(orig, []byte("\n")) {
		addedLeadingEOL = eol
	}

	prior := HostsPriorState{
		BlockID:         blockID,
		Existed:         blockExisted,
		PriorFileSHA256: sha256HexBytes(orig),
		AddedLeadingEOL: addedLeadingEOL,
		FileAbsent:      !fileExisted,
	}
	if blockExisted {
		prior.PriorBlock = string(orig[start:end])
		prior.PriorByteOffset = start
	}
	priorJSON, err := json.Marshal(prior)
	if err != nil {
		return HostsResult{}, err
	}
	snap, err := c.Snapshots.Save(Snapshot{
		Category:  CategoryHosts,
		Action:    HostsActionSet,
		CallerSID: callerSID,
		Target:    blockID,
		State:     priorJSON,
	})
	if err != nil {
		return HostsResult{}, fmt.Errorf("save rollback snapshot for hosts block %q: %w", blockID, err)
	}

	newBlock := formatHostsBlock(blockID, entries, eol)
	var updated bytes.Buffer
	if blockExisted {
		updated.Write(orig[:start])
		updated.Write(newBlock)
		updated.Write(orig[end:])
	} else {
		updated.Write(orig)
		updated.WriteString(addedLeadingEOL)
		updated.Write(newBlock)
	}

	if err := writeHostsAtomic(targetPath, updated.Bytes()); err != nil {
		return HostsResult{}, err
	}
	return HostsResult{
		Action:     HostsActionSet,
		BlockID:    blockID,
		Entries:    len(entries),
		RollbackID: snap.ID,
	}, nil
}

func (c *HostsController) removeBlock(ctx context.Context, callerSID, blockID string) (HostsResult, error) {
	if err := ctx.Err(); err != nil {
		return HostsResult{}, err
	}
	if err := ValidateHostsBlockID(blockID); err != nil {
		return HostsResult{}, err
	}
	if c == nil || c.Snapshots == nil {
		return HostsResult{}, NewRefusal(RefusalFailed, CategoryHosts, "snapshot store is required for hosts remove")
	}

	targetPath := c.hostsPath()
	if err := checkNoReparsePoints(targetPath, CategoryHosts, "hosts path", true); err != nil {
		return HostsResult{}, err
	}
	orig, fileExisted, err := readRegularFileBounded(targetPath, CategoryHosts, MaxHostsFileBytes)
	if err != nil {
		return HostsResult{}, err
	}
	if !fileExisted {
		return HostsResult{
			Action:  HostsActionRemove,
			BlockID: blockID,
		}, nil
	}

	start, end, blockExisted, err := findHostsBlock(orig, blockID)
	if err != nil {
		return HostsResult{}, err
	}
	if !blockExisted {
		return HostsResult{
			Action:  HostsActionRemove,
			BlockID: blockID,
		}, nil
	}

	prior := HostsPriorState{
		BlockID:         blockID,
		Existed:         true,
		PriorBlock:      string(orig[start:end]),
		PriorFileSHA256: sha256HexBytes(orig),
		PriorByteOffset: start,
	}
	priorJSON, err := json.Marshal(prior)
	if err != nil {
		return HostsResult{}, err
	}
	snap, err := c.Snapshots.Save(Snapshot{
		Category:  CategoryHosts,
		Action:    HostsActionRemove,
		CallerSID: callerSID,
		Target:    blockID,
		State:     priorJSON,
	})
	if err != nil {
		return HostsResult{}, fmt.Errorf("save rollback snapshot for hosts block %q: %w", blockID, err)
	}

	updated := make([]byte, 0, len(orig)-(end-start))
	updated = append(updated, orig[:start]...)
	updated = append(updated, orig[end:]...)
	if err := writeHostsAtomic(targetPath, updated); err != nil {
		return HostsResult{}, err
	}
	return HostsResult{
		Action:     HostsActionRemove,
		BlockID:    blockID,
		RollbackID: snap.ID,
	}, nil
}

func (c *HostsController) restoreBlock(ctx context.Context, reqBlockID, snapshotID string) (HostsResult, error) {
	if err := ctx.Err(); err != nil {
		return HostsResult{}, err
	}
	if err := ValidateSnapshotID(snapshotID); err != nil {
		return HostsResult{}, rewrapRefusalCategory(err, CategoryHosts)
	}
	if c == nil || c.Snapshots == nil {
		return HostsResult{}, NewRefusal(RefusalFailed, CategoryHosts, "snapshot store is required for hosts restore")
	}

	snap, err := c.Snapshots.Load(snapshotID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return HostsResult{}, NewRefusal(RefusalBadRequest, CategoryHosts,
				fmt.Sprintf("snapshot %q does not exist", snapshotID))
		}
		return HostsResult{}, fmt.Errorf("load snapshot %q: %w", snapshotID, err)
	}
	if snap.Category != CategoryHosts {
		return HostsResult{}, NewRefusal(RefusalBadRequest, CategoryHosts,
			fmt.Sprintf("snapshot %q belongs to category %q, not %q", snapshotID, snap.Category, CategoryHosts))
	}

	var prior HostsPriorState
	if err := json.Unmarshal(snap.State, &prior); err != nil {
		return HostsResult{}, NewRefusal(RefusalBadRequest, CategoryHosts,
			fmt.Sprintf("snapshot %q contains invalid hosts state", snapshotID))
	}
	if err := ValidateHostsBlockID(prior.BlockID); err != nil {
		return HostsResult{}, err
	}
	if trimmed := strings.TrimSpace(reqBlockID); trimmed != "" && trimmed != prior.BlockID {
		return HostsResult{}, NewRefusal(RefusalBadRequest, CategoryHosts,
			fmt.Sprintf("snapshot %q targets hosts block %q, not %q", snapshotID, prior.BlockID, trimmed))
	}

	targetPath := c.hostsPath()
	if err := checkNoReparsePoints(targetPath, CategoryHosts, "hosts path", true); err != nil {
		return HostsResult{}, err
	}
	orig, fileExisted, err := readRegularFileBounded(targetPath, CategoryHosts, MaxHostsFileBytes)
	if err != nil {
		return HostsResult{}, err
	}

	if prior.FileAbsent {
		if fileExisted {
			start, end, blockExisted, err := findHostsBlock(orig, prior.BlockID)
			if err != nil {
				return HostsResult{}, err
			}
			if blockExisted {
				rest := make([]byte, 0, len(orig)-(end-start))
				rest = append(rest, orig[:start]...)
				rest = append(rest, orig[end:]...)
				if len(rest) == 0 {
					if err := checkNoReparsePoints(targetPath, CategoryHosts, "hosts path", true); err != nil {
						return HostsResult{}, err
					}
					if err := os.Remove(targetPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return HostsResult{}, fmt.Errorf("remove restored hosts file: %w", err)
					}
				} else {
					if err := writeHostsAtomic(targetPath, rest); err != nil {
						return HostsResult{}, err
					}
				}
			}
		}
		if _, err := c.Snapshots.MarkRestored(snap.ID); err != nil {
			return HostsResult{}, fmt.Errorf("mark snapshot %q restored: %w", snap.ID, err)
		}
		return HostsResult{
			Action:     HostsActionRestore,
			BlockID:    prior.BlockID,
			RollbackID: snap.ID,
		}, nil
	}

	start, end, blockExisted, err := findHostsBlock(orig, prior.BlockID)
	if err != nil {
		return HostsResult{}, err
	}

	var updated []byte
	if !prior.Existed {
		if blockExisted {
			prefix := orig[:start]
			suffix := orig[end:]
			if prior.AddedLeadingEOL != "" && len(suffix) == 0 && bytes.HasSuffix(prefix, []byte(prior.AddedLeadingEOL)) {
				prefix = prefix[:len(prefix)-len(prior.AddedLeadingEOL)]
			}
			updated = make([]byte, 0, len(prefix)+len(suffix))
			updated = append(updated, prefix...)
			updated = append(updated, suffix...)
		} else {
			updated = orig
		}
	} else {
		priorBytes := []byte(prior.PriorBlock)
		if blockExisted {
			updated = make([]byte, 0, len(orig)-(end-start)+len(priorBytes))
			updated = append(updated, orig[:start]...)
			updated = append(updated, priorBytes...)
			updated = append(updated, orig[end:]...)
		} else {
			// Restore at the exact prior byte offset when it reproduces the prior file checksum.
			inserted := false
			if prior.PriorByteOffset >= 0 && prior.PriorByteOffset <= len(orig) && prior.PriorFileSHA256 != "" {
				candidate := make([]byte, 0, len(orig)+len(priorBytes))
				candidate = append(candidate, orig[:prior.PriorByteOffset]...)
				candidate = append(candidate, priorBytes...)
				candidate = append(candidate, orig[prior.PriorByteOffset:]...)
				if sha256HexBytes(candidate) == prior.PriorFileSHA256 {
					updated = candidate
					inserted = true
				}
			}
			if !inserted {
				var buf bytes.Buffer
				buf.Write(orig)
				if len(orig) > 0 && !bytes.HasSuffix(orig, []byte("\n")) {
					buf.WriteString(detectHostsEOL(orig))
				}
				buf.Write(priorBytes)
				updated = buf.Bytes()
			}
		}
	}

	if !fileExisted || !bytes.Equal(updated, orig) {
		if err := writeHostsAtomic(targetPath, updated); err != nil {
			return HostsResult{}, err
		}
	}
	if _, err := c.Snapshots.MarkRestored(snap.ID); err != nil {
		return HostsResult{}, fmt.Errorf("mark snapshot %q restored: %w", snap.ID, err)
	}
	return HostsResult{
		Action:     HostsActionRestore,
		BlockID:    prior.BlockID,
		RollbackID: snap.ID,
	}, nil
}
