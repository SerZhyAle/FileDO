//go:build windows

package shellops

import (
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	assocFNoTruncate        = 0x00000020
	assocFInitIgnoreUnknown = 0x00000400
	assocFIsProtocol        = 0x00001000

	assocStrCommand         = 1
	assocStrExecutable      = 2
	assocStrFriendlyAppName = 4
	assocStrProgID          = 20

	hresultOK    = 0x00000000
	hresultFalse = 0x00000001
)

var (
	shlwapiDLL            = windows.NewLazySystemDLL("shlwapi.dll")
	procAssocQueryStringW = shlwapiDLL.NewProc("AssocQueryStringW")

	// Injectable seam for read-only AssocQueryStringW tests.
	assocQueryStringFn = defaultAssocQueryString
)

type assocProbe struct {
	queryKey  string
	queryKind string
	flags     uint32
}

// QueryHandler performs a strictly read-only Windows association lookup for a
// file extension (.txt, txt), file path, URI scheme (https, mailto), or full URL.
// It never writes or modifies Windows registry defaults.
func QueryHandler(req HandlerRequest) (HandlerResult, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" {
		return HandlerResult{}, fmt.Errorf("%w: target is empty", ErrInvalidTarget)
	}
	if hasAnyControlChar(target) {
		return HandlerResult{}, fmt.Errorf("%w: target contains control character", ErrInvalidTarget)
	}
	if IsRawDevicePath(target) {
		return HandlerResult{}, fmt.Errorf("%w: raw device path %q is blocked", ErrRefused, target)
	}

	verb, err := ValidateVerb(req.Verb)
	if err != nil {
		return HandlerResult{}, err
	}
	if verb == "" {
		verb = DefaultVerb
	}

	probes, err := classifyHandlerProbes(target)
	if err != nil {
		return HandlerResult{}, err
	}

	for _, p := range probes {
		friendly, _ := assocQueryStringFn(p.flags, assocStrFriendlyAppName, p.queryKey, verb)
		exe, _ := assocQueryStringFn(p.flags, assocStrExecutable, p.queryKey, verb)
		cmd, _ := assocQueryStringFn(p.flags, assocStrCommand, p.queryKey, verb)
		progID, _ := assocQueryStringFn(p.flags, assocStrProgID, p.queryKey, verb)
		if friendly != "" || exe != "" || cmd != "" || progID != "" {
			return HandlerResult{
				Target:          target,
				QueryKey:        p.queryKey,
				QueryKind:       p.queryKind,
				Verb:            verb,
				FriendlyAppName: friendly,
				Executable:      exe,
				Command:         cmd,
				ProgID:          progID,
				ReadOnly:        true,
			}, nil
		}
	}

	return HandlerResult{}, fmt.Errorf("%w: no registered handler for %q (verb %q)", ErrNotFound, target, verb)
}

func classifyHandlerProbes(target string) ([]assocProbe, error) {
	if strings.HasPrefix(target, ".") {
		if len(target) < 2 || strings.ContainsAny(target, `\/:*?"<>| `) {
			return nil, fmt.Errorf("%w: invalid extension %q", ErrInvalidTarget, target)
		}
		return []assocProbe{
			{
				queryKey:  strings.ToLower(target),
				queryKind: HandlerKindExtension,
				flags:     assocFNoTruncate,
			},
		}, nil
	}

	if strings.HasSuffix(target, ":") {
		scheme := strings.ToLower(strings.TrimSuffix(target, ":"))
		if !isValidSchemeToken(scheme) {
			return nil, fmt.Errorf("%w: invalid protocol %q", ErrInvalidTarget, target)
		}
		if scheme == "javascript" || scheme == "vbscript" || scheme == "data" {
			return nil, fmt.Errorf("%w: URI scheme %q is blocked", ErrRefused, scheme)
		}
		return []assocProbe{
			{
				queryKey:  scheme,
				queryKind: HandlerKindProtocol,
				flags:     assocFNoTruncate | assocFIsProtocol,
			},
		}, nil
	}

	if scheme, isURI, uriErr := ValidateURI(target); isURI {
		if uriErr != nil {
			return nil, uriErr
		}
		return []assocProbe{
			{
				queryKey:  scheme,
				queryKind: HandlerKindProtocol,
				flags:     assocFNoTruncate | assocFIsProtocol,
			},
		}, nil
	}

	if strings.ContainsAny(target, `\/`) {
		ext := strings.ToLower(filepath.Ext(target))
		if ext == "" || ext == "." {
			return nil, fmt.Errorf("%w: path %q has no file extension", ErrInvalidTarget, target)
		}
		return []assocProbe{
			{
				queryKey:  ext,
				queryKind: HandlerKindExtension,
				flags:     assocFNoTruncate,
			},
		}, nil
	}

	lower := strings.ToLower(target)
	if !isValidBareToken(lower) {
		return nil, fmt.Errorf("%w: invalid handler target %q", ErrInvalidTarget, target)
	}
	extProbe := assocProbe{
		queryKey:  "." + lower,
		queryKind: HandlerKindExtension,
		flags:     assocFNoTruncate,
	}
	protoProbe := assocProbe{
		queryKey:  lower,
		queryKind: HandlerKindProtocol,
		flags:     assocFNoTruncate | assocFIsProtocol,
	}
	if isKnownProtocol(lower) {
		return []assocProbe{protoProbe, extProbe}, nil
	}
	return []assocProbe{extProbe, protoProbe}, nil
}

func isValidSchemeToken(s string) bool {
	if len(s) < 2 || !isASCIILetter(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !isASCIILetter(c) && !isASCIIDigit(c) && c != '+' && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

func isValidBareToken(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isASCIILetter(c) && !isASCIIDigit(c) && c != '+' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func isKnownProtocol(s string) bool {
	switch s {
	case "http", "https", "mailto", "ftp", "ftps", "tel", "sms", "news",
		"irc", "ssh", "sftp", "rdp", "ms-settings", "ms-store",
		"ms-windows-store", "webcal", "magnet", "file":
		return true
	default:
		return false
	}
}

func defaultAssocQueryString(flags, assocStr uint32, assoc, verb string) (string, error) {
	assocPtr, err := windows.UTF16PtrFromString(assoc)
	if err != nil {
		return "", err
	}
	var verbPtr *uint16
	if verb != "" {
		verbPtr, err = windows.UTF16PtrFromString(verb)
		if err != nil {
			return "", err
		}
	}

	callFlags := flags | assocFNoTruncate | assocFInitIgnoreUnknown
	var cch uint32
	hr, _, _ := procAssocQueryStringW.Call(
		uintptr(callFlags),
		uintptr(assocStr),
		uintptr(unsafe.Pointer(assocPtr)),
		uintptr(unsafe.Pointer(verbPtr)),
		0,
		uintptr(unsafe.Pointer(&cch)),
	)
	if int32(hr) < 0 || (uint32(hr) != hresultOK && uint32(hr) != hresultFalse) || cch == 0 {
		return "", fmt.Errorf("AssocQueryStringW sizing failed (0x%08x)", uint32(hr))
	}

	buf := make([]uint16, cch)
	hr, _, _ = procAssocQueryStringW.Call(
		uintptr(callFlags),
		uintptr(assocStr),
		uintptr(unsafe.Pointer(assocPtr)),
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&cch)),
	)
	if int32(hr) < 0 || uint32(hr) != hresultOK {
		return "", fmt.Errorf("AssocQueryStringW failed (0x%08x)", uint32(hr))
	}
	return strings.TrimSpace(windows.UTF16ToString(buf)), nil
}
