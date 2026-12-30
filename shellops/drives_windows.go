//go:build windows

package shellops

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/cmdmask"
)

const (
	// MappedScopeConnected marks a mapping that is connected now.
	MappedScopeConnected = "connected"
	// MappedScopeRemembered marks a saved mapping that is not connected now.
	MappedScopeRemembered = "remembered"

	// DriveAuto asks ConnectMappedDrive to take the highest free drive letter.
	DriveAuto = "*"

	resourceConnected  = 0x00000001
	resourceRemembered = 0x00000003
	resourceTypeDisk   = 0x00000001

	connectUpdateProfile = 0x00000001
	connectTemporary     = 0x00000004

	errnoNoMoreItems       = windows.Errno(259)
	errnoMoreData          = windows.Errno(234)
	errnoConnectionUnavail = windows.Errno(1201)
	errnoNotConnected      = windows.Errno(2250)
)

// NetResource is one disk entry reported by the network provider router.
type NetResource struct {
	LocalName  string
	RemoteName string
	Provider   string
}

// NetDriveBackend is the seam over mpr.dll, so that unit tests never touch the
// drive mappings of the host.
type NetDriveBackend interface {
	// Enumerate lists disk resources of RESOURCE_CONNECTED or RESOURCE_REMEMBERED.
	Enumerate(scope uint32) ([]NetResource, error)
	// AddConnection maps remote to local. A nil password means the current or
	// saved credentials; an empty username means the current user.
	AddConnection(local, remote, username string, password *string, flags uint32) error
	// CancelConnection removes a redirected device or a deviceless connection.
	CancelConnection(name string, flags uint32, force bool) error
	// GetConnection returns the remote name behind a drive letter.
	GetConnection(local string) (string, error)
	// LogicalDrives returns the bit mask of the drive letters in use.
	LogicalDrives() (uint32, error)
}

var netDrivesMu sync.RWMutex
var netDrives NetDriveBackend = mprBackend{}

// SetNetDriveBackend replaces the package-level mapped-drive backend (nil resets
// to the default mpr.dll backend) and returns a restore function.
func SetNetDriveBackend(b NetDriveBackend) func() {
	netDrivesMu.Lock()
	prev := netDrives
	if b == nil {
		netDrives = mprBackend{}
	} else {
		netDrives = b
	}
	netDrivesMu.Unlock()
	return func() {
		netDrivesMu.Lock()
		netDrives = prev
		netDrivesMu.Unlock()
	}
}

// MappedDrive describes one connected or remembered disk mapping. Drive is empty
// for a connection that has no drive letter.
type MappedDrive struct {
	Drive      string `json:"drive,omitempty"`
	Remote     string `json:"remote"`
	Provider   string `json:"provider,omitempty"`
	Scope      string `json:"scope"`
	Persistent bool   `json:"persistent"`
}

// ConnectDriveRequest configures mapping a UNC share. The password comes only
// from the environment variable named by PasswordEnv or from Prompt.
type ConnectDriveRequest struct {
	Remote      string `json:"remote"`
	Drive       string `json:"drive,omitempty"`
	Username    string `json:"username,omitempty"`
	PasswordEnv string `json:"passwordEnv,omitempty"`
	// Password exists only to be refused: an inline value is never accepted.
	Password   string `json:"password,omitempty"`
	Persistent bool   `json:"persistent,omitempty"`
	DryRun     bool   `json:"dryRun,omitempty"`
	// Prompt asks the person at the terminal; it is not called on a dry run.
	Prompt func(username, remote string) (string, error) `json:"-"`
}

// ConnectDriveResult reports the validated or executed mapping.
type ConnectDriveResult struct {
	Drive      string `json:"drive"`
	Remote     string `json:"remote"`
	Persistent bool   `json:"persistent"`
	DryRun     bool   `json:"dryRun"`
	Connected  bool   `json:"connected"`
	Summary    string `json:"summary"`
}

