//go:build windows

package privops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func scratchEnvController(t *testing.T) (*EnvController, string, *SnapshotStore, *int) {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatal(err)
	}
	subKey := fmt.Sprintf(`Software\FileDO_Test_PrivOps_Env_%d_%s`, os.Getpid(), hex.EncodeToString(buf[:]))
	k, _, err := registry.CreateKey(registry.CURRENT_USER, subKey, registry.QUERY_VALUE|registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		t.Fatalf("CreateKey(%s): %v", subKey, err)
	}
	_ = k.Close()
	t.Cleanup(func() {
		deleteTree(registry.CURRENT_USER, subKey)
	})

	store, err := OpenSnapshotStore(filepath.Join(t.TempDir(), SnapshotsFolder), func() time.Time {
		return time.Date(2026, 12, 29, 13, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatalf("OpenSnapshotStore: %v", err)
	}
	broadcasts := 0
	ctrl := &EnvController{
		Hive:      registry.CURRENT_USER,
		SubKey:    subKey,
		Snapshots: store,
		Broadcast: func() { broadcasts++ },
	}
	return ctrl, subKey, store, &broadcasts
}

func readScratchEnvValue(t *testing.T, subKey, name string) (val string, valType uint32, exists bool) {
	t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, subKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		t.Fatalf("OpenKey(%s): %v", subKey, err)
	}
	defer k.Close()
	v, vt, err := k.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return "", 0, false
	}
	if err != nil {
		t.Fatalf("GetStringValue(%s): %v", name, err)
	}
	return v, vt, true
}

func TestEnvSetNewAndRestoreDeletes(t *testing.T) {
	ctrl, subKey, store, broadcasts := scratchEnvController(t)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	res, err := ctrl.Execute(ctx, sid, EnvRequest{
		Action: EnvActionSet,
		Name:   "FILEDO_NEW_VAR",
		Value:  `C:\Tools\New`,
	})
	if err != nil {
		t.Fatalf("set new var: %v", err)
	}
	if res.Existed || res.RollbackID == "" || *broadcasts != 1 {
		t.Fatalf("unexpected set result: res=%+v broadcasts=%d", res, *broadcasts)
	}
	got, vt, ok := readScratchEnvValue(t, subKey, "FILEDO_NEW_VAR")
	if !ok || vt != registry.SZ || got != `C:\Tools\New` {
		t.Fatalf("after set: got=(%q,%d,%v)", got, vt, ok)
	}

	restored, err := ctrl.Execute(ctx, sid, EnvRequest{
		Action:     EnvActionRestore,
		SnapshotID: res.RollbackID,
	})
	if err != nil {
		t.Fatalf("restore new var: %v", err)
	}
	if restored.Name != "FILEDO_NEW_VAR" || restored.Existed || *broadcasts != 2 {
		t.Fatalf("unexpected restore result: %+v broadcasts=%d", restored, *broadcasts)
	}
	if _, _, ok := readScratchEnvValue(t, subKey, "FILEDO_NEW_VAR"); ok {
		t.Fatalf("expected FILEDO_NEW_VAR deleted on restore")
	}
	snap, err := store.Load(res.RollbackID)
	if err != nil || !snap.Restored || snap.RestoredAt == nil {
		t.Fatalf("expected snapshot marked restored, got (%+v, %v)", snap, err)
	}
}

func TestEnvModifyExpandSzAndRestoreExactType(t *testing.T) {
	ctrl, subKey, _, broadcasts := scratchEnvController(t)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	k := mustCreateKey(t, registry.CURRENT_USER, subKey)
	orig := `%ProgramFiles%\MyTool\bin`
	if err := k.SetExpandStringValue("MY_TOOL_PATH", orig); err != nil {
		t.Fatal(err)
	}

	res, err := ctrl.Execute(ctx, sid, EnvRequest{
		Action: EnvActionSet,
		Name:   "MY_TOOL_PATH",
		Value:  `D:\Override`,
		Expand: false,
	})
	if err != nil {
		t.Fatalf("overwrite expand var: %v", err)
	}
	if !res.Existed || res.RollbackID == "" || *broadcasts != 1 {
		t.Fatalf("unexpected overwrite result: %+v broadcasts=%d", res, *broadcasts)
	}
	got, vt, ok := readScratchEnvValue(t, subKey, "MY_TOOL_PATH")
	if !ok || vt != registry.SZ || got != `D:\Override` {
		t.Fatalf("after overwrite: got=(%q,%d,%v)", got, vt, ok)
	}

	restored, err := ctrl.Execute(ctx, sid, EnvRequest{
		Action:     EnvActionRestore,
		SnapshotID: res.RollbackID,
	})
	if err != nil {
		t.Fatalf("restore expand var: %v", err)
	}
	if !restored.Existed || *broadcasts != 2 {
		t.Fatalf("unexpected restore result: %+v broadcasts=%d", restored, *broadcasts)
	}
	got, vt, ok = readScratchEnvValue(t, subKey, "MY_TOOL_PATH")
	if !ok || vt != registry.EXPAND_SZ || got != orig {
		t.Fatalf("after restore: got=(%q,%d,%v), want (%q,REG_EXPAND_SZ,true)", got, vt, ok, orig)
	}
}

