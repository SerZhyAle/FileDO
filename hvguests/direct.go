package hvguests

// The guest list read from Hyper-V's own WMI classes, as Get-VM,
// Get-VMHardDiskDrive and Get-VMNetworkAdapter give it. Starting Windows
// PowerShell with the Hyper-V module took over three seconds a question
// (FILEDO-1558). Whatever is not certain to come out the same is an error here,
// and the caller then runs the script.

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// ErrPermission reports that the caller may not read Hyper-V guests through WMI.
var ErrPermission = errors.New("the caller may not read Hyper-V guests")

// row is the wanted properties of one WMI object; one without a value is absent.
type row map[string][]string

func (r row) text(name string) string {
	if v := r[name]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// number is 0 for a property without a value, as the module reads it.
func (r row) number(name string) (int64, error) {
	s := r.text(name)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	return n, nil
}

// asker returns the rows of one class: where is a WQL condition or empty. It is
// called from several goroutines at once.
type asker func(class, where string, properties ...string) ([]row, error)

const (
	idPrefix         = `Microsoft:`
	networkPrefix    = `Microsoft:GuestNetwork\`
	generationPrefix = "Microsoft:Hyper-V:SubType:"

	subTypeIDE      = "Microsoft:Hyper-V:Emulated IDE Controller"
	subTypeSCSI     = "Microsoft:Hyper-V:Synthetic SCSI Controller"
	subTypeDisk     = "Microsoft:Hyper-V:Synthetic Disk Drive"
	subTypePhysical = "Microsoft:Hyper-V:Physical Disk Drive"

	healthOK   = 5
	stateOther = 1

	stateOff       = "3"
	stateSaved     = "6"
	stateFastSaved = "32779"
)

// states are the names Get-VM prints for the numbers of a guest's state.
var states = map[int64]string{
	2: "Running", 3: "Off", 4: "Stopping", 6: "Saved", 9: "Paused", 10: "Starting", 11: "Reset",
	32773: "Saving", 32776: "Pausing", 32777: "Resuming", 32779: "FastSaved", 32780: "FastSaving",
}

// otherStates are the words of a guest whose state number is "other".
var otherStates = map[string]string{
	"quiescing": "Pausing", "resuming": "Resuming", "saving": "Saving", "fastsaving": "FastSaving",
}

func stateName(number int64, other string, health int64) (string, error) {
	name := states[number]
	if number == stateOther {
		name = otherStates[strings.ToLower(other)]
	}
	if name == "" {
		return "", fmt.Errorf("unknown guest state %d", number)
	}
	if health != healthOK {
		name += "Critical"
	}
	return name, nil
}

// owner is the system an instance id belongs to, in lower case: the text between
// prefix and the next backslash.
func owner(id, prefix string) string {
	rest, ok := strings.CutPrefix(id, prefix)
	if !ok {
		return ""
	}
	rest, _, _ = strings.Cut(rest, `\`)
	return strings.ToLower(rest)
}

// keyOf is one key value of a WMI object path, unescaped and in lower case.
func keyOf(path, key string) string {
	_, rest, ok := strings.Cut(path, key+`="`)
	if !ok {
		return ""
	}
	rest, _, _ = strings.Cut(rest, `"`)
	return strings.ToLower(strings.ReplaceAll(rest, `\\`, `\`))
}

// tables are the rows a guest list is made of.
type tables struct {
	summaries, devices, files, physical, adapters []row
}

// fetch asks for the tables. The summaries come first: they say which guests
// can have an address, and that is the slow question.
func fetch(ask asker) (*tables, error) {
	t := &tables{}
	var err error
	if t.summaries, err = ask("Msvm_SummaryInformation", "", "Name", "ElementName", "EnabledState", "OtherEnabledState",
		"HealthState", "UpTime", "MemoryUsage", "NumberOfProcessors", "VirtualSystemSubType"); err != nil {
		return nil, err
	}
	if len(t.summaries) == 0 {
		// Without the right, WMI returns no summaries and no management service
		// (Msvm_ComputerSystem can still expose the host row to an ordinary user).
		// A caller with the right and zero guests sees the management service and
		// the host.
		mgmt, err := ask("Msvm_VirtualSystemManagementService", "", "Name")
		if err != nil {
			return t, err
		}
		if len(mgmt) == 0 {
			return t, ErrPermission
		}
		host, err := ask("Msvm_ComputerSystem", "", "Name")
		if err != nil {
			return t, err
		}
		if len(host) != 1 {
			return t, fmt.Errorf("no guests and %d systems", len(host))
		}
		return t, nil
	}
	var wg sync.WaitGroup
	var errs [3]error
	wg.Go(func() {
		t.devices, errs[0] = ask("Msvm_ResourceAllocationSettingData", "ResourceType = 5 OR ResourceType = 6 OR ResourceType = 17",
			"InstanceID", "ResourceSubType", "HostResource", "Parent", "AddressOnParent")
		if errs[0] == nil && slices.ContainsFunc(t.devices, func(d row) bool {
			return d.text("ResourceSubType") == subTypePhysical && d.text("HostResource") != ""
		}) {
			t.physical, errs[0] = ask("Msvm_DiskDrive", "", "DeviceID", "ElementName")
		}
	})
	wg.Go(func() {
		t.files, errs[1] = ask("Msvm_StorageAllocationSettingData", "ResourceSubType = 'Microsoft:Hyper-V:Virtual Hard Disk'",
			"HostResource", "Parent")
	})
	if where := t.awake(); where != "" {
		wg.Go(func() {
			t.adapters, errs[2] = ask("Msvm_GuestNetworkAdapterConfiguration", where, "InstanceID", "IPAddresses")
		})
	}
	wg.Wait()
	return t, errors.Join(errs[:]...)
}

// awake is the condition that picks the adapters of the guests that are neither
// off nor saved; only those report an address.
func (t *tables) awake() string {
	var each []string
	for _, s := range t.summaries {
		switch s.text("EnabledState") {
		case stateOff, stateSaved, stateFastSaved:
		default:
			each = append(each, "InstanceID LIKE '%"+s.text("Name")+"%'")
		}
	}
	return strings.Join(each, " OR ")
}

// guests makes the list; compare orders two names.
func (t *tables) guests(compare func(a, b string) int) ([]Guest, error) {
	known := map[string]bool{}
	for _, s := range t.summaries {
		known[strings.ToLower(s.text("Name"))] = true
	}
	disks, err := t.diskPaths(known)
	if err != nil {
		return nil, err
	}
	addresses, err := t.addresses()
	if err != nil {
		return nil, err
	}
	guests := make([]Guest, 0, len(t.summaries))
	for _, s := range t.summaries {
		id := strings.ToLower(s.text("Name"))
		number, err1 := s.number("EnabledState")
		health, err2 := s.number("HealthState")
		uptime, err3 := s.number("UpTime")
		memory, err4 := s.number("MemoryUsage")
		processors, err5 := s.number("NumberOfProcessors")
		generation, err6 := strconv.Atoi(strings.TrimPrefix(s.text("VirtualSystemSubType"), generationPrefix))
		state, err7 := stateName(number, s.text("OtherEnabledState"), health)
		if err := errors.Join(err1, err2, err3, err4, err5, err6, err7); err != nil {
			return nil, err
		}
		if id == "" || processors == 0 {
			return nil, errors.New("a guest has no id or no processors")
		}
		guests = append(guests, Guest{
			Name: s.text("ElementName"), ID: id, State: state,
			// The script's [int64] rounds the seconds, a half to the even number.
			UptimeSeconds:  int64(math.RoundToEven(float64(uptime) / 1000)),
			MemoryBytes:    memory << 20, // told in megabytes
			ProcessorCount: int(processors),
			Generation:     generation,
			Addresses:      append([]string{}, addresses[id]...),
			Disks:          append([]string{}, disks[id]...),
		})
	}
	slices.SortStableFunc(guests, func(a, b Guest) int { return compare(a.Name, b.Name) })
	return guests, nil
}

// byKey gives rows by one property, in lower case.
func byKey(rows []row, key string) map[string]row {
	out := make(map[string]row, len(rows))
	for _, r := range rows {
		out[strings.ToLower(r.text(key))] = r
	}
	return out
}

// place is one hard disk of a guest and where it is attached.
type place struct {
	controller string
	address    int64
	path       string
}

// diskPaths gives the hard disks of each guest: the IDE ones, then the SCSI
// ones, each by its place on the controller. A disk file is named by its path, a
// physical disk by the name Hyper-V gives it.
func (t *tables) diskPaths(guests map[string]bool) (map[string][]string, error) {
	fileOf := map[string]string{}
	for _, f := range t.files {
		fileOf[keyOf(f.text("Parent"), "InstanceID")] = f.text("HostResource")
	}
	physical := byKey(t.physical, "DeviceID")
	controllers := map[string]string{}
	for _, d := range t.devices {
		if s := d.text("ResourceSubType"); s == subTypeIDE || s == subTypeSCSI {
			controllers[strings.ToLower(d.text("InstanceID"))] = s
		}
	}
	ide, scsi := map[string][]place{}, map[string][]place{}
	for _, d := range t.devices {
		guest, subType := owner(d.text("InstanceID"), idPrefix), d.text("ResourceSubType")
		if !guests[guest] || (subType != subTypeDisk && subType != subTypePhysical) {
			continue // a template, a checkpoint, or no disk
		}
		address, err := d.number("AddressOnParent")
		if err != nil {
			return nil, err
		}
		p := place{controller: keyOf(d.text("Parent"), "InstanceID"), address: address}
		if subType == subTypeDisk {
			p.path = fileOf[strings.ToLower(d.text("InstanceID"))]
		} else {
			drive, ok := physical[keyOf(d.text("HostResource"), "DeviceID")]
			if !ok {
				return nil, errors.New("a physical disk of a guest is not there")
			}
			p.path = drive.text("ElementName")
		}
		if p.path == "" {
			continue // an empty drive
		}
		switch controllers[p.controller] {
		case subTypeIDE:
			ide[guest] = append(ide[guest], p)
		case subTypeSCSI:
			if have := scsi[guest]; len(have) > 0 && have[0].controller != p.controller {
				return nil, errors.New("a guest has disks on two SCSI controllers") // only the module knows their order
			}
			scsi[guest] = append(scsi[guest], p)
		default:
			return nil, errors.New("a guest has a disk on another kind of controller")
		}
	}
	out := map[string][]string{}
	for _, group := range []map[string][]place{ide, scsi} {
		for guest, places := range group {
			slices.SortFunc(places, func(a, b place) int {
				if c := strings.Compare(a.controller, b.controller); c != 0 {
					return c
				}
				return int(a.address - b.address)
			})
			for _, p := range places {
				out[guest] = append(out[guest], p.path)
			}
		}
	}
	return out, nil
}

// addresses gives the network addresses each guest reports.
func (t *tables) addresses() (map[string][]string, error) {
	out := map[string][]string{}
	for _, a := range t.adapters {
		found := slices.DeleteFunc(slices.Clone(a["IPAddresses"]), func(s string) bool { return s == "" })
		if len(found) == 0 {
			continue
		}
		guest := owner(a.text("InstanceID"), networkPrefix)
		if out[guest] != nil {
			return nil, errors.New("a guest has addresses on two adapters") // only the module knows their order
		}
		out[guest] = found
	}
	return out, nil
}
