package hvguests

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-ole/go-ole"
)

const (
	guestA = "05C390B5-A535-44FE-BED1-A8F28DB924A9"
	guestB = "7F995404-AA62-4B41-AB6A-A5DCE662E576"
)

func rowOf(pairs ...string) row {
	r := row{}
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			r[pairs[i]] = []string{pairs[i+1]}
		}
	}
	return r
}

func device(id, subType, parent, address, host string) row {
	if parent != "" {
		parent = `\\PC\root\virtualization\v2:Msvm_ResourceAllocationSettingData.InstanceID="` +
			strings.ReplaceAll("Microsoft:"+parent, `\`, `\\`) + `"`
	}
	return rowOf("InstanceID", "Microsoft:"+id, "ResourceSubType", subType, "Parent", parent, "AddressOnParent", address, "HostResource", host)
}

func drive(number string) string {
	return `\\PC\root\virtualization\v2:Msvm_DiskDrive.CreationClassName="Msvm_DiskDrive",DeviceID="Microsoft:353B3BE8\\` + number +
		`",SystemCreationClassName="Msvm_ComputerSystem",SystemName="PC"`
}

// sample is a computer with two guests: a running one of generation 2 with a
// checkpoint, and a saved one of generation 1 with physical disks.
func sample() map[string][]row {
	const checkpoint = "27900A65-1277-4E27-A4E0-F8B109AC806A"
	return map[string][]row{
		"Msvm_VirtualSystemManagementService": {rowOf("Name", "PC")},
		"Msvm_ComputerSystem":                 {rowOf("Name", "PC"), rowOf("Name", guestB), rowOf("Name", guestA)},
		"Msvm_SummaryInformation": {
			rowOf("Name", guestB, "ElementName", "beta", "EnabledState", "6", "HealthState", "5", "UpTime", "0",
				"NumberOfProcessors", "10", "VirtualSystemSubType", "Microsoft:Hyper-V:SubType:1"),
			rowOf("Name", guestA, "ElementName", "Alpha", "EnabledState", "2", "HealthState", "5", "UpTime", "372500",
				"MemoryUsage", "2314", "NumberOfProcessors", "4", "VirtualSystemSubType", "Microsoft:Hyper-V:SubType:2"),
		},
		"Msvm_ResourceAllocationSettingData": {
			device(`Definition\353B\Default`, subTypePhysical, "", "", ""),
			device(guestA+`\62\0`, subTypeSCSI, "", "", ""),
			device(guestA+`\62\0\1\D`, subTypeDisk, guestA+`\62\0`, "1", ""),
			device(guestA+`\62\0\0\D`, subTypeDisk, guestA+`\62\0`, "0", ""),
			device(guestA+`\62\0\2\D`, subTypeDisk, guestA+`\62\0`, "2", ""), // empty
			device(checkpoint+`\62\0`, subTypeSCSI, "", "", ""),
			device(checkpoint+`\62\0\0\D`, subTypeDisk, checkpoint+`\62\0`, "0", ""),
			device(guestB+`\6F\0`, subTypeSCSI, "", "", ""),
			device(guestB+`\6F\0\0\D`, subTypePhysical, guestB+`\6F\0`, "0", drive("3")),
			device(guestB+`\83\1`, subTypeIDE, "", "", ""),
			device(guestB+`\83\0`, subTypeIDE, "", "", ""),
			device(guestB+`\83\1\0\D`, subTypePhysical, guestB+`\83\1`, "0", drive("2")),
			device(guestB+`\83\0\0\D`, subTypePhysical, guestB+`\83\0`, "0", drive("1")),
		},
		"Msvm_StorageAllocationSettingData": {
			device("x", "", guestA+`\62\0\0\D`, "", `C:\VM\a.avhdx`),
			device("x", "", guestA+`\62\0\1\D`, "", `C:\VM\data.vhdx`),
			device("x", "", checkpoint+`\62\0\0\D`, "", `C:\VM\a.vhdx`),
		},
		"Msvm_DiskDrive": {
			rowOf("DeviceID", `Microsoft:353b3be8\1`, "ElementName", "Disk 1 465.76 GB"),
			rowOf("DeviceID", `Microsoft:353b3be8\2`, "ElementName", "Disk 2 1.00 GB"),
			rowOf("DeviceID", `Microsoft:353b3be8\3`, "ElementName", "Disk 3 3726.02 GB"),
		},
		"Msvm_GuestNetworkAdapterConfiguration": {
			{"InstanceID": {`Microsoft:GuestNetwork\` + guestA + `\E214`}, "IPAddresses": {"172.25.45.215", "", "fe80::1"}},
			{"InstanceID": {`Microsoft:GuestNetwork\` + guestB + `\3442`}, "IPAddresses": {""}},
		},
	}
}

func listOf(data map[string][]row) ([]Guest, error) {
	t, err := fetch(func(class, _ string, _ ...string) ([]row, error) { return data[class], nil })
	if err != nil {
		return nil, err
	}
	return t.guests(compareNames)
}

func TestDirectGuests(t *testing.T) {
	got, err := listOf(sample())
	if err != nil {
		t.Fatal(err)
	}
	text, _ := json.Marshal(got)
	const want = `[{"name":"Alpha","id":"05c390b5-a535-44fe-bed1-a8f28db924a9","state":"Running","uptimeSeconds":372,` +
		`"memoryBytes":2426404864,"processorCount":4,"generation":2,"addresses":["172.25.45.215","fe80::1"],` +
		`"disks":["C:\\VM\\a.avhdx","C:\\VM\\data.vhdx"]},` +
		`{"name":"beta","id":"7f995404-aa62-4b41-ab6a-a5dce662e576","state":"Saved","uptimeSeconds":0,` +
		`"memoryBytes":0,"processorCount":10,"generation":1,"addresses":[],` +
		`"disks":["Disk 1 465.76 GB","Disk 2 1.00 GB","Disk 3 3726.02 GB"]}]`
	if string(text) != want {
		t.Errorf("got  %s\nwant %s", text, want)
	}

	none := map[string][]row{
		"Msvm_VirtualSystemManagementService": {rowOf("Name", "PC")},
		"Msvm_ComputerSystem":                 {rowOf("Name", "PC")},
	}
	if got, err := listOf(none); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no guests: %v, %v", got, err)
	}
}

// Only a guest that is awake is asked for its addresses.
func TestAwake(t *testing.T) {
	data := &tables{summaries: sample()["Msvm_SummaryInformation"]}
	if got, want := data.awake(), "InstanceID LIKE '%"+guestA+"%'"; got != want {
		t.Errorf("awake = %q, want %q", got, want)
	}
	data.summaries = data.summaries[:1]
	if got := data.awake(); got != "" {
		t.Errorf("only a saved guest: %q", got)
	}
}

func TestStateName(t *testing.T) {
	for _, c := range []struct {
		number int64
		other  string
		health int64
		want   string
	}{
		{2, "", 5, "Running"}, {3, "", 5, "Off"}, {6, "", 5, "Saved"}, {9, "", 5, "Paused"}, {32773, "", 5, "Saving"},
		{1, "Quiescing", 5, "Pausing"}, {1, "FastSaving", 5, "FastSaving"}, {2, "", 25, "RunningCritical"},
		{1, "ComponentServicing", 5, ""}, {0, "", 5, ""}, {77, "", 5, ""},
	} {
		got, err := stateName(c.number, c.other, c.health)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("state %d %q health %d = %q, %v; want %q", c.number, c.other, c.health, got, err, c.want)
		}
	}
}

// What could come out unlike the script's answer is refused, so the script answers.
func TestDirectRefuses(t *testing.T) {
	for name, change := range map[string]func(map[string][]row){
		"no rights: no rows at all":                func(d map[string][]row) { clear(d) },
		"no guests and more systems than the host": func(d map[string][]row) { d["Msvm_SummaryInformation"] = nil },
		"a guest without processors":               func(d map[string][]row) { delete(d["Msvm_SummaryInformation"][0], "NumberOfProcessors") },
		"a guest without generation":               func(d map[string][]row) { delete(d["Msvm_SummaryInformation"][0], "VirtualSystemSubType") },
		"an unknown state":                         func(d map[string][]row) { d["Msvm_SummaryInformation"][1]["EnabledState"] = []string{"99"} },
		"a missing physical disk":                  func(d map[string][]row) { d["Msvm_DiskDrive"] = nil },
		"disks on two SCSI controllers": func(d map[string][]row) {
			d["Msvm_ResourceAllocationSettingData"] = append(d["Msvm_ResourceAllocationSettingData"],
				device(guestB+`\70\0`, subTypeSCSI, "", "", ""),
				device(guestB+`\70\0\0\D`, subTypePhysical, guestB+`\70\0`, "0", drive("2")))
		},
		"a disk on another controller": func(d map[string][]row) {
			d["Msvm_ResourceAllocationSettingData"] = append(d["Msvm_ResourceAllocationSettingData"],
				device(guestB+`\71\0\0\D`, subTypePhysical, guestB+`\71\0`, "0", drive("2")))
		},
		"addresses on two adapters": func(d map[string][]row) {
			d["Msvm_GuestNetworkAdapterConfiguration"] = append(d["Msvm_GuestNetworkAdapterConfiguration"],
				rowOf("InstanceID", `Microsoft:GuestNetwork\`+guestA+`\F000`, "IPAddresses", "10.0.0.2"))
		},
	} {
		data := sample()
		change(data)
		if got, err := listOf(data); err == nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	failed := errors.New("x")
	if _, err := fetch(func(class, _ string, _ ...string) ([]row, error) {
		if class == "Msvm_DiskDrive" {
			return nil, failed
		}
		return sample()[class], nil
	}); !errors.Is(err, failed) {
		t.Errorf("a failed question: %v", err)
	}
}

// A read that hangs is given up, no other starts beside it, and the next one
// works when it is back.
func TestBounded(t *testing.T) {
	ctx := context.Background()
	hang := make(chan struct{})
	if _, err := bounded(ctx, 10*time.Millisecond, func() ([]Guest, error) { <-hang; return nil, nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a hanging read: %v", err)
	}
	quick := func() ([]Guest, error) { return []Guest{{Name: "A"}}, nil }
	if _, err := bounded(ctx, time.Minute, quick); !errors.Is(err, errStuck) {
		t.Fatalf("beside a hanging read: %v", err)
	}
	close(hang)
	for end := time.Now().Add(5 * time.Second); directLate.Load() && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	if got, err := bounded(ctx, time.Minute, quick); err != nil || len(got) != 1 {
		t.Errorf("after it: %v, %v", got, err)
	}
}

func TestDirectPermissionErrors(t *testing.T) {
	noRows := map[string][]row{}
	if _, err := listOf(noRows); !errors.Is(err, ErrPermission) {
		t.Errorf("no rows at all: got %v, want ErrPermission", err)
	}
	hostOnly := map[string][]row{"Msvm_ComputerSystem": {rowOf("Name", "PC")}}
	if _, err := listOf(hostOnly); !errors.Is(err, ErrPermission) {
		t.Errorf("host row without management service: got %v, want ErrPermission", err)
	}
	manySystems := sample()
	manySystems["Msvm_SummaryInformation"] = nil
	if _, err := listOf(manySystems); err == nil || errors.Is(err, ErrPermission) {
		t.Errorf("zero summaries with management service and multiple systems: got %v, want non-permission error", err)
	}
	if !isAccessDenied(ole.NewError(uintptr(eAccessDenied))) {
		t.Errorf("E_ACCESSDENIED must be treated as permission refusal")
	}
	if !isAccessDenied(ole.NewError(uintptr(wbemAccessDenied))) {
		t.Errorf("WBEM_E_ACCESS_DENIED must be treated as permission refusal")
	}
	if isAccessDenied(ole.NewError(0x8004100E)) {
		t.Errorf("WBEM_E_INVALID_NAMESPACE must not be treated as permission refusal")
	}
}

func TestCompareNames(t *testing.T) {
	if compareNames("p7", "STAGING") >= 0 || compareNames("STAGING", "staging") != 0 || compareNames("STAGING2", "STAGING") <= 0 {
		t.Error("the names are out of order")
	}
}