// DisconnectDriveRequest configures removing a mapping by drive letter or share.
type DisconnectDriveRequest struct {
	Target        string `json:"target"`
	UpdateProfile bool   `json:"updateProfile,omitempty"`
	Force         bool   `json:"force,omitempty"`
	DryRun        bool   `json:"dryRun,omitempty"`
}

// DisconnectDriveResult reports the validated or executed removal. Names holds
// every drive letter or share the request resolves to.
type DisconnectDriveResult struct {
	Target       string   `json:"target"`
	Names        []string `json:"names"`
	DryRun       bool     `json:"dryRun"`
	Disconnected bool     `json:"disconnected"`
	Summary      string   `json:"summary"`
}

// ListMappedDrives returns connected and remembered disk mappings, merged by
// drive letter and ordered by it.
func ListMappedDrives() ([]MappedDrive, error) {
	connected, err := netDrives.Enumerate(resourceConnected)
	if err != nil {
		return nil, fmt.Errorf("shellops: list connected drives: %w", err)
	}
	remembered, err := netDrives.Enumerate(resourceRemembered)
	if err != nil {
		return nil, fmt.Errorf("shellops: list remembered drives: %w", err)
	}

	out := make([]MappedDrive, 0, len(connected)+len(remembered))
	byDrive := map[string]int{}
	for _, r := range connected {
		drive := strings.ToUpper(r.LocalName)
		if drive != "" {
			byDrive[drive] = len(out)
		}
		out = append(out, MappedDrive{Drive: drive, Remote: r.RemoteName, Provider: r.Provider, Scope: MappedScopeConnected})
	}
	for _, r := range remembered {
		drive := strings.ToUpper(r.LocalName)
		if i, ok := byDrive[drive]; ok {
			// A temporary mapping may sit over a saved one for another share.
			out[i].Persistent = sameShare(out[i].Remote, r.RemoteName)
			continue
		}
		out = append(out, MappedDrive{Drive: drive, Remote: r.RemoteName, Provider: r.Provider, Scope: MappedScopeRemembered, Persistent: true})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Drive != out[j].Drive {
			return out[i].Drive < out[j].Drive
		}
		return strings.ToLower(out[i].Remote) < strings.ToLower(out[j].Remote)
	})
	return out, nil
}

// ConnectMappedDrive maps a UNC share to a drive letter, or to the highest free
// one for "*" or an empty Drive. Errors never repeat a rejected input, because
// it may hold a password.
func ConnectMappedDrive(req ConnectDriveRequest) (ConnectDriveResult, error) {
	var none ConnectDriveResult
	if req.Password != "" {
		return none, fmt.Errorf("%w: an inline password is not accepted, use passwordEnv or the prompt", ErrRefused)
	}
	remote, err := validateUNC(req.Remote)
	if err != nil {
		return none, err
	}
	if hasAnyControlChar(req.Username) {
		return none, fmt.Errorf("%w: username contains control character", ErrInvalidTarget)
	}
	if strings.Contains(req.Username, ":") {
		return none, fmt.Errorf("%w: username must not contain ':' (an inline password is not accepted)", ErrRefused)
	}

	var password *string
	if req.PasswordEnv != "" {
		if !isEnvName(req.PasswordEnv) {
			return none, fmt.Errorf("%w: passwordEnv must be the name of an environment variable", ErrRefused)
		}
		value, ok := os.LookupEnv(req.PasswordEnv)
		if !ok || value == "" {
			return none, fmt.Errorf("%w: the environment variable named by passwordEnv is not set", ErrNotFound)
		}
		password = &value
	}

	drive, err := chooseDrive(req.Drive)
	if err != nil {
		return none, err
	}

	res := ConnectDriveResult{Drive: drive, Remote: remote, Persistent: req.Persistent, DryRun: req.DryRun}
	summary := fmt.Sprintf("connect %s -> %s", drive, remote)
	if req.Username != "" {
		summary += " as " + req.Username
	}
	if req.Persistent {
		summary += " (persistent)"
	}
	if req.DryRun {
		res.Summary = cmdmask.Mask("dry run: " + summary)
		return res, nil
	}

	if password == nil && req.Prompt != nil {
		value, promptErr := req.Prompt(req.Username, remote)
		if promptErr != nil {
			// The cause is dropped: it may repeat what was typed.
			return none, fmt.Errorf("%w: password prompt failed or was cancelled", ErrRefused)
		}
		password = &value
	}

	flags := uint32(connectTemporary)
	if req.Persistent {
		flags = connectUpdateProfile
	}
	if err := netDrives.AddConnection(drive, remote, req.Username, password, flags); err != nil {
		return none, fmt.Errorf("shellops: %s: %w", cmdmask.Mask(summary), err)
	}
	res.Connected = true
	res.Summary = cmdmask.Mask(summary)
	return res, nil
}