func TestEnvRemoveAndRestore(t *testing.T) {
	ctrl, subKey, _, broadcasts := scratchEnvController(t)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	// Removing a non-existent variable is a no-op with no broadcast.
	resMissing, err := ctrl.Execute(ctx, sid, EnvRequest{Action: EnvActionRemove, Name: "NO_SUCH_VAR"})
	if err != nil {
		t.Fatalf("remove missing: %v", err)
	}
	if resMissing.Existed || resMissing.RollbackID != "" || *broadcasts != 0 {
		t.Fatalf("unexpected remove missing: %+v broadcasts=%d", resMissing, *broadcasts)
	}

	k := mustCreateKey(t, registry.CURRENT_USER, subKey)
	if err := k.SetExpandStringValue("REMOVE_ME", `%SystemDrive%\Cache`); err != nil {
		t.Fatal(err)
	}

	res, err := ctrl.Execute(ctx, sid, EnvRequest{Action: EnvActionRemove, Name: "REMOVE_ME"})
	if err != nil {
		t.Fatalf("remove existing: %v", err)
	}
	if !res.Existed || res.RollbackID == "" || *broadcasts != 1 {
		t.Fatalf("unexpected remove existing: %+v broadcasts=%d", res, *broadcasts)
	}
	if _, _, ok := readScratchEnvValue(t, subKey, "REMOVE_ME"); ok {
		t.Fatalf("expected REMOVE_ME deleted")
	}

	if _, err := ctrl.Execute(ctx, sid, EnvRequest{Action: EnvActionRestore, SnapshotID: res.RollbackID}); err != nil {
		t.Fatalf("restore removed: %v", err)
	}
	got, vt, ok := readScratchEnvValue(t, subKey, "REMOVE_ME")
	if !ok || vt != registry.EXPAND_SZ || got != `%SystemDrive%\Cache` {
		t.Fatalf("after restore removed: got=(%q,%d,%v)", got, vt, ok)
	}
}

func TestEnvProtectedVariablesRefused(t *testing.T) {
	ctrl, _, store, broadcasts := scratchEnvController(t)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	protected := []string{
		"SystemRoot", "systemroot",
		"ComSpec",
		"WINDIR", "windir",
		"OS",
		"NUMBER_OF_PROCESSORS",
		"PROCESSOR_ARCHITECTURE",
		"PATHEXT",
		"SystemDrive",
		"ProgramFiles",
		"ProgramData",
	}
	for _, name := range protected {
		for _, req := range []EnvRequest{
			{Action: EnvActionSet, Name: name, Value: "evil"},
			{Action: EnvActionRemove, Name: name},
		} {
			_, err := ctrl.Execute(ctx, sid, req)
			if re, ok := AsRefusal(err); !ok || re.Code != RefusalNotAllowed || re.Category != CategoryEnv {
				t.Errorf("req %+v expected RefusalNotAllowed, got %v", req, err)
			}
		}
	}

	priorJSON, _ := json.Marshal(EnvPriorState{Name: "SystemRoot", Existed: true, ValueType: registry.EXPAND_SZ, Value: `C:\Windows`})
	snap, err := store.Save(Snapshot{Category: CategoryEnv, Action: EnvActionSet, Target: "SystemRoot", State: priorJSON})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Execute(ctx, sid, EnvRequest{Action: EnvActionRestore, SnapshotID: snap.ID}); err == nil {
		t.Fatalf("restore SystemRoot succeeded, want RefusalNotAllowed")
	} else if re, ok := AsRefusal(err); !ok || re.Code != RefusalNotAllowed {
		t.Fatalf("restore SystemRoot got %v, want RefusalNotAllowed", err)
	}
	if *broadcasts != 0 {
		t.Fatalf("expected zero broadcasts on protected refusals, got %d", *broadcasts)
	}
}

