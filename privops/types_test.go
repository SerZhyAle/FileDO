package privops

import (
	"errors"
	"strings"
	"testing"
)

func TestCategoriesAndRegistryValues(t *testing.T) {
	cats := AllCategories()
	if len(cats) != 6 {
		t.Fatalf("expected 6 categories, got %d", len(cats))
	}
	want := map[Category]string{
		CategoryServices:    "CategoryServices",
		CategoryEnv:         "CategoryEnv",
		CategoryFirewall:    "CategoryFirewall",
		CategoryHosts:       "CategoryHosts",
		CategoryInstaller:   "CategoryInstaller",
		CategoryElevatedRun: "CategoryElevatedRun",
	}
	for _, c := range cats {
		if !IsCategory(string(c)) {
			t.Errorf("IsCategory(%q) = false, want true", c)
		}
		parsed, ok := ParseCategory("  " + strings.ToUpper(string(c)) + " ")
		if !ok || parsed != c {
			t.Errorf("ParseCategory(%q) = (%q, %v), want (%q, true)", c, parsed, ok, c)
		}
		val, ok := CategoryRegistryValue(c)
		if !ok || val != want[c] {
			t.Errorf("CategoryRegistryValue(%q) = (%q, %v), want (%q, true)", c, val, ok, want[c])
		}
	}
	if _, ok := ParseCategory("registry"); ok {
		t.Errorf("ParseCategory(registry) succeeded, want false")
	}
	if _, ok := CategoryRegistryValue("unknown"); ok {
		t.Errorf("CategoryRegistryValue(unknown) succeeded, want false")
	}
}

