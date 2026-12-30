//go:build windows

package sandbox

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseTier(t *testing.T) {
	cases := []struct {
		raw  string
		want Tier
	}{
		{"", TierNone},
		{"  ", TierNone},
		{"none", TierNone},
		{"NONE", TierNone},
		{"light", TierLight},
		{" Light ", TierLight},
		{"strict", TierStrict},
		{"STRICT", TierStrict},
		{"vm", TierVM},
		{"VM", TierVM},
	}
	for _, tc := range cases {
		got, err := ParseTier(tc.raw)
		if err != nil {
			t.Fatalf("ParseTier(%q): unexpected error: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ParseTier(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	if _, err := ParseTier("container"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("ParseTier(unknown) err = %v, want ErrInvalidConfig", err)
	}
}

func TestConfigValidate_None(t *testing.T) {
	norm, err := (Config{}).Normalize()
	if err != nil {
		t.Fatalf("empty config should normalize cleanly: %v", err)
	}
	if norm.Tier != TierNone || norm.Tier.Active() {
		t.Fatalf("unexpected tier: %q", norm.Tier)
	}

	bad := []Config{
		{Tier: TierNone, ReadOnlyPaths: []string{`C:\work`}},
		{Tier: TierNone, ReadWritePaths: []string{`C:\work`}},
		{Tier: TierNone, AllowNetwork: true},
		{Tier: TierNone, MaxMemoryBytes: 1024},
		{Tier: TierNone, MaxProcesses: 4},
		{Tier: TierNone, CPURatePercent: 50},
	}
	for i, cfg := range bad {
		if err := cfg.Validate(); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("case %d: err = %v, want ErrInvalidConfig", i, err)
		}
	}
}

func TestConfigValidate_VM(t *testing.T) {
	norm, err := (Config{Tier: TierVM}).Normalize()
	if err != nil {
		t.Fatalf("default vm config failed: %v", err)
	}
	if norm.Tier != TierVM || norm.AllowNetwork || norm.MaxMemoryBytes != 0 {
		t.Fatalf("unexpected default vm config: %+v", norm)
	}

	dir := t.TempDir()
	full, err := (Config{
		Tier:           "VM",
		AllowNetwork:   true,
		MaxMemoryBytes: 2048 << 20,
		ReadOnlyPaths:  []string{dir, `\\?\` + dir},
		ReadWritePaths: []string{dir + `/sub/../`},
	}).Normalize()
	if err != nil {
		t.Fatalf("full vm config failed: %v", err)
	}
	if full.Tier != TierVM || !full.AllowNetwork || full.MaxMemoryBytes != 2048<<20 {
		t.Fatalf("unexpected full vm config: %+v", full)
	}
	if len(full.ReadOnlyPaths) != 1 || full.ReadOnlyPaths[0] != filepath.Clean(dir) {
		t.Fatalf("ReadOnlyPaths = %v, want [%s]", full.ReadOnlyPaths, filepath.Clean(dir))
	}
	if len(full.ReadWritePaths) != 1 || full.ReadWritePaths[0] != filepath.Clean(dir) {
		t.Fatalf("ReadWritePaths = %v, want [%s]", full.ReadWritePaths, filepath.Clean(dir))
	}

	for _, cfg := range []Config{
		{Tier: TierVM, MaxProcesses: 1},
		{Tier: TierVM, CPURatePercent: 50},
		{Tier: TierVM, MaxMemoryBytes: -1},
		{Tier: TierVM, MaxMemoryBytes: 512 << 20},
		{Tier: TierVM, ReadOnlyPaths: []string{`C:\work\*`}},
		{Tier: TierVM, ReadWritePaths: []string{`C:\work\file.txt:stream`}},
	} {
		if err := cfg.Validate(); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Validate(%+v) err = %v, want ErrInvalidConfig", cfg, err)
		}
	}

	if _, err := Launch(Config{Tier: TierVM}, LaunchOptions{Program: "cmd.exe"}); !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), "RunVM") {
		t.Fatalf("Launch(TierVM) err = %v, want ErrInvalidConfig mentioning RunVM", err)
	}
}

func TestConfigValidate_StrictDefaultsAndAllowNetwork(t *testing.T) {
	cfg, err := (Config{Tier: TierStrict}).Normalize()
	if err != nil {
		t.Fatalf("strict default config failed: %v", err)
	}
	if cfg.AllowNetwork {
		t.Fatalf("strict tier must default AllowNetwork to false")
	}
	if len(cfg.ReadOnlyPaths) != 0 || len(cfg.ReadWritePaths) != 0 {
		t.Fatalf("strict tier must not auto-guess grants: ro=%v rw=%v", cfg.ReadOnlyPaths, cfg.ReadWritePaths)
	}

	if err := (Config{Tier: TierStrict, AllowNetwork: true}).Validate(); err != nil {
		t.Fatalf("strict with AllowNetwork=true should pass: %v", err)
	}
	if err := (Config{Tier: TierLight, AllowNetwork: true}).Validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("light with AllowNetwork=true err = %v, want ErrInvalidConfig", err)
	}
}

func TestConfigValidate_CapsBounds(t *testing.T) {
	for _, pct := range []int{0, 1, 50, 100} {
		if err := (Config{Tier: TierLight, CPURatePercent: pct}).Validate(); err != nil {
			t.Fatalf("CPURatePercent=%d should pass: %v", pct, err)
		}
	}
	bad := []Config{
		{Tier: TierLight, CPURatePercent: -1},
		{Tier: TierLight, CPURatePercent: 101},
		{Tier: TierStrict, MaxMemoryBytes: -1},
		{Tier: TierStrict, MaxProcesses: -1},
	}
	for _, cfg := range bad {
		if err := cfg.Validate(); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Validate(%+v) err = %v, want ErrInvalidConfig", cfg, err)
		}
	}
}

func TestConfigValidate_PathsCanonicalizedAndValidated(t *testing.T) {
	dir := t.TempDir()
	rel, err := filepath.Rel(".", dir)
	if err == nil && rel != "" {
		norm, nerr := (Config{
			Tier:           TierStrict,
			ReadOnlyPaths:  []string{rel, dir, `\\?\` + dir},
			ReadWritePaths: []string{dir + `/sub/../`},
		}).Normalize()
		if nerr != nil {
			t.Fatalf("Normalize valid paths failed: %v", nerr)
		}
		if len(norm.ReadOnlyPaths) != 1 || norm.ReadOnlyPaths[0] != filepath.Clean(dir) {
			t.Fatalf("ReadOnlyPaths = %v, want [%s]", norm.ReadOnlyPaths, filepath.Clean(dir))
		}
		if len(norm.ReadWritePaths) != 1 || norm.ReadWritePaths[0] != filepath.Clean(dir) {
			t.Fatalf("ReadWritePaths = %v, want [%s]", norm.ReadWritePaths, filepath.Clean(dir))
		}
	} else {
		norm, nerr := (Config{
			Tier:           TierStrict,
			ReadOnlyPaths:  []string{dir, `\\?\` + dir},
			ReadWritePaths: []string{dir + `/sub/../`},
		}).Normalize()
		if nerr != nil {
			t.Fatalf("Normalize valid paths failed: %v", nerr)
		}
		if len(norm.ReadOnlyPaths) != 1 || norm.ReadOnlyPaths[0] != filepath.Clean(dir) {
			t.Fatalf("ReadOnlyPaths = %v, want [%s]", norm.ReadOnlyPaths, filepath.Clean(dir))
		}
		if len(norm.ReadWritePaths) != 1 || norm.ReadWritePaths[0] != filepath.Clean(dir) {
			t.Fatalf("ReadWritePaths = %v, want [%s]", norm.ReadWritePaths, filepath.Clean(dir))
		}
	}

	rejected := []string{
		"",
		"   ",
		"bad\x00path",
		"bad\npath",
		`C:\work\*`,
		`C:\work\file?.txt`,
		`\\.\PhysicalDrive0`,
		`\\.\C:`,
		`\??\C:\Windows`,
		`\\?\GLOBALROOT\Device\HarddiskVolume1`,
		`\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\`,
		`\\?\C:`,
		`\\?\UNC\server\share`,
		`C:`,
		`C:relative`,
		`\\server`,
		`C:\work\file.txt:stream`,
		`C:\work\NUL`,
		`C:\work\com1.txt`,
		`C:\work\CON `,
	}
	for _, raw := range rejected {
		if got, err := CanonicalizeGrantPath(raw); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("CanonicalizeGrantPath(%q) = (%q, %v), want ErrInvalidConfig", raw, got, err)
		}
	}
}
