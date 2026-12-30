//go:build windows

package shellops

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

type fakeNetDrives struct {
	connected  []NetResource
	remembered []NetResource
	letters    uint32
	calls      []string
	password   *string
}

func (f *fakeNetDrives) Enumerate(scope uint32) ([]NetResource, error) {
	if scope == resourceRemembered {
		return f.remembered, nil
	}
	return f.connected, nil
}

func (f *fakeNetDrives) AddConnection(local, remote, username string, password *string, flags uint32) error {
	f.password = password
	f.calls = append(f.calls, fmt.Sprintf("add %s %s %s %d", local, remote, username, flags))
	return nil
}

func (f *fakeNetDrives) CancelConnection(name string, flags uint32, force bool) error {
	f.calls = append(f.calls, fmt.Sprintf("cancel %s %d %t", name, flags, force))
	return nil
}

func (f *fakeNetDrives) GetConnection(local string) (string, error) {
	for _, r := range f.connected {
		if strings.EqualFold(r.LocalName, local) {
			return r.RemoteName, nil
		}
	}
	return "", errnoNotConnected
}

func (f *fakeNetDrives) LogicalDrives() (uint32, error) { return f.letters, nil }

func useFakeNetDrives(t *testing.T) *fakeNetDrives {
	t.Helper()
	f := &fakeNetDrives{
		connected: []NetResource{
			{LocalName: "y:", RemoteName: `\\srv\media`, Provider: "p"},
			{RemoteName: `\\srv\ipc`},
		},
		remembered: []NetResource{
			{LocalName: "Y:", RemoteName: `\\SRV\media`},
			{LocalName: "X:", RemoteName: `\\srv\old`},
		},
		letters: 1<<('C'-'A') | 1<<('Y'-'A') | 1<<('Z'-'A'),
	}
	prev := netDrives
	netDrives = f
	t.Cleanup(func() { netDrives = prev })
	t.Setenv("SystemDrive", "C:")
	return f
}

