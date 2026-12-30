package sessionhost

import (
	"reflect"
	"strings"
	"testing"
)

func sampleEnabledConfig() Config {
	return Config{
		Path:                "cli-settings.json",
		Present:             true,
		Enabled:             true,
		MaxSessions:         2,
		MaxDepth:            2,
		IdleShutdownSeconds: 300,
		Profiles: map[string]Profile{
			"worker": {
				Name:     "worker",
				Program:  "worker.exe",
				Args:     []string{"--stdio"},
				Protocol: ProtocolRawStdio,
				Model:    "base-model",
				EnvAllow: []string{"ALLOWED_KEY", "API_TOKEN"},
				EnvStrip: []string{"STRIP_VAR", "OTHER_STRIP"},
			},
		},
	}
}

func TestValidateStart_DisabledRefusal(t *testing.T) {
	cfg := defaultDisabledConfig("cli-settings.json")
	_, err := ValidateStart(cfg, StartRequest{Profile: "worker", CallerEnv: []string{}}, 0)
	if !IsRefusal(err) || RefusalReasonOf(err) != ReasonDisabled {
		t.Fatalf("expected ReasonDisabled refusal, got %v (reason=%q)", err, RefusalReasonOf(err))
	}
}

func TestValidateStart_CustomCommandAndUnknownProfileRefusal(t *testing.T) {
	cfg := sampleEnabledConfig()

	for name, req := range map[string]StartRequest{
		"command": {Profile: "worker", Command: "cmd.exe /c echo hi", CallerEnv: []string{}},
		"program": {Profile: "worker", Program: "cmd.exe", CallerEnv: []string{}},
		"args":    {Profile: "worker", Args: []string{"/c", "dir"}, CallerEnv: []string{}},
	} {
		t.Run("custom_"+name, func(t *testing.T) {
			_, err := ValidateStart(cfg, req, 0)
			if RefusalReasonOf(err) != ReasonCustomCommand {
				t.Fatalf("expected ReasonCustomCommand, got %v (reason=%q)", err, RefusalReasonOf(err))
			}
		})
	}

	_, err := ValidateStart(cfg, StartRequest{Profile: "missing", CallerEnv: []string{}}, 0)
	if RefusalReasonOf(err) != ReasonUnknownProfile {
		t.Fatalf("expected ReasonUnknownProfile, got %v (reason=%q)", err, RefusalReasonOf(err))
	}
	if !strings.Contains(err.Error(), "worker") {
		t.Fatalf("expected error to list configured profile, got %q", err.Error())
	}
}

func TestValidateStart_EnvAllowAndNoValueLeak(t *testing.T) {
	cfg := sampleEnabledConfig()
	secretVal := "super-sensitive-value-98765"

	// Disallowed key refused without echoing value.
	_, err := ValidateStart(cfg, StartRequest{
		Profile:   "worker",
		Env:       map[string]string{"NOT_ALLOWED": secretVal},
		CallerEnv: []string{},
	}, 0)
	if RefusalReasonOf(err) != ReasonEnvNotAllowed {
		t.Fatalf("expected ReasonEnvNotAllowed, got %v", err)
	}
	if strings.Contains(err.Error(), secretVal) {
		t.Fatalf("refusal error leaked secret value: %q", err.Error())
	}

	// Host-owned keys refused even if requested.
	for _, hostKey := range []string{EnvSessionID, EnvSessionDepth} {
		_, err := ValidateStart(cfg, StartRequest{
			Profile:   "worker",
			Env:       map[string]string{hostKey: "spoof"},
			CallerEnv: []string{},
		}, 0)
		if RefusalReasonOf(err) != ReasonEnvNotAllowed {
			t.Fatalf("expected ReasonEnvNotAllowed for %s, got %v", hostKey, err)
		}
	}

	// Control characters in allowed env value refused without echoing value.
	_, err = ValidateStart(cfg, StartRequest{
		Profile:   "worker",
		Env:       map[string]string{"API_TOKEN": secretVal + "\r\nINJECTED=1"},
		CallerEnv: []string{},
	}, 0)
	if RefusalReasonOf(err) != ReasonEnvInvalid {
		t.Fatalf("expected ReasonEnvInvalid, got %v", err)
	}
	if strings.Contains(err.Error(), secretVal) || strings.Contains(err.Error(), "INJECTED") {
		t.Fatalf("refusal error leaked env value: %q", err.Error())
	}

	// Allowed override passes.
	vs, err := ValidateStart(cfg, StartRequest{
		Profile:   "worker",
		Env:       map[string]string{"allowed_key": "ok-value", "API_TOKEN": secretVal},
		CallerEnv: []string{},
	}, 0)
	if err != nil {
		t.Fatalf("expected valid start, got %v", err)
	}
	if len(vs.AllowedEnvKeys) != 2 || vs.AllowedEnv["API_TOKEN"] != secretVal {
		t.Fatalf("unexpected validated env keys=%v", vs.AllowedEnvKeys)
	}
}

