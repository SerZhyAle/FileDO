//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type aclJSONData struct {
	ACL []struct {
		Path      string `json:"path"`
		SDDL      string `json:"sddl"`
		Protected bool   `json:"protected"`
		Owner     *struct {
			SID  string `json:"sid"`
			Name string `json:"name"`
		} `json:"owner"`
		Entries []struct {
			SID  string `json:"sid"`
			Type string `json:"type"`
		} `json:"entries"`
	} `json:"acl"`
}

func decodeACLData(t *testing.T, data map[string]interface{}, raw string) aclJSONData {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal acl data: %v (%s)", err, raw)
	}
	var out aclJSONData
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal acl data: %v (%s)", err, raw)
	}
	return out
}

func TestInfoACLRegistryAndSDDL(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(file, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	// File info --acl includes SDDL.
	ans, raw, code := runJSONDispatch(t, "info", file, "--acl", "--json")
	if code != 0 {
		t.Fatalf("file info --acl exit %d: %s", code, raw)
	}
	fileData := decodeACLData(t, ans.Data, raw)
	if len(fileData.ACL) != 1 || !strings.Contains(fileData.ACL[0].SDDL, "D:") {
		t.Fatalf("expected SDDL on file acl, got %+v", fileData.ACL)
	}

	// Registry key info --acl succeeds and includes owner, entries, and SDDL.
	regAns, regRaw, regCode := runJSONDispatch(t, "info", `HKCU\Environment`, "--acl", "--json")
	if regCode != 0 {
		t.Fatalf("registry info --acl exit %d: %s", regCode, regRaw)
	}
	regData := decodeACLData(t, regAns.Data, regRaw)
	if len(regData.ACL) != 1 || regData.ACL[0].Path != `HKCU\Environment` ||
		regData.ACL[0].Owner == nil || len(regData.ACL[0].Entries) == 0 ||
		!strings.Contains(regData.ACL[0].SDDL, "D:") {
		t.Fatalf("unexpected registry acl payload: %+v", regData.ACL)
	}

	// Missing registry key exits 11.
	_, missRaw, missCode := runJSONDispatch(t, "info", `HKCU\Software\FileDO_DoesNotExist_Test_1841`, "--acl", "--json")
	if missCode != 11 {
		t.Fatalf("missing registry key exit %d, want 11: %s", missCode, missRaw)
	}

	// Mixed file + --also registry key returns both in order.
	mixAns, mixRaw, mixCode := runJSONDispatch(t, "info", file, "--acl", "--also", `HKCU\Environment`, "--json")
	if mixCode != 0 {
		t.Fatalf("mixed info --acl exit %d: %s", mixCode, mixRaw)
	}
	mixData := decodeACLData(t, mixAns.Data, mixRaw)
	if len(mixData.ACL) != 2 || mixData.ACL[1].Path != `HKCU\Environment` ||
		!strings.Contains(mixData.ACL[0].SDDL, "D:") || !strings.Contains(mixData.ACL[1].SDDL, "D:") {
		t.Fatalf("unexpected mixed acl payload: %+v", mixData.ACL)
	}
}