func TestListMappedDrives(t *testing.T) {
	useFakeNetDrives(t)
	got, err := ListMappedDrives()
	if err != nil {
		t.Fatal(err)
	}
	want := []MappedDrive{
		{Remote: `\\srv\ipc`, Scope: MappedScopeConnected},
		{Drive: "X:", Remote: `\\srv\old`, Scope: MappedScopeRemembered, Persistent: true},
		{Drive: "Y:", Remote: `\\srv\media`, Provider: "p", Scope: MappedScopeConnected, Persistent: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestConnectMappedDriveWithPasswordEnv(t *testing.T) {
	f := useFakeNetDrives(t)
	t.Setenv("FILEDO_TEST_SHARE_PW", "s3cret-value")
	res, err := ConnectMappedDrive(ConnectDriveRequest{
		Remote: `\\srv\share\`, Drive: "*", Username: `dom\bob`, PasswordEnv: "FILEDO_TEST_SHARE_PW", Persistent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Z: and Y: are in use, X: is remembered.
	if !res.Connected || res.Drive != "W:" {
		t.Fatalf("result %+v", res)
	}
	if f.password == nil || *f.password != "s3cret-value" {
		t.Fatal("password did not reach the backend")
	}
	if want := []string{`add W: \\srv\share dom\bob 1`}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %q", f.calls)
	}
	if strings.Contains(fmt.Sprintf("%+v", res), "s3cret-value") {
		t.Fatal("result holds the password")
	}
}

func TestConnectMappedDrivePrompt(t *testing.T) {
	f := useFakeNetDrives(t)
	req := ConnectDriveRequest{Remote: `\\srv\share`, Drive: "m:", Prompt: func(string, string) (string, error) {
		return "typed", nil
	}}
	if _, err := ConnectMappedDrive(req); err != nil {
		t.Fatal(err)
	}
	if f.password == nil || *f.password != "typed" || f.calls[0] != `add M: \\srv\share  4` {
		t.Fatalf("calls %q", f.calls)
	}
	req.Drive = "N:"
	req.Prompt = func(string, string) (string, error) { return "", errors.New("typed-oops") }
	_, err := ConnectMappedDrive(req)
	if !errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "typed-oops") || len(f.calls) != 1 {
		t.Fatalf("err %v calls %q", err, f.calls)
	}
}

func TestConnectMappedDriveRefusals(t *testing.T) {
	f := useFakeNetDrives(t)
	const secret = "Hunter2pass"
	share := `\\srv\share`
	cases := map[string]struct {
		req  ConnectDriveRequest
		want error
	}{
		"missing env":     {ConnectDriveRequest{Remote: share, PasswordEnv: "FILEDO_TEST_UNSET_PW"}, ErrNotFound},
		"value as env":    {ConnectDriveRequest{Remote: share, PasswordEnv: secret + "!"}, ErrRefused},
		"inline":          {ConnectDriveRequest{Remote: share, Password: secret}, ErrRefused},
		"inline in user":  {ConnectDriveRequest{Remote: share, Username: "bob:" + secret}, ErrRefused},
		"inline in share": {ConnectDriveRequest{Remote: `\\bob:` + secret + `@srv\share`}, ErrInvalidTarget},
		"no share":        {ConnectDriveRequest{Remote: `\\srv`}, ErrInvalidTarget},
		"local path":      {ConnectDriveRequest{Remote: `C:\data`}, ErrInvalidTarget},
		"device path":     {ConnectDriveRequest{Remote: `\\?\Volume{x}\a`}, ErrRefused},
		"bad drive":       {ConnectDriveRequest{Remote: share, Drive: "ZZ:"}, ErrInvalidTarget},
		"used drive":      {ConnectDriveRequest{Remote: share, Drive: "Z:"}, ErrRefused},
		"remembered":      {ConnectDriveRequest{Remote: share, Drive: "X:"}, ErrRefused},
	}
	for name, c := range cases {
		_, err := ConnectMappedDrive(c.req)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: error repeats the secret: %v", name, err)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestMappedDriveDryRunAndMaskedSummary(t *testing.T) {
	f := useFakeNetDrives(t)
	res, err := ConnectMappedDrive(ConnectDriveRequest{
		Remote: `\\srv\share`, Username: "ghp_abcdefgh12345678", DryRun: true,
		Prompt: func(string, string) (string, error) {
			t.Error("prompt called on a dry run")
			return "", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Connected || !strings.Contains(res.Summary, "***") || strings.Contains(res.Summary, "ghp_") {
		t.Fatalf("result %+v", res)
	}
	off, err := DisconnectMappedDrive(DisconnectDriveRequest{Target: "y:", DryRun: true})
	if err != nil || off.Disconnected || off.Target != "Y:" {
		t.Fatalf("result %+v err %v", off, err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestDisconnectMappedDrive(t *testing.T) {
	f := useFakeNetDrives(t)
	for _, req := range []DisconnectDriveRequest{
		{Target: "Y:", UpdateProfile: true, Force: true},
		{Target: "X:"},
		{Target: `\\srv\MEDIA`},
		{Target: `\\srv\ipc`},
	} {
		if _, err := DisconnectMappedDrive(req); err != nil {
			t.Fatalf("%s: %v", req.Target, err)
		}
	}
	want := []string{"cancel Y: 1 true", "cancel X: 0 false", "cancel Y: 0 false", `cancel \\srv\ipc 0 false`}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestDisconnectMappedDriveRefusals(t *testing.T) {
	f := useFakeNetDrives(t)
	for target, want := range map[string]error{
		"C:":            ErrRefused,
		"D:":            ErrRefused,
		"":              ErrInvalidTarget,
		"Y":             ErrInvalidTarget,
		`Y:\dir`:        ErrInvalidTarget,
		`\\srv`:         ErrInvalidTarget,
		`\\srv\nothing`: ErrNotFound,
	} {
		if _, err := DisconnectMappedDrive(DisconnectDriveRequest{Target: target}); !errors.Is(err, want) {
			t.Errorf("%q: got %v, want %v", target, err, want)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls %q", f.calls)
	}
}