func TestValidateStart_MaxSessionsAndDepthEnforcement(t *testing.T) {
	cfg := sampleEnabledConfig()

	// Session count limit.
	_, err := ValidateStart(cfg, StartRequest{Profile: "worker", CallerEnv: []string{}}, 2)
	if RefusalReasonOf(err) != ReasonSessionLimit {
		t.Fatalf("expected ReasonSessionLimit, got %v", err)
	}

	// Root session (depth 0).
	vs, err := ValidateStart(cfg, StartRequest{Profile: "worker", CallerEnv: []string{}}, 0)
	if err != nil {
		t.Fatalf("root start failed: %v", err)
	}
	if vs.Depth != 0 || vs.ParentSessionID != "" {
		t.Fatalf("expected depth=0 parent=\"\", got depth=%d parent=%q", vs.Depth, vs.ParentSessionID)
	}

	// Child session from parent at depth 0 -> depth 1.
	vs, err = ValidateStart(cfg, StartRequest{
		Profile: "worker",
		CallerEnv: []string{
			EnvSessionID + "=sess-parent01",
			EnvSessionDepth + "=0",
		},
	}, 1)
	if err != nil {
		t.Fatalf("depth 1 start failed: %v", err)
	}
	if vs.Depth != 1 || vs.ParentSessionID != "sess-parent01" {
		t.Fatalf("expected depth=1 parent=sess-parent01, got depth=%d parent=%q", vs.Depth, vs.ParentSessionID)
	}

	// Parent id without depth -> depth 1.
	vs, err = ValidateStart(cfg, StartRequest{
		Profile:   "worker",
		CallerEnv: []string{EnvSessionID + "=sess-parent02"},
	}, 0)
	if err != nil {
		t.Fatalf("parent without depth failed: %v", err)
	}
	if vs.Depth != 1 || vs.ParentSessionID != "sess-parent02" {
		t.Fatalf("expected depth=1 parent=sess-parent02, got depth=%d parent=%q", vs.Depth, vs.ParentSessionID)
	}

	// Parent at depth 2 -> child depth 3 exceeds maxDepth 2.
	_, err = ValidateStart(cfg, StartRequest{
		Profile: "worker",
		CallerEnv: []string{
			EnvSessionID + "=sess-parent03",
			EnvSessionDepth + "=2",
		},
	}, 0)
	if RefusalReasonOf(err) != ReasonDepthLimit {
		t.Fatalf("expected ReasonDepthLimit, got %v", err)
	}

	// Explicit ParentDepth cannot downgrade env depth.
	lowDepth := 0
	_, err = ValidateStart(cfg, StartRequest{
		Profile:     "worker",
		ParentDepth: &lowDepth,
		CallerEnv: []string{
			EnvSessionID + "=sess-parent04",
			EnvSessionDepth + "=2",
		},
	}, 0)
	if RefusalReasonOf(err) != ReasonDepthLimit {
		t.Fatalf("expected ReasonDepthLimit even with lower ParentDepth, got %v", err)
	}

	// Malformed depth fails closed.
	for _, bad := range []string{"abc", "-1"} {
		_, err = ValidateStart(cfg, StartRequest{
			Profile:   "worker",
			CallerEnv: []string{EnvSessionDepth + "=" + bad},
		}, 0)
		if RefusalReasonOf(err) != ReasonDepthLimit {
			t.Fatalf("expected ReasonDepthLimit for %q, got %v", bad, err)
		}
	}
}

func TestBuildProcessEnv_StripsAppliesAndInjectsLineage(t *testing.T) {
	prof := Profile{
		Name:     "worker",
		EnvAllow: []string{"ALLOWED_KEY"},
		EnvStrip: []string{"STRIP_VAR"},
	}
	base := []string{
		"KEEP_ME=1",
		"strip_var=remove-this",
		"ALLOWED_KEY=old-value",
		EnvSessionID + "=old-parent",
		EnvSessionDepth + "=9",
	}
	overrides := map[string]string{
		"ALLOWED_KEY":   "new-value",
		"NOT_ALLOWED":   "ignore-me",
		EnvSessionID:    "spoof-id",
		EnvSessionDepth: "0",
	}
	got := BuildProcessEnv(base, prof, overrides, "sess-child42", 2)
	want := []string{
		"KEEP_ME=1",
		"ALLOWED_KEY=new-value",
		EnvSessionID + "=sess-child42",
		EnvSessionDepth + "=2",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BuildProcessEnv = %v, want %v", got, want)
	}
}