func TestEnvValidationAndAuditSecretMasking(t *testing.T) {
	ctrl, _, store, _ := scratchEnvController(t)
	ctx := context.Background()
	sid := "S-1-5-21-1-2-3-1001"

	for _, bad := range []string{"", "   ", " FOO", "FOO ", "A=B", "A\x00B", "A\nB", strings.Repeat("X", MaxTargetChars+1)} {
		if err := ValidateEnvName(bad); err == nil {
			t.Errorf("ValidateEnvName(%q) succeeded, want error", bad)
		}
	}
	for _, badVal := range []string{"a\x00b", strings.Repeat("x", MaxEnvValueChars+1)} {
		if err := ValidateEnvValue(badVal); err == nil {
			t.Errorf("ValidateEnvValue succeeded, want error")
		}
	}
	for _, req := range []EnvRequest{
		{Action: "append", Name: "FOO", Value: "bar"},
		{Action: EnvActionRestore, SnapshotID: "../evil"},
		{Action: EnvActionRestore, SnapshotID: "missing-snap"},
	} {
		_, err := ctrl.Execute(ctx, sid, req)
		if re, ok := AsRefusal(err); !ok || re.Code != RefusalBadRequest {
			t.Errorf("req %+v expected RefusalBadRequest, got %v", req, err)
		}
	}

	// Wrong-category snapshot refused.
	svcState, _ := json.Marshal(ServiceStartupState{ServiceName: "Spooler", PreviousStartType: 2, PreviousMode: "automatic"})
	svcSnap, err := store.Save(Snapshot{Category: CategoryServices, Action: ServiceActionSetStartup, Target: "Spooler", State: svcState})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Execute(ctx, sid, EnvRequest{Action: EnvActionRestore, SnapshotID: svcSnap.ID}); err == nil {
		t.Errorf("restore with services snapshot succeeded, want error")
	}

	// Mismatched name on restore refused.
	envState, _ := json.Marshal(EnvPriorState{Name: "REAL_VAR", Existed: false})
	envSnap, err := store.Save(Snapshot{Category: CategoryEnv, Action: EnvActionSet, Target: "REAL_VAR", State: envState})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Execute(ctx, sid, EnvRequest{Action: EnvActionRestore, Name: "OTHER_VAR", SnapshotID: envSnap.ID}); err == nil {
		t.Errorf("restore with mismatched name succeeded, want error")
	}

	// Nil SnapshotStore refused.
	noSnap := &EnvController{Hive: ctrl.Hive, SubKey: ctrl.SubKey, Broadcast: func() {}}
	if _, err := noSnap.Execute(ctx, sid, EnvRequest{Action: EnvActionSet, Name: "FOO", Value: "bar"}); err == nil {
		t.Errorf("set with nil Snapshots succeeded, want error")
	}

	// Secret-value masking in audit summaries and written priv-audit JSONL.
	auditDir := filepath.Join(t.TempDir(), AuditFolder)
	now := time.Date(2026, 12, 29, 13, 5, 0, 0, time.UTC)
	auditLog, err := OpenAuditLog(auditDir, func() time.Time { return now })
	if err != nil {
		t.Fatalf("OpenAuditLog: %v", err)
	}

	secrets := map[string]string{
		"DB_PASSWORD":     "MyDbPassword99!",
		"APP_SECRET":      "UltraSecretValue42",
		"AUTH_TOKEN":      "plain-token-abc-xyz",
		"API_KEY":         "my-raw-api-key-777",
		"SIGNING_KEY":     "signing-material-888",
		"USER_CREDENTIAL": "user-cred-value-111",
		"MY_VAR_GH":       "ghp_1234567890abcdef1234567890",
		"MY_VAR_URL":      "https://alice:hunter2pw@example.com/api",
	}
	for name, val := range secrets {
		req := EnvRequest{Action: EnvActionSet, Name: name, Value: val}
		summary := FormatEnvAuditSummary(req)
		if err := auditLog.WritePre(AuditEntry{
			Category:  CategoryEnv,
			Action:    EnvActionSet,
			CallerSID: sid,
			Target:    name,
			Summary:   summary,
		}); err != nil {
			t.Fatalf("WritePre(%s): %v", name, err)
		}
		if err := auditLog.WritePost(AuditEntry{
			Category:  CategoryEnv,
			Action:    EnvActionSet,
			CallerSID: sid,
			Target:    name,
			Summary:   summary,
			Outcome:   OutcomeSucceeded,
		}); err != nil {
			t.Fatalf("WritePost(%s): %v", name, err)
		}
	}

	benign := FormatEnvAuditSummary(EnvRequest{Action: EnvActionSet, Name: "JAVA_HOME", Value: `C:\JDK\21`, Expand: false})
	if !strings.Contains(benign, `C:\JDK\21`) || !strings.Contains(benign, "REG_SZ") {
		t.Errorf("benign summary unexpectedly masked: %q", benign)
	}
	if err := auditLog.WritePre(AuditEntry{
		Category:  CategoryEnv,
		Action:    EnvActionSet,
		CallerSID: sid,
		Target:    "JAVA_HOME",
		Summary:   benign,
	}); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(auditDir, "20261229.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for name, leak := range secrets {
		check := leak
		if name == "MY_VAR_URL" {
			check = "hunter2pw"
		}
		if strings.Contains(text, check) {
			t.Errorf("audit log leaked secret for %s (%q): %s", name, check, text)
		}
	}
	if !strings.Contains(text, `C:\\JDK\\21`) {
		t.Errorf("expected benign JAVA_HOME value preserved in audit log: %s", text)
	}
}
