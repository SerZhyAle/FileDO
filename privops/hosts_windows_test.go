//go:build windows

package privops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestHostsController(t *testing.T, hostsPath string) (*HostsController, *SnapshotStore) {
	t.Helper()
	store, err := OpenSnapshotStore(filepath.Join(t.TempDir(), SnapshotsFolder), func() time.Time {
		return time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatalf("OpenSnapshotStore: %v", err)
	}
	return &HostsController{
		HostsPath: hostsPath,
		Snapshots: store,
	}, store
}

func TestHostsSetUpdateRemoveRestoreByteForByte(t *testing.T) {
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	t.Run("PreservesMixedLinesAndRestoresExactNoTrailingEOL", func(t *testing.T) {
		dir := t.TempDir()
		hostsPath := filepath.Join(dir, "hosts")
		// Intentionally mix \r\n and \n, UTF-8 comment, blank line, and omit trailing newline.
		orig := "# Windows hosts \u2014 keep\r\n\r\n127.0.0.1 localhost\n10.0.0.5 static.internal"
		if err := os.WriteFile(hostsPath, []byte(orig), 0o600); err != nil {
			t.Fatal(err)
		}
		ctrl, store := newTestHostsController(t, hostsPath)

		setRes, err := ctrl.Execute(ctx, sid, HostsRequest{
			Action:  HostsActionSet,
			BlockID: "dev",
			Entries: []HostsEntry{
				{IP: "127.0.0.1", Hostnames: []string{"api.local", "web.local"}},
				{IP: "::1", Hostnames: []string{"v6.local"}},
			},
		})
		if err != nil {
			t.Fatalf("set failed: %v", err)
		}
		if setRes.RollbackID == "" || setRes.Entries != 2 {
			t.Fatalf("unexpected set result: %+v", setRes)
		}
		afterSetBytes, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatal(err)
		}
		afterSet := string(afterSetBytes)
		if !strings.HasPrefix(afterSet, orig+"\r\n"+HostsBlockBegin("dev")+"\r\n") {
			t.Fatalf("prefix not preserved byte-for-byte:\ngot: %q\nwant prefix: %q", afterSet, orig)
		}
		if !strings.Contains(afterSet, "127.0.0.1 api.local web.local\r\n") || !strings.Contains(afterSet, "::1 v6.local\r\n") {
			t.Fatalf("entries missing in hosts: %q", afterSet)
		}

		// Update the existing block and restore back to setRes state.
		updRes, err := ctrl.Execute(ctx, sid, HostsRequest{
			Action:  HostsActionSet,
			BlockID: "dev",
			Entries: []HostsEntry{
				{IP: "192.0.2.10", Hostnames: []string{"updated.local"}},
			},
		})
		if err != nil {
			t.Fatalf("update failed: %v", err)
		}
		if _, err := ctrl.Execute(ctx, sid, HostsRequest{Action: HostsActionRestore, SnapshotID: updRes.RollbackID}); err != nil {
			t.Fatalf("restore update failed: %v", err)
		}
		afterRestoreUpd, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(afterRestoreUpd) != afterSet {
			t.Fatalf("restore after update mismatch:\ngot:  %q\nwant: %q", string(afterRestoreUpd), afterSet)
		}

		// Restore initial snapshot: must completely remove block AND added leading EOL.
		if _, err := ctrl.Execute(ctx, sid, HostsRequest{Action: HostsActionRestore, SnapshotID: setRes.RollbackID}); err != nil {
			t.Fatalf("restore initial failed: %v", err)
		}
		afterRestoreOrig, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(afterRestoreOrig) != orig {
			t.Fatalf("restore initial mismatch:\ngot:  %q\nwant: %q", string(afterRestoreOrig), orig)
		}
		snap, err := store.Load(setRes.RollbackID)
		if err != nil || !snap.Restored {
			t.Fatalf("expected initial snapshot marked restored: %+v err=%v", snap, err)
		}
	})

	t.Run("RemoveAndRestoreMidFileBlockLeavesOtherBlockUntouched", func(t *testing.T) {
		dir := t.TempDir()
		hostsPath := filepath.Join(dir, "hosts")
		ctrl, _ := newTestHostsController(t, hostsPath)
		orig := "# header\r\n127.0.0.1 localhost\r\n"
		if err := os.WriteFile(hostsPath, []byte(orig), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := ctrl.Execute(ctx, sid, HostsRequest{
			Action:  HostsActionSet,
			BlockID: "first",
			Entries: []HostsEntry{{IP: "127.0.0.2", Hostnames: []string{"first.local"}}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := ctrl.Execute(ctx, sid, HostsRequest{
			Action:  HostsActionSet,
			BlockID: "second",
			Entries: []HostsEntry{{IP: "127.0.0.3", Hostnames: []string{"second.local"}}},
		}); err != nil {
			t.Fatal(err)
		}
		beforeRemove, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatal(err)
		}

		rmRes, err := ctrl.Execute(ctx, sid, HostsRequest{Action: HostsActionRemove, BlockID: "first"})
		if err != nil {
			t.Fatalf("remove first failed: %v", err)
		}
		afterRemove, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(afterRemove), "first.local") || !strings.Contains(string(afterRemove), "second.local") {
			t.Fatalf("unexpected content after removing first block: %q", string(afterRemove))
		}

		if _, err := ctrl.Execute(ctx, sid, HostsRequest{Action: HostsActionRestore, SnapshotID: rmRes.RollbackID}); err != nil {
			t.Fatalf("restore removed first failed: %v", err)
		}
		afterRestore, err := os.ReadFile(hostsPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(afterRestore) != string(beforeRemove) {
			t.Fatalf("mid-file restore mismatch:\ngot:  %q\nwant: %q", string(afterRestore), string(beforeRemove))
		}
	})

	t.Run("SetOnAbsentFileAndRestoreRemovesIt", func(t *testing.T) {
		dir := t.TempDir()
		hostsPath := filepath.Join(dir, "hosts")
		ctrl, _ := newTestHostsController(t, hostsPath)

		setRes, err := ctrl.Execute(ctx, sid, HostsRequest{
			Action:  HostsActionSet,
			BlockID: "temp",
			Entries: []HostsEntry{{IP: "127.0.0.9", Hostnames: []string{"temp.local"}}},
		})
		if err != nil {
			t.Fatalf("set absent failed: %v", err)
		}
		if _, err := ctrl.Execute(ctx, sid, HostsRequest{Action: HostsActionRestore, SnapshotID: setRes.RollbackID}); err != nil {
			t.Fatalf("restore absent failed: %v", err)
		}
		if _, err := os.Stat(hostsPath); !os.IsNotExist(err) {
			t.Fatalf("expected hosts file removed on restore, stat err=%v", err)
		}
	})
}

func TestHostsValidationAndMalformedBlocks(t *testing.T) {
	dir := t.TempDir()
	hostsPath := filepath.Join(dir, "hosts")
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctrl, _ := newTestHostsController(t, hostsPath)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	badReqs := []HostsRequest{
		{Action: "unknown"},
		{Action: "set", BlockID: "", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"a.local"}}}},
		{Action: "set", BlockID: "../x", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"a.local"}}}},
		{Action: "set", BlockID: "a b", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"a.local"}}}},
		{Action: "set", BlockID: "dev", Entries: nil},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "not-an-ip", Hostnames: []string{"a.local"}}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "999.1.1.1", Hostnames: []string{"a.local"}}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "fe80::1%eth0", Hostnames: []string{"a.local"}}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: " 127.0.0.1", Hostnames: []string{"a.local"}}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: nil}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"bad host"}}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"evil\n127.0.0.1 x"}}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"#comment"}}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"-lead.local"}}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"trail-.local"}}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"a..b"}}}},
		{Action: "set", BlockID: "dev", Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"münchen.local"}}}},
		{Action: "restore", SnapshotID: "../evil"},
	}
	for i, req := range badReqs {
		_, err := ctrl.Execute(ctx, sid, req)
		re, ok := AsRefusal(err)
		if !ok || re.Code != RefusalBadRequest || re.Category != CategoryHosts {
			t.Errorf("case %d (%+v): got err=%v, want RefusalBadRequest hosts refusal", i, req, err)
		}
	}

	// Unclosed BEGIN marker must fail closed without overwriting user lines.
	broken := "127.0.0.1 localhost\r\n" + HostsBlockBegin("dev") + "\r\n127.0.0.5 broken.local\r\n"
	if err := os.WriteFile(hostsPath, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Execute(ctx, sid, HostsRequest{
		Action:  HostsActionSet,
		BlockID: "dev",
		Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"ok.local"}}},
	}); err == nil {
		t.Fatalf("expected error on unclosed BEGIN marker")
	}
	got, _ := os.ReadFile(hostsPath)
	if string(got) != broken {
		t.Fatalf("hosts file mutated despite unclosed marker: %q", string(got))
	}
}