// DisconnectMappedDrive removes the mapping of a drive letter, or every mapping
// of a UNC share. Local and system drives are refused.
func DisconnectMappedDrive(req DisconnectDriveRequest) (DisconnectDriveResult, error) {
	var none DisconnectDriveResult
	target := strings.TrimSpace(req.Target)
	var names []string
	if strings.HasPrefix(target, `\\`) {
		remote, err := validateUNC(req.Target)
		if err != nil {
			return none, err
		}
		target = remote
		if names, err = shareNames(remote); err != nil {
			return none, err
		}
	} else {
		if hasAnyControlChar(req.Target) {
			return none, fmt.Errorf("%w: target contains control character", ErrInvalidTarget)
		}
		drive, ok := parseDrive(target)
		if !ok {
			return none, fmt.Errorf("%w: target is neither a drive letter (X:) nor a UNC share", ErrInvalidTarget)
		}
		if err := requireNetworkDrive(drive); err != nil {
			return none, err
		}
		target, names = drive, []string{drive}
	}

	res := DisconnectDriveResult{Target: target, Names: names, DryRun: req.DryRun}
	summary := "disconnect " + strings.Join(names, ", ")
	if req.UpdateProfile {
		summary += " (update profile)"
	}
	if req.Force {
		summary += " (force)"
	}
	if req.DryRun {
		res.Summary = cmdmask.Mask("dry run: " + summary)
		return res, nil
	}

	var flags uint32
	if req.UpdateProfile {
		flags = connectUpdateProfile
	}
	for i, name := range names {
		if err := netDrives.CancelConnection(name, flags, req.Force); err != nil {
			return none, fmt.Errorf("shellops: disconnect %s (%d of %d done): %w", cmdmask.Mask(name), i, len(names), err)
		}
	}
	res.Disconnected = true
	res.Summary = cmdmask.Mask(summary)
	return res, nil
}

// shareNames resolves a share to the drive letters mapped to it, or to the share
// itself for a deviceless connection.
func shareNames(remote string) ([]string, error) {
	list, err := ListMappedDrives()
	if err != nil {
		return nil, err
	}
	var letters []string
	deviceless := false
	for _, m := range list {
		if !sameShare(m.Remote, remote) {
			continue
		}
		if m.Drive == "" {
			deviceless = true
		} else {
			letters = append(letters, m.Drive)
		}
	}
	if deviceless {
		letters = append(letters, remote)
	}
	if len(letters) == 0 {
		return nil, fmt.Errorf("%w: no connection to %s", ErrNotFound, cmdmask.Mask(remote))
	}
	return letters, nil
}

