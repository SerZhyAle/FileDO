package sessionhost

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestStateAndWithAge(t *testing.T) {
	if !ValidState(StateWorking) || !ValidState(StateWaitingInput) || !ValidState(StateEnded) || !ValidState(StateFailed) {
		t.Fatalf("expected all 4 states to be valid")
	}
	if ValidState("running") {
		t.Fatalf("unexpected valid state")
	}
	if StateWorking.IsTerminal() || StateWaitingInput.IsTerminal() {
		t.Fatalf("active states must not be terminal")
	}
	if !StateEnded.IsTerminal() || !StateFailed.IsTerminal() {
		t.Fatalf("ended/failed must be terminal")
	}

	start := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	now := start.Add(95 * time.Second)
	info := (SessionInfo{StartedAt: start}).WithAge(now)
	if info.LastOutputAgeSeconds != 95 {
		t.Fatalf("LastOutputAgeSeconds from StartedAt = %d, want 95", info.LastOutputAgeSeconds)
	}
	info.LastOutputAt = start.Add(70 * time.Second)
	info = info.WithAge(now)
	if info.LastOutputAgeSeconds != 25 {
		t.Fatalf("LastOutputAgeSeconds from LastOutputAt = %d, want 25", info.LastOutputAgeSeconds)
	}
	// Future timestamp clamps to 0.
	info.LastOutputAt = now.Add(10 * time.Second)
	if got := info.WithAge(now).LastOutputAgeSeconds; got != 0 {
		t.Fatalf("expected clamped age 0, got %d", got)
	}
}

func TestGenerateAndValidateSessionID(t *testing.T) {
	id1, err := GenerateSessionID()
	if err != nil {
		t.Fatalf("GenerateSessionID failed: %v", err)
	}
	id2, err := GenerateSessionID()
	if err != nil {
		t.Fatalf("GenerateSessionID failed: %v", err)
	}
	if id1 == id2 {
		t.Fatalf("expected unique session ids, got %q twice", id1)
	}
	if err := ValidateSessionID(id1); err != nil {
		t.Fatalf("generated id %q failed validation: %v", id1, err)
	}

	invalid := []string{
		"",
		"../escape",
		`a\b`,
		"a/b",
		"sess..1",
		".hidden",
		"-flag",
		"trail.",
		"has space",
		"CON",
		"nul.log",
		"COM1",
		"LPT9.txt",
		strings.Repeat("a", 129),
	}
	for _, bad := range invalid {
		if err := ValidateSessionID(bad); err == nil {
			t.Errorf("ValidateSessionID(%q) succeeded, expected error", bad)
		}
	}
}

func TestSessionInfo_SecretRedactionAndNoEnvFields(t *testing.T) {
	env := map[string]string{
		"API_KEY":    "custom-key-alpha-9999",
		"USER_TOKEN": "custom-tok-beta-8888",
		"SAFE_MODE":  "verbose",
		"TINY_PASS":  "ab", // < 4 bytes skipped
	}
	extras := SecretValuesFromEnv(env)
	if len(extras) != 2 {
		t.Fatalf("expected 2 extracted secrets, got %v", extras)
	}

	exitCode := 0
	info := SessionInfo{
		ID:              "sess-1234",
		Profile:         "worker",
		Program:         "worker.exe --api-key=inline-secret-value",
		Model:           "model-x Bearer abc1234567890",
		Cwd:             `C:\work\project`,
		Title:           "call with custom-key-alpha-9999 and ghp_abcdefghijkl1234",
		StartedAt:       time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
		State:           StateEnded,
		ExitCode:        &exitCode,
		StopReason:      "failed https://user:urlpass@example.com/hook p:mysecret123 custom-tok-beta-8888",
		ParentSessionID: "sess-parent",
		Depth:           1,
		LogPath:         `C:\state\sessions\sess-1234.log`,
	}

	masked := info.Redacted(extras...)
	data, err := json.Marshal(masked)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	out := string(data)

	leaks := []string{
		"inline-secret-value",
		"abc1234567890",
		"custom-key-alpha-9999",
		"ghp_abcdefghijkl1234",
		"urlpass",
		"mysecret123",
		"custom-tok-beta-8888",
	}
	for _, leak := range leaks {
		if strings.Contains(out, leak) {
			t.Errorf("redacted JSON leaked %q: %s", leak, out)
		}
	}
	if !strings.Contains(out, `"id":"sess-1234"`) || !strings.Contains(out, `"parentSessionId":"sess-parent"`) || !strings.Contains(out, `"depth":1`) {
		t.Errorf("redacted JSON dropped expected metadata: %s", out)
	}
	if strings.Contains(out, `"env"`) || strings.Contains(out, `"allowedEnv"`) {
		t.Errorf("SessionInfo JSON must never contain env fields: %s", out)
	}

	list := RedactSessionList([]SessionInfo{info}, extras...)
	if len(list) != 1 || strings.Contains(list[0].Title, "custom-key-alpha-9999") {
		t.Fatalf("RedactSessionList failed: %+v", list)
	}
}