func TestHostsRejectsReparsePoints(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	realHosts := filepath.Join(realDir, "hosts")
	if err := os.WriteFile(realHosts, []byte("127.0.0.1 localhost\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	junctionDir := filepath.Join(base, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junctionDir, realDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(junctionDir) })

	juncHosts := filepath.Join(junctionDir, "hosts")
	ctrl, _ := newTestHostsController(t, juncHosts)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	// Create a valid snapshot from realHosts first so restore hits the reparse guard too.
	realCtrl := &HostsController{HostsPath: realHosts, Snapshots: ctrl.Snapshots}
	res, err := realCtrl.Execute(ctx, sid, HostsRequest{
		Action:  HostsActionSet,
		BlockID: "dev",
		Entries: []HostsEntry{{IP: "127.0.0.1", Hostnames: []string{"dev.local"}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, req := range []HostsRequest{
		{Action: HostsActionSet, BlockID: "dev", Entries: []HostsEntry{{IP: "127.0.0.2", Hostnames: []string{"evil.local"}}}},
		{Action: HostsActionRemove, BlockID: "dev"},
		{Action: HostsActionRestore, SnapshotID: res.RollbackID},
	} {
		_, err := ctrl.Execute(ctx, sid, req)
		re, ok := AsRefusal(err)
		if !ok || re.Code != RefusalNotAllowed || re.Category != CategoryHosts {
			t.Errorf("junction %s: got err=%v, want RefusalNotAllowed hosts refusal", req.Action, err)
		}
	}

	t.Run("FileSymlink", func(t *testing.T) {
		linkHosts := filepath.Join(base, "hosts-link")
		if err := os.Symlink(realHosts, linkHosts); err != nil {
			t.Skipf("os.Symlink unavailable without privilege: %v", err)
		}
		linkCtrl := &HostsController{HostsPath: linkHosts, Snapshots: ctrl.Snapshots}
		_, err := linkCtrl.Execute(ctx, sid, HostsRequest{
			Action:  HostsActionSet,
			BlockID: "dev",
			Entries: []HostsEntry{{IP: "127.0.0.2", Hostnames: []string{"evil.local"}}},
		})
		re, ok := AsRefusal(err)
		if !ok || re.Code != RefusalNotAllowed {
			t.Fatalf("symlink set: got err=%v, want RefusalNotAllowed", err)
		}
	})
}
