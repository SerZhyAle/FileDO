//go:build windows

package fileident

import (
	"debug/pe"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The four answers about a signature. Exactly one is given.
const (
	SignatureValid          = "valid"
	SignatureNotValid       = "notValid"
	SignatureNotSigned      = "notSigned"
	SignatureCouldNotVerify = "couldNotVerify"
)

const (
	sourceEmbedded = "embedded"
	sourceCatalog  = "catalog"

	// revocationNotChecked: asking the issuer would be a network request.
	revocationNotChecked = "not checked"
)

// Signature is what Windows says about the signature of a program or installer.
type Signature struct {
	State      string `json:"state"`
	Signer     string `json:"signer,omitempty"`
	Source     string `json:"source,omitempty"`
	Revocation string `json:"revocation,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

func (s *Signature) String() string {
	var text string
	switch s.State {
	case SignatureValid:
		text = "signed and valid"
	case SignatureNotValid:
		text = "signed but NOT valid"
	case SignatureNotSigned:
		return "not signed"
	default:
		return CouldNotVerify + " (" + s.Reason + ")"
	}
	if s.Signer != "" {
		text += ", signer " + s.Signer
	}
	if s.Source == sourceCatalog {
		text += ", through a Windows catalog"
	}
	if s.Reason != "" {
		text += ": " + s.Reason
	}
	if s.Revocation != "" {
		text += " (revocation " + s.Revocation + ")"
	}
	return text
}

// trustResults maps every handled WinVerifyTrust answer to its state. A code
// that is not here is "could not verify".
var trustResults = map[uint32]struct{ state, reason string }{
	0:                                   {SignatureValid, ""},
	uint32(windows.TRUST_E_NOSIGNATURE): {SignatureNotSigned, ""},
	uint32(windows.TRUST_E_BAD_DIGEST):  {SignatureNotValid, "the file was changed after it was signed"},
	uint32(windows.TRUST_E_MALFORMED_SIGNATURE): {SignatureNotValid, "the signature is damaged"},
	uint32(windows.TRUST_E_NO_SIGNER_CERT):      {SignatureNotValid, "the signer's certificate is missing"},
	uint32(windows.TRUST_E_CERT_SIGNATURE):      {SignatureNotValid, "a certificate's own signature does not match"},
	uint32(windows.TRUST_E_COUNTER_SIGNER):      {SignatureNotValid, "the time stamp signature is not valid"},
	uint32(windows.TRUST_E_TIME_STAMP):          {SignatureNotValid, "the time stamp is not valid"},
	uint32(windows.TRUST_E_BASIC_CONSTRAINTS):   {SignatureNotValid, "a certificate is used outside its limits"},
	uint32(windows.TRUST_E_EXPLICIT_DISTRUST):   {SignatureNotValid, "the signer is marked as not trusted on this computer"},
	uint32(windows.TRUST_E_SUBJECT_NOT_TRUSTED): {SignatureNotValid, "the signature is not trusted"},
	uint32(windows.CERT_E_EXPIRED):              {SignatureNotValid, "the certificate has expired"},
	uint32(windows.CERT_E_UNTRUSTEDROOT):        {SignatureNotValid, "the certificate comes from an issuer this computer does not trust"},
	uint32(windows.CERT_E_UNTRUSTEDTESTROOT):    {SignatureNotValid, "the file is signed with a test certificate"},
	uint32(windows.CERT_E_UNTRUSTEDCA):          {SignatureNotValid, "an issuer of the certificate is not trusted"},
	uint32(windows.CERT_E_CHAINING):             {SignatureNotValid, "the chain to a trusted issuer cannot be built"},
	uint32(windows.CERT_E_REVOKED):              {SignatureNotValid, "the certificate was revoked"},
	uint32(windows.CRYPT_E_REVOKED):             {SignatureNotValid, "the certificate was revoked"},
	uint32(windows.CERT_E_WRONG_USAGE):          {SignatureNotValid, "the certificate is not meant for signing programs"},
	uint32(windows.CERT_E_PURPOSE):              {SignatureNotValid, "the certificate is not meant for signing programs"},
}

// trustState turns the answer of WinVerifyTrust into a state and its reason.
func trustState(code uint32) (state, reason string) {
	if r, ok := trustResults[code]; ok {
		return r.state, r.reason
	}
	return SignatureCouldNotVerify, fmt.Sprintf("Windows answered 0x%08X: %v", code, syscall.Errno(code))
}

func unverified(why string) *Signature {
	return &Signature{State: SignatureCouldNotVerify, Reason: why}
}

// readSignature checks the signature inside the file first, then the Windows
// catalogs; "not signed" is said only after both. No window, no network.
func readSignature(apiPath string) *Signature {
	file, err := os.Open(apiPath)
	if err != nil {
		return unverified(reason(err))
	}
	defer file.Close()
	name, err := windows.UTF16PtrFromString(apiPath)
	if err != nil {
		return unverified(reason(err))
	}
	handle := windows.Handle(file.Fd())

	info := &windows.WinTrustFileInfo{FilePath: name, File: handle}
	info.Size = uint32(unsafe.Sizeof(*info))
	sig := verifyTrust(windows.WTD_CHOICE_FILE, unsafe.Pointer(info))
	runtime.KeepAlive(info)
	if sig.State != SignatureNotSigned {
		sig.Source = sourceEmbedded
		return sig
	}
	if hasCertificateTable(file) {
		return &Signature{State: SignatureNotValid, Source: sourceEmbedded, Revocation: revocationNotChecked,
			Reason: "the signature inside the file cannot be read"}
	}
	return catalogSignature(name, handle)
}

// hasCertificateTable reports whether a program header points at a signature.
func hasCertificateTable(file *os.File) bool {
	f, err := pe.NewFile(file)
	if err != nil {
		return false
	}
	var dir pe.DataDirectory
	switch h := f.OptionalHeader.(type) {
	case *pe.OptionalHeader32:
		dir = h.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
	case *pe.OptionalHeader64:
		dir = h.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
	}
	return dir.Size != 0
}

// verifyTrust runs one WinVerifyTrust check and always closes its state.
func verifyTrust(choice uint32, subject unsafe.Pointer) *Signature {
	data := &windows.WinTrustData{
		UIChoice:                        windows.WTD_UI_NONE,
		RevocationChecks:                windows.WTD_REVOKE_NONE,
		UnionChoice:                     choice,
		FileOrCatalogOrBlobOrSgnrOrCert: subject,
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
		ProvFlags:                       windows.WTD_CACHE_ONLY_URL_RETRIEVAL | windows.WTD_REVOCATION_CHECK_NONE,
	}
	data.Size = uint32(unsafe.Sizeof(*data))
	action := windows.WINTRUST_ACTION_GENERIC_VERIFY_V2
	noWindow := windows.HWND(windows.InvalidHandle)

	err := windows.WinVerifyTrustEx(noWindow, &action, data)
	defer func() {
		data.StateAction = windows.WTD_STATEACTION_CLOSE
		_ = windows.WinVerifyTrustEx(noWindow, &action, data)
	}()

	var code uint32
	if err != nil {
		var errno syscall.Errno
		if !errors.As(err, &errno) {
			return unverified(reason(err))
		}
		code = uint32(errno)
	}
	sig := &Signature{}
	sig.State, sig.Reason = trustState(code)
	if sig.State == SignatureValid || sig.State == SignatureNotValid {
		sig.Revocation = revocationNotChecked
		sig.Signer = signerName(data.StateData)
	}
	return sig
}

var (
	wintrust = windows.NewLazySystemDLL("wintrust.dll")

	procProvDataFromStateData = wintrust.NewProc("WTHelperProvDataFromStateData")
	procProvSignerFromChain   = wintrust.NewProc("WTHelperGetProvSignerFromChain")
	procProvCertFromChain     = wintrust.NewProc("WTHelperGetProvCertFromChain")

	procAcquireContext = wintrust.NewProc("CryptCATAdminAcquireContext2")
	procReleaseContext = wintrust.NewProc("CryptCATAdminReleaseContext")
	procCalcHash       = wintrust.NewProc("CryptCATAdminCalcHashFromFileHandle2")
	procEnumCatalog    = wintrust.NewProc("CryptCATAdminEnumCatalogFromHash")
	procReleaseCatalog = wintrust.NewProc("CryptCATAdminReleaseCatalogContext")
	procCatalogInfo    = wintrust.NewProc("CryptCATCatalogInfoFromContext")
)

// providerCert is the head of CRYPT_PROVIDER_CERT.
type providerCert struct {
	size uint32
	cert *windows.CertContext
}

// signerName is the display name of the first signer of a verified state.
func signerName(state windows.Handle) string {
	for _, p := range []*windows.LazyProc{procProvDataFromStateData, procProvSignerFromChain, procProvCertFromChain} {
		if p.Find() != nil {
			return ""
		}
	}
	provider, _, _ := procProvDataFromStateData.Call(uintptr(state))
	if provider == 0 {
		return ""
	}
	signer, _, _ := procProvSignerFromChain.Call(provider, 0, 0, 0)
	if signer == 0 {
		return ""
	}
	r, _, _ := procProvCertFromChain.Call(signer, 0)
	// The pointer is into memory Windows owns, read before the state is closed.
	pc := *(**providerCert)(unsafe.Pointer(&r))
	if pc == nil || pc.cert == nil {
		return ""
	}
	name := make([]uint16, 256)
	windows.CertGetNameString(pc.cert, windows.CERT_NAME_SIMPLE_DISPLAY_TYPE, 0, nil, &name[0], uint32(len(name)))
	return windows.UTF16ToString(name)
}

// catalogInfo is CATALOG_INFO.
type catalogInfo struct {
	size uint32
	file [windows.MAX_PATH]uint16
}

// wintrustCatalogInfo is WINTRUST_CATALOG_INFO.
type wintrustCatalogInfo struct {
	size           uint32
	catalogVersion uint32
	catalogPath    *uint16
	memberTag      *uint16
	memberPath     *uint16
	memberFile     windows.Handle
	hash           *byte
	hashSize       uint32
	catalogContext uintptr
	catAdmin       uintptr
}

// catalogSignature looks the file up in the Windows catalogs. Old catalogs are
// indexed by SHA1, so both hashes are tried.
func catalogSignature(name *uint16, file windows.Handle) *Signature {
	for _, p := range []*windows.LazyProc{procAcquireContext, procReleaseContext, procCalcHash,
		procEnumCatalog, procReleaseCatalog, procCatalogInfo} {
		if err := p.Find(); err != nil {
			return unverified("the catalog check is not available: " + reason(err))
		}
	}
	for _, algorithm := range []string{"SHA256", "SHA1"} {
		sig, err := lookupCatalog(algorithm, name, file)
		if err != nil {
			return unverified("the Windows catalogs could not be searched: " + reason(err))
		}
		if sig != nil {
			return sig
		}
	}
	return &Signature{State: SignatureNotSigned}
}

// lookupCatalog returns nil and no error when no catalog holds the file.
func lookupCatalog(algorithm string, name *uint16, file windows.Handle) (*Signature, error) {
	alg, err := windows.UTF16PtrFromString(algorithm)
	if err != nil {
		return nil, err
	}
	var admin uintptr
	if ok, _, e := procAcquireContext.Call(uintptr(unsafe.Pointer(&admin)), 0, uintptr(unsafe.Pointer(alg)), 0, 0); ok == 0 {
		return nil, e
	}
	defer procReleaseContext.Call(admin, 0)

	if _, err := windows.Seek(file, 0, 0); err != nil {
		return nil, err
	}
	hash := make([]byte, 64)
	size := uint32(len(hash))
	if ok, _, e := procCalcHash.Call(admin, uintptr(file), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&hash[0])), 0); ok == 0 {
		return nil, e
	}
	hash = hash[:size]

	catalog, _, e := procEnumCatalog.Call(admin, uintptr(unsafe.Pointer(&hash[0])), uintptr(size), 0, 0)
	if catalog == 0 {
		if errors.Is(e, windows.ERROR_NOT_FOUND) {
			return nil, nil
		}
		return nil, e
	}
	defer procReleaseCatalog.Call(admin, catalog, 0)

	found := &catalogInfo{}
	found.size = uint32(unsafe.Sizeof(*found))
	if ok, _, e := procCatalogInfo.Call(catalog, uintptr(unsafe.Pointer(found)), 0); ok == 0 {
		return nil, e
	}
	tag, err := windows.UTF16PtrFromString(strings.ToUpper(hex.EncodeToString(hash)))
	if err != nil {
		return nil, err
	}
	member := &wintrustCatalogInfo{
		catalogPath: &found.file[0],
		memberTag:   tag,
		memberPath:  name,
		memberFile:  file,
		hash:        &hash[0],
		hashSize:    size,
		catAdmin:    admin,
	}
	member.size = uint32(unsafe.Sizeof(*member))
	sig := verifyTrust(windows.WTD_CHOICE_CATALOG, unsafe.Pointer(member))
	runtime.KeepAlive(member)
	sig.Source = sourceCatalog
	// A catalog that lists the file but does not verify it is never "not signed".
	if sig.State == SignatureNotSigned {
		sig.State, sig.Revocation = SignatureNotValid, revocationNotChecked
		sig.Reason = "the catalog that lists the file is not signed"
	}
	return sig, nil
}