func requireNetworkDrive(drive string) error {
	system := os.Getenv("SystemDrive")
	if system == "" {
		system = "C:"
	}
	if strings.EqualFold(drive, system) {
		return fmt.Errorf("%w: %s is the system drive", ErrRefused, drive)
	}
	_, err := netDrives.GetConnection(drive)
	if err == nil || errors.Is(err, errnoConnectionUnavail) {
		return nil
	}
	if !errors.Is(err, errnoNotConnected) {
		return fmt.Errorf("%w: %s is not a network drive: %w", ErrRefused, drive, err)
	}
	remembered, err := netDrives.Enumerate(resourceRemembered)
	if err != nil {
		return fmt.Errorf("shellops: list remembered drives: %w", err)
	}
	for _, r := range remembered {
		if strings.EqualFold(r.LocalName, drive) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s is not a network drive", ErrRefused, drive)
}

// chooseDrive validates a requested letter, or picks one for "*". A letter is
// taken when a volume holds it or a saved mapping remembers it.
func chooseDrive(raw string) (string, error) {
	if hasAnyControlChar(raw) {
		return "", fmt.Errorf("%w: drive contains control character", ErrInvalidTarget)
	}
	want := strings.TrimSpace(raw)
	auto := want == "" || want == DriveAuto
	if !auto {
		var ok bool
		if want, ok = parseDrive(want); !ok {
			return "", fmt.Errorf("%w: drive must be a letter (X:) or *", ErrInvalidTarget)
		}
	}
	used, err := netDrives.LogicalDrives()
	if err != nil {
		return "", fmt.Errorf("shellops: read drive letters: %w", err)
	}
	remembered, err := netDrives.Enumerate(resourceRemembered)
	if err != nil {
		return "", fmt.Errorf("shellops: list remembered drives: %w", err)
	}
	for _, r := range remembered {
		if d, ok := parseDrive(r.LocalName); ok {
			used |= 1 << (d[0] - 'A')
		}
	}
	if !auto {
		if used&(1<<(want[0]-'A')) != 0 {
			return "", fmt.Errorf("%w: drive letter %s is already in use", ErrRefused, want)
		}
		return want, nil
	}
	// A: and B: are left alone, as `net use *` leaves them.
	for c := byte('Z'); c >= 'C'; c-- {
		if used&(1<<(c-'A')) == 0 {
			return string([]byte{c, ':'}), nil
		}
	}
	return "", fmt.Errorf("%w: no free drive letter", ErrRefused)
}

// parseDrive accepts X: or X:\ and returns the upper-case X: form.
func parseDrive(s string) (string, bool) {
	s = strings.TrimSuffix(s, `\`)
	if len(s) != 2 || s[1] != ':' || !isASCIILetter(s[0]) {
		return "", false
	}
	return strings.ToUpper(s), true
}

// validateUNC checks a \\server\share[\path] name and drops a trailing slash.
// A ':' is refused, so user:password@server cannot pass.
func validateUNC(raw string) (string, error) {
	if hasAnyControlChar(raw) {
		return "", fmt.Errorf("%w: share contains control character", ErrInvalidTarget)
	}
	s := strings.TrimSuffix(strings.TrimSpace(raw), `\`)
	if IsRawDevicePath(s) {
		return "", fmt.Errorf("%w: raw device path is blocked", ErrRefused)
	}
	bad := fmt.Errorf("%w: share must have the form \\\\server\\share", ErrInvalidTarget)
	if !strings.HasPrefix(s, `\\`) || strings.ContainsAny(s, `:"<>|*?/`) {
		return "", bad
	}
	parts := strings.Split(s[2:], `\`)
	if len(parts) < 2 {
		return "", bad
	}
	for _, p := range parts {
		if strings.TrimSpace(p) == "" || p == "." || p == ".." {
			return "", bad
		}
	}
	return s, nil
}

func sameShare(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, `\`), strings.TrimSuffix(b, `\`))
}

func isEnvName(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isASCIILetter(c) && c != '_' && (i == 0 || !isASCIIDigit(c)) {
			return false
		}
	}
	return s != ""
}

var (
	mprDLL                    = windows.NewLazySystemDLL("mpr.dll")
	procWNetOpenEnumW         = mprDLL.NewProc("WNetOpenEnumW")
	procWNetEnumResourceW     = mprDLL.NewProc("WNetEnumResourceW")
	procWNetCloseEnum         = mprDLL.NewProc("WNetCloseEnum")
	procWNetAddConnection2W   = mprDLL.NewProc("WNetAddConnection2W")
	procWNetCancelConnection2 = mprDLL.NewProc("WNetCancelConnection2W")
	procWNetGetConnectionW    = mprDLL.NewProc("WNetGetConnectionW")
)

// netResourceW mirrors NETRESOURCEW.
type netResourceW struct {
	scope       uint32
	kind        uint32
	displayType uint32
	usage       uint32
	localName   *uint16
	remoteName  *uint16
	comment     *uint16
	provider    *uint16
}

type mprBackend struct{}

func wnetError(code uintptr) error {
	if code == 0 {
		return nil
	}
	return windows.Errno(code)
}

func (mprBackend) Enumerate(scope uint32) ([]NetResource, error) {
	var handle windows.Handle
	code, _, _ := procWNetOpenEnumW.Call(uintptr(scope), resourceTypeDisk, 0, 0, uintptr(unsafe.Pointer(&handle)))
	if err := wnetError(code); err != nil {
		return nil, err
	}
	defer procWNetCloseEnum.Call(uintptr(handle))

	var out []NetResource
	size := uint32(16 * 1024)
	for {
		buf := make([]byte, size)
		count := ^uint32(0)
		used := size
		code, _, _ := procWNetEnumResourceW.Call(
			uintptr(handle),
			uintptr(unsafe.Pointer(&count)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&used)),
		)
		switch err := wnetError(code); err {
		case nil:
			for _, r := range unsafe.Slice((*netResourceW)(unsafe.Pointer(&buf[0])), count) {
				out = append(out, NetResource{
					LocalName:  windows.UTF16PtrToString(r.localName),
					RemoteName: windows.UTF16PtrToString(r.remoteName),
					Provider:   windows.UTF16PtrToString(r.provider),
				})
			}
		case errnoNoMoreItems:
			return out, nil
		case errnoMoreData:
			// Not one entry fitted: used holds the size it needs.
			size = max(used, size*2)
		default:
			return nil, err
		}
	}
}

func (mprBackend) AddConnection(local, remote, username string, password *string, flags uint32) error {
	localPtr, err := windows.UTF16PtrFromString(local)
	if err != nil {
		return err
	}
	remotePtr, err := windows.UTF16PtrFromString(remote)
	if err != nil {
		return err
	}
	var userPtr, passwordPtr *uint16
	if username != "" {
		if userPtr, err = windows.UTF16PtrFromString(username); err != nil {
			return err
		}
	}
	if password != nil {
		wide, convErr := windows.UTF16FromString(*password)
		if convErr != nil {
			return errors.New("password contains a NUL character")
		}
		defer clear(wide)
		passwordPtr = &wide[0]
	}
	resource := netResourceW{kind: resourceTypeDisk, localName: localPtr, remoteName: remotePtr}
	code, _, _ := procWNetAddConnection2W.Call(
		uintptr(unsafe.Pointer(&resource)),
		uintptr(unsafe.Pointer(passwordPtr)),
		uintptr(unsafe.Pointer(userPtr)),
		uintptr(flags),
	)
	return wnetError(code)
}

func (mprBackend) CancelConnection(name string, flags uint32, force bool) error {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	var forceFlag uintptr
	if force {
		forceFlag = 1
	}
	code, _, _ := procWNetCancelConnection2.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(flags), forceFlag)
	return wnetError(code)
}

func (mprBackend) GetConnection(local string) (string, error) {
	localPtr, err := windows.UTF16PtrFromString(local)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	code, _, _ := procWNetGetConnectionW.Call(
		uintptr(unsafe.Pointer(localPtr)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if err := wnetError(code); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

func (mprBackend) LogicalDrives() (uint32, error) {
	return windows.GetLogicalDrives()
}