func TestSwitchOffRefusals(t *testing.T) {
	sid := "S-1-5-21-100-200-300-1001"
	re := NewSwitchOffRefusal(CategoryServices, sid, false)
	if re.Code != RefusalSwitchedOff {
		t.Fatalf("code = %q, want %q", re.Code, RefusalSwitchedOff)
	}
	msg := re.Error()
	for _, needle := range []string{
		"services",
		`HKLM\Software\FileDO\PrivilegedOps\Users\` + sid,
		"CategoryServices",
		"scripts/priv-ops.ps1",
		"EnableCategory -Category services -Account " + sid,
	} {
		if !strings.Contains(msg, needle) {
			t.Errorf("refusal %q missing %q", msg, needle)
		}
	}

	master := NewSwitchOffRefusal(CategoryElevatedRun, sid, true)
	if master.SwitchName != "NoAdminQueries" || !strings.Contains(master.Error(), "NoAdminQueries") {
		t.Errorf("master refusal = %+v, want NoAdminQueries", master)
	}
	if strings.Contains(master.Error(), "FileDO Service") {
		t.Errorf("master refusal %q must not embed case-sensitive \"FileDO Service\" (trips check-no-filedoserv on filedo.exe)", master.Error())
	}
	if !strings.Contains(master.Error(), "the FileDO service") {
		t.Errorf("master refusal %q missing \"the FileDO service\"", master.Error())
	}

	wrapped := errors.Join(errors.New("outer"), re)
	got, ok := AsRefusal(wrapped)
	if !ok || got.Code != RefusalSwitchedOff || got.Category != CategoryServices {
		t.Errorf("AsRefusal = (%+v, %v), want switched-off services", got, ok)
	}
}

func TestValidators(t *testing.T) {
	t.Run("SID", func(t *testing.T) {
		valid := []string{"S-1-5-18", "S-1-5-21-123456-789012-345678-1001"}
		for _, s := range valid {
			if err := ValidateSID(s); err != nil {
				t.Errorf("ValidateSID(%q) unexpected error: %v", s, err)
			}
		}
		invalid := []string{"", "S-1-5", "S-2-5-18", `S-1-5-21\..\18`, "S-1-5-21-", "S-1-5--18", "S-1-5-abc", "S-1-5-" + strings.Repeat("9", 200)}
		for _, s := range invalid {
			if err := ValidateSID(s); err == nil {
				t.Errorf("ValidateSID(%q) succeeded, want error", s)
			}
		}
	})

	t.Run("SHA256", func(t *testing.T) {
		upper := strings.Repeat("A", 32) + strings.Repeat("0", 32)
		got, err := ValidateSHA256Hex("  " + upper + "  ")
		if err != nil || got != strings.ToLower(upper) {
			t.Errorf("ValidateSHA256Hex = (%q, %v), want lowercase hex", got, err)
		}
		for _, bad := range []string{"", "abcd", strings.Repeat("g", 64), strings.Repeat("a", 63)} {
			if _, err := ValidateSHA256Hex(bad); err == nil {
				t.Errorf("ValidateSHA256Hex(%q) succeeded, want error", bad)
			}
		}
	})

	t.Run("AllowName", func(t *testing.T) {
		for _, ok := range []string{"a", "tool-1.0_beta", "my.tool"} {
			if err := ValidateAllowName(ok); err != nil {
				t.Errorf("ValidateAllowName(%q) unexpected error: %v", ok, err)
			}
		}
		for _, bad := range []string{"", "Upper", "-dash", "a/b", `a\b`, strings.Repeat("a", 65)} {
			if err := ValidateAllowName(bad); err == nil {
				t.Errorf("ValidateAllowName(%q) succeeded, want error", bad)
			}
		}
	})

	t.Run("AbsoluteLocalPath", func(t *testing.T) {
		for _, ok := range []string{`C:\Windows\System32\notepad.exe`, `D:/Tools/app.exe`} {
			if err := ValidateAbsoluteLocalPath("program", ok); err != nil {
				t.Errorf("ValidateAbsoluteLocalPath(%q) unexpected error: %v", ok, err)
			}
		}
		for _, bad := range []string{"", `relative\app.exe`, `\\server\share\app.exe`, `\\?\C:\app.exe`, `\\.\pipe\x`, `C:\a\..\b.exe`, "C:\\a\nb.exe", "C:\\a\x00b.exe", "C:"} {
			if err := ValidateAbsoluteLocalPath("program", bad); err == nil {
				t.Errorf("ValidateAbsoluteLocalPath(%q) succeeded, want error", bad)
			}
		}
	})

	t.Run("SnapshotID", func(t *testing.T) {
		for _, ok := range []string{"20261229T120000Z-0123456789abcdef", "snap_1"} {
			if err := ValidateSnapshotID(ok); err != nil {
				t.Errorf("ValidateSnapshotID(%q) unexpected error: %v", ok, err)
			}
		}
		for _, bad := range []string{"", "../evil", "a/b", `a\b`, "-lead", "a.b", strings.Repeat("x", 129)} {
			if err := ValidateSnapshotID(bad); err == nil {
				t.Errorf("ValidateSnapshotID(%q) succeeded, want error", bad)
			}
		}
	})

	t.Run("ArgsAndTimeout", func(t *testing.T) {
		if err := ValidateArgs([]string{"--flag", "value with spaces"}); err != nil {
			t.Errorf("ValidateArgs valid unexpected error: %v", err)
		}
		if err := ValidateArgs([]string{"bad\nline"}); err == nil {
			t.Errorf("ValidateArgs newline succeeded, want error")
		}
		if err := ValidateArgs([]string{"bad\x00nul"}); err == nil {
			t.Errorf("ValidateArgs NUL succeeded, want error")
		}
		if err := ValidateArgs(make([]string, MaxArgs+1)); err == nil {
			t.Errorf("ValidateArgs too many succeeded, want error")
		}
		if err := ValidateTimeoutSeconds(0, 60); err != nil {
			t.Errorf("ValidateTimeoutSeconds(0) error: %v", err)
		}
		if err := ValidateTimeoutSeconds(-1, 60); err == nil {
			t.Errorf("ValidateTimeoutSeconds(-1) succeeded, want error")
		}
		if err := ValidateTimeoutSeconds(61, 60); err == nil {
			t.Errorf("ValidateTimeoutSeconds(61,60) succeeded, want error")
		}
	})
}
