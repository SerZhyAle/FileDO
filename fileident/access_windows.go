//go:build windows

package fileident

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const namedLimit = 5

// Access says who may read and who may change a file, from its permission list
// alone: what a group denies is not taken away from a member named separately.
type Access struct {
	Read       []string `json:"read"`
	ReadMore   int      `json:"readMore,omitempty"`
	Change     []string `json:"change"`
	ChangeMore int      `json:"changeMore,omitempty"`
	Unverified string   `json:"couldNotVerify,omitempty"`
}

// String is the card line, without its label.
func (a *Access) String() string {
	if a.Unverified != "" {
		return CouldNotVerify + " (" + a.Unverified + ")"
	}
	return "read: " + nameList(a.Read, a.ReadMore) + "; change: " + nameList(a.Change, a.ChangeMore)
}

func nameList(names []string, more int) string {
	if len(names) == 0 {
		return "nobody"
	}
	s := strings.Join(names, ", ")
	if more > 0 {
		s += fmt.Sprintf(" and %d more", more)
	}
	return s
}

const (
	aceAllowed     = 0
	aceDenied      = 1
	aceInheritOnly = 0x08

	fileReadData   = 0x0001
	fileWriteData  = 0x0002
	fileAppendData = 0x0004

	readRights   = fileReadData | windows.GENERIC_READ | windows.GENERIC_ALL
	changeRights = fileWriteData | fileAppendData | windows.DELETE | windows.WRITE_DAC |
		windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL
)

func readAccess(apiPath string) *Access {
	sd, err := windows.GetNamedSecurityInfo(apiPath, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return &Access{Unverified: reason(err)}
	}
	dacl, _, err := sd.DACL()
	if err != nil && err != windows.ERROR_OBJECT_NOT_FOUND {
		return &Access{Unverified: reason(err)}
	}
	if dacl == nil { // no permission list at all
		return &Access{Read: []string{"everyone"}, Change: []string{"everyone"}}
	}

	type entry struct {
		sid             *windows.SID
		granted, denied uint32
	}
	var entries []*entry
	byID := map[string]*entry{}
	var deniedToAll uint32
	for i := uint32(0); ; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil {
			break
		}
		kind := ace.Header.AceType
		if ace.Header.AceFlags&aceInheritOnly != 0 || (kind != aceAllowed && kind != aceDenied) {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		id := sid.String()
		e := byID[id]
		if e == nil {
			e = &entry{sid: sid}
			byID[id] = e
			entries = append(entries, e)
		}
		mask := uint32(ace.Mask)
		if kind == aceDenied {
			e.denied |= mask
			if sid.IsWellKnown(windows.WinWorldSid) {
				deniedToAll |= mask
			}
		} else {
			e.granted |= mask &^ (e.denied | deniedToAll)
		}
	}

	a := &Access{Read: []string{}, Change: []string{}}
	for _, e := range entries {
		read, change := e.granted&readRights != 0, e.granted&changeRights != 0
		if !read && !change {
			continue
		}
		name := accountName(e.sid)
		if read {
			addName(&a.Read, &a.ReadMore, name)
		}
		if change {
			addName(&a.Change, &a.ChangeMore, name)
		}
	}
	return a
}

func addName(names *[]string, more *int, name string) {
	switch {
	case slices.Contains(*names, name):
	case len(*names) < namedLimit:
		*names = append(*names, name)
	default:
		*more++
	}
}

var lookupLocal = windows.NewLazySystemDLL("sechost.dll").NewProc("LookupAccountSidLocalW")

// accountNames keeps the names Windows gave, for a resident process: asking is
// most of the cost of the facts of one file. A renamed account shows its old name
// for that long.
var accountNames sync.Map // SID text -> knownAccount

const accountNameTTL = time.Minute

type knownAccount struct {
	name  string
	asked time.Time
}

func accountName(sid *windows.SID) string {
	id := sid.String()
	if known, ok := accountNames.Load(id); ok && time.Since(known.(knownAccount).asked) < accountNameTTL {
		return known.(knownAccount).name
	}
	name, ok := askAccountName(sid)
	if !ok {
		return id
	}
	accountNames.Store(id, knownAccount{name: name, asked: time.Now()})
	return name
}

// askAccountName asks this computer only, so a domain that does not answer is never
// waited for; an account it does not know is shown as its SID.
func askAccountName(sid *windows.SID) (string, bool) {
	if lookupLocal.Find() == nil {
		name, domain := make([]uint16, 257), make([]uint16, 257)
		nameLen, domainLen := uint32(len(name)), uint32(len(domain))
		var use uint32
		ok, _, _ := lookupLocal.Call(uintptr(unsafe.Pointer(sid)),
			uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&nameLen)),
			uintptr(unsafe.Pointer(&domain[0])), uintptr(unsafe.Pointer(&domainLen)),
			uintptr(unsafe.Pointer(&use)))
		if ok != 0 && windows.UTF16ToString(name) != "" {
			if d := windows.UTF16ToString(domain); d != "" {
				return d + `\` + windows.UTF16ToString(name), true
			}
			return windows.UTF16ToString(name), true
		}
	}
	return "", false
}
